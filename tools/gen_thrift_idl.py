#!/usr/bin/env python3
"""Java DTO + 路由表 → thrift IDL（cloudwego/hz）生成器。

输入：
  * 反编译出的 Java 源码树（解析 DTO 结构：字段、枚举、getter 推导出的计算属性）
  * extract_api_v2.py 产出的路由表（method / path / 参数注解）

输出：
  * idl/<域>.thrift        —— hz 可直接消费（hz new --idl，逐个并入）
  * idl/routes.meta.json  —— 路由元信息（合并段、注入参数、默认值），供 biz 层使用

设计要点（都是踩过坑之后定下来的）：
  1. Jackson 默认只序列化 **getter**，且 **静态字段不参与**。
     ⇒ JSON 属性 = private 字段(经 getter) + public 非静态字段 + 无对应字段的 getter(计算属性)。
     ⇒ 必须排除 getClass()（Jackson 显式忽略）。
  2. Hertz **一个路径段只能有一个参数**（tree.go 里 checkPathValid 会 panic）。
     ⇒ Spring 的 `{protocol}:{name}:{port}` 必须合并成单参数，handler 里再拆。
  3. Hertz 的 catch-all 只能出现在路径末尾 ⇒ Spring 的 `{*path}` → `*path`。
  4. Hertz 请求体绑定：结构体字段挂 `json:"x"` 标签即可，与 path/query 标签共存。
  5. Java 的 Date 序列化成 `yyyy-MM-dd'T'HH:mm:ss.SSSXXX`(Asia/Shanghai) ⇒ thrift 侧统一用 string。
"""
# 注解里用了 PEP 604（str | None）。本仓 CI/开发机仍有 Python 3.9，
# 而 dataclass 只需要注解可读、不需要求值 ⇒ 启用字符串化注解即可兼容 3.9。
from __future__ import annotations

import json
import re
import sys
from collections import defaultdict
from dataclasses import dataclass, field
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from brandname import local_type_name  # noqa: E402  命名规则的单一真相源

# ---------------------------------------------------------------- Java 解析

PKG_RE = re.compile(r"^\s*package\s+([\w.]+)\s*;", re.M)
# 类型声明。与 GETTER_RE 同理：extends 的类型部分必须禁止跨行，
# 否则 [\w.\s]+? 在长字段列表上会指数级回溯。
TYPE_RE = re.compile(
    r"^[ \t]*(?:(?:public|protected|private|static|final|abstract)[ \t]+)*"
    r"(class|enum|interface)[ \t]+(\w+)[ \t]*(<[^{}()]*?>)?[ \t]*"
    r"(?:extends[ \t]+([^\n;{}]+?))?[ \t]*(?:implements[ \t]+[^{]*?)?\{",
    re.M,
)
# getter 推导出的「计算属性」——Jackson 会把它们序列化进 JSON。
#
# 类型部分必须**禁止跨行**：若字符集同时含 \w 与 \s，空白+单词的长串会有
# 指数级切分方式，正则会灾难性回溯（实测单文件卡死数分钟）。
# [^\n(;{}] 限定在单行、且不跨越语句边界，回溯次数线性。
# 结尾既可能是 "{（有实现）也可能是 ";"（abstract 声明）。父类 KuboardObject 的
# `@NotNull public abstract String getApiVersion();` 属于后者，只认 "{" 会漏掉
# 所有子类（KuboardCluster/Group/Role/User）的 apiVersion/kind 必填。
GETTER_RE = re.compile(
    r"^[ \t]*public[ \t]+(?!class\b)([^\n(;{}]+?)[ \t]+(get|is)([A-Z]\w*)[ \t]*\([ \t]*\)[ \t]*[;{]",
    re.M,
)

# Spring 容器注入的「伪参数」：不是业务入参，不进 IDL
INJECTED = {
    "HttpServletRequest", "HttpServletResponse", "HttpMethod", "ModelMap",
    "ModelAndView", "HttpHeaders", "Principal", "Authentication",
    "BindingResult", "MultipartFile",
    "javax.servlet.http.HttpServletRequest", "jakarta.servlet.http.HttpServletRequest",
    "jakarta.servlet.http.HttpServletResponse",
}
# ⚠️ SseEmitter / ResponseBodyEmitter 不在 INJECTED 里：它们确实常作为**方法参数**
# 出现（Spring 注入），但也经常是**响应类型**（/mcp-subscriptions、/helm/.../events、
# /k8s-api），原版 springdoc 为它们生成了 schema ⇒ 必须走类型图（见 extra-dtos.json）。

# Jackson 的默认可见性：字段 PUBLIC_ONLY ⇒ public 字段会被序列化，private 字段经 getter 也会
MODIFIERS = ("public", "protected", "private", "static", "final", "transient", "volatile")


@dataclass
class JField:
    name: str
    jtype: str
    # @Schema(anyOf = {A.class, B.class}) 的候选类名（原版 springdoc 据此生成 anyOf）。
    # 丢了它，Object 字段在文档里只剩一个 string，调用方看不出实际是哪种配置。
    anyof: list = field(default_factory=list)
    # @NotNull / @NotEmpty / @NotBlank（字段或对应 getter 上）⇒ OpenAPI 的 required。
    required: bool = False
    # 显式 format（@Email → "email"，@Schema(format=…) 同义）或日期推断出的 date-time。
    format: str = ""
    # @Schema(description = "…") 的文案（原版文档里字段级 description）
    desc: str = ""
    # @Schema(allowableValues = {…})：String 字段上的枚举取值（原版输出 enum）
    enum_vals: list = field(default_factory=list)
    # 校验约束（原版 springdoc 会输出）：minLength/maxLength/minimum/maximum/example
    cons: dict = field(default_factory=dict)


@dataclass
class JClass:
    fqn: str
    pkg: str
    name: str
    outer: str | None
    kind: str
    extends: str | None
    type_params: list = field(default_factory=list)
    fields: list = field(default_factory=list)
    enum_values: list = field(default_factory=list)
    # 类级 @Schema(description)：springdoc 会把它用于**引用该类型**的字段
    # （例如 KuboardAuthScopeTypeEnum 上的「授权作用域，取值说明：…」）
    desc: str = ""

    @property
    def simple(self) -> str:
        return self.name


def strip_comments(text: str) -> str:
    """删注释，但**不碰字符串字面量**。

    反例：`@Schema(description = "otpauth:// URI（…）")` —— 直接按 `//` 删注释会把
    引号与右括号一起吃掉，注解块不再配平，后面所有字段的解析都跟着错位
    （实测 MfaEnrollmentResponse.otpauthUri 的 description 因此丢失）。
    """
    lits = []

    def mask(m):
        lits.append(m.group(0))
        return "\x00%d\x00" % (len(lits) - 1)

    text = re.sub(r'"(?:[^"\\]|\\.)*"', mask, text)
    text = re.sub(r"/\*.*?\*/", "", text, flags=re.S)
    text = re.sub(r"//[^\n]*", "", text)
    return re.sub(r"\x00(\d+)\x00", lambda m: lits[int(m.group(1))], text)


def match_brace(text: str, open_at: int) -> int:
    """返回与 text[open_at]=='{' 配对的 '}' 下标。"""
    depth = 0
    i = open_at
    in_str = False
    while i < len(text):
        c = text[i]
        if in_str:
            if c == "\\":
                i += 2
                continue
            if c == '"':
                in_str = False
        elif c == '"':
            in_str = True
        elif c == "{":
            depth += 1
        elif c == "}":
            depth -= 1
            if depth == 0:
                return i
        i += 1
    return len(text) - 1


def mask_nested(body: str) -> str:
    """把嵌套类型的体替换成等长空白。

    否则外层类的字段解析会把内层类（尤其是 Builder 模式里字段同名的
    内部类）的字段也吸进来，生成 thrift 时就报「duplicated field name」。
    """
    out = list(body)
    for m in TYPE_RE.finditer(body):
        try:
            open_at = body.index("{", m.end() - 1)
        except ValueError:
            continue
        close_at = match_brace(body, open_at)
        for i in range(open_at, close_at + 1):
            if out[i] != "\n":
                out[i] = " "
    return "".join(out)


# 字段/参数上的必填注解（jakarta.validation）。原版 springdoc 据此把字段标成 required。
REQUIRED_ANNS = ("@NotNull", "@NotEmpty", "@NotBlank")


def paren_delta(s: str) -> int:
    """括号净增量，**忽略字符串字面量里的括号**。

    描述文本常含 `SHA1(userId|clientName)` 这类括号，朴素计数会被它们的配对
    干扰（少读一行或多读一行），后续所有注解都会错位。
    """
    depth, in_str, i = 0, False, 0
    while i < len(s):
        c = s[i]
        if in_str:
            if c == "\\":
                i += 2
                continue
            if c == '"':
                in_str = False
        elif c == '"':
            in_str = True
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
        i += 1
    return depth


def read_annotations(lines: list, i: int):
    """从第 i 行起读取**连续的注解**（可能跨行），返回 (注解文本, 下一行下标)。

    跨行合并是必需的：反编译出来的 `@Schema(` / `anyOf = {…}` / `)` 是分开的行，
    逐行处理会漏掉整段注解。
    """
    buf = []
    while i < len(lines):
        s = lines[i].strip()
        if not s.startswith("@"):
            break
        buf.append(s)
        depth = paren_delta(s)
        i += 1
        while depth > 0 and i < len(lines):
            buf.append(lines[i].strip())
            depth += paren_delta(lines[i])
            i += 1
    return " ".join(buf), i


def ann_required(ann: str) -> bool:
    return any(a in ann for a in REQUIRED_ANNS)


def parse_fields(body: str) -> list:
    """逐行解析字段声明，跳过方法、静态字段；保留 @Schema(anyOf=…) 的候选类。

    注解必须**跟着字段走**：`@Schema(anyOf = {ConfigAudit.class, …})` 是原版
    springdoc 生成 anyOf 的唯一来源，丢了解析就只剩 Object → thrift string。
    注解可能跨行，所以这里按行游标读、并把括号累加到配平。
    """
    out = []
    lines = body.split("\n")
    pending_anyof = []
    pending_required = False
    pending_format = ""
    pending_desc = ""
    pending_enum = []
    pending_cons = {}
    pending_ann = ""
    i = 0
    while i < len(lines):
        line = lines[i].strip()
        if line.startswith("@"):
            ann, i = read_annotations(lines, i)
            # 同一个字段可能有多段注解块（@NotEmpty 与 @Schema 各占一段），必须累积，
            # 否则后一段会覆盖前一段（@NotEmpty 的 minLength 因此丢过）
            pending_ann += " " + ann
            m = re.search(r"anyOf\s*=\s*\{([^}]*)\}", ann)
            if m:
                pending_anyof = [
                    x.strip().replace(".class", "").strip().split(".")[-1]
                    for x in m.group(1).split(",") if x.strip()
                ]
            if (ann_required(ann)
                    or re.search(r"\brequired\s*=\s*true\b", ann)
                    or "RequiredMode.REQUIRED" in ann):
                pending_required = True
            if "@Email" in ann:
                pending_format = "email"
            mfmt = re.search(r'\bformat\s*=\s*"([^"]*)"', ann)
            if mfmt:
                pending_format = mfmt.group(1)
            mdesc = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', ann)
            if mdesc:
                pending_desc = clean_ws(unescape_java(mdesc.group(1)))
            mallow = re.search(r"allowableValues\s*=\s*\{([^}]*)\}", ann)
            if mallow:
                pending_enum = [x.strip().strip('"') for x in mallow.group(1).split(",") if x.strip()]
            # 校验约束：@Size / @Min / @Max / @Schema(example=…)
            smin = re.search(r"@Size\s*\([^)]*\bmin\s*=\s*(\d+)", ann)
            smax = re.search(r"@Size\s*\([^)]*\bmax\s*=\s*(\d+)", ann)
            nmin = re.search(r"@Min\s*\(\s*(-?\d+)", ann)
            nmax = re.search(r"@Max\s*\(\s*(-?\d+)", ann)
            if smin or smax:
                # springdoc 对 @Size 会**总是**输出 minLength（没写 min 时是 0），
                # 且 @NotBlank/@NotEmpty 不会额外产生 minLength 1 —— 实测原版
                # KuboardOidcPrebindRequest.email（@NotBlank + @Size(max=180)）是
                # minLength: 0，AdminResetMfaRequest.reason（@NotEmpty + @Size(max=500)）也是 0。
                pending_cons["minLength"] = smin.group(1) if smin else "0"
            if smax:
                pending_cons["maxLength"] = smax.group(1)
            if nmin:
                pending_cons["minimum"] = nmin.group(1)
            if nmax:
                pending_cons["maximum"] = nmax.group(1)
            mdef = re.search(r'\bdefaultValue\s*=\s*"((?:[^"\\]|\\.)*)"', ann)
            if mdef and mdef.group(1) != "":
                pending_cons["default"] = mdef.group(1)
            mexm = re.search(r'\bexample\s*=\s*(?:"((?:[^"\\]|\\.)*)"|(-?\d+(?:\.\d+)?|true|false))', ann)
            if mexm:
                val = mexm.group(1) if mexm.group(1) is not None else mexm.group(2)
                # 空 example 原版不输出（example = "" 只是占位）
                if val != "":
                    pending_cons["example"] = val
            continue
        i += 1
        if not line.endswith(";"):
            continue
        decl = line[:-1].strip()
        # 先去掉初始化表达式再判方法签名：`private X m = new X();` 含括号，
        # 之前被当成方法跳过 ⇒ 字段只能由 getter 补出来，注解（@NotNull 等）全丢。
        decl = decl.split("=")[0].strip()
        if "(" in decl or ")" in decl:      # 方法签名
            continue
        if decl.startswith("return ") or decl.startswith("new "):
            continue
        # 注意：重复捕获组 ((?:X)\s+)+ 只记录「最后一次」重复，
        #      必须把重复放进组内 ((?:X\s+)+) 才能拿到全部修饰符。
        m = re.match(r"^((?:(?:public|protected|private|static|final|transient|volatile)\s+)+)(.+)$", decl)
        if not m:
            continue
        if re.search(r"\bstatic\b", m.group(1)):
            continue                          # Jackson 不序列化静态字段
        rest = m.group(2).strip()
        if not rest:
            continue
        parts = rest.rsplit(None, 1)
        if len(parts) != 2:
            continue
        jtype, name = parts[0].strip(), parts[1].strip()
        # Jackson 的属性名来自 getter：`getFoo()` ⇒ `foo`。
        #   · `boolean isFoo` + `isFoo()` ⇒ `foo`（is 前缀被剥离）
        #   · 字段名首字母大写（`KuboardUserAuthority` + `getKuboardUserAuthority()`）
        #     ⇒ `kuboardUserAuthority`
        # 不归一会同时输出两份字段（实测 ConfigCache 8 个、SystemConfigSpec.isInject）。
        if jtype.split(".")[-1] in ("boolean", "Boolean"):
            m2 = re.match(r"^is([A-Z]\w*)$", name)
            if m2 and re.search(r"\bis" + m2.group(1) + r"\s*\(\s*\)", body):
                name = jackson_prop(m2.group(1))
        # 属性名以 **getter** 为准：`private String xForwardedHost` 的 getter 是
        # `getXForwardedHost()`，Jackson 推导出 xforwardedHost（连续大写前缀降小写），
        # 直接用字段名会得到 xForwardedHost —— 与原版 JSON 键不符。
        cap = name[:1].upper() + name[1:]
        if re.search(r"\b(get|is)" + re.escape(cap) + r"\s*\(\s*\)", body):
            name = jackson_prop(cap)
        elif name[:1].isupper():
            name = jackson_prop(name)
        if not re.match(r"^\w+$", name):
            continue
        cons = dict(pending_cons)
        # minLength 的来源优先级（实测原版）：
        #   1) @Size 存在 ⇒ 用它（没写 min 时是 0）
        #      —— KuboardOidcPrebindRequest.email 有 @NotBlank + @Size(max=180)，原版是 0
        #   2) 否则 @NotBlank / @NotEmpty ⇒ 1
        #      —— HelmCreateRepoRequest.name 只有 @NotBlank，原版是 1
        if "minLength" not in cons and jtype.split(".")[-1] in ("String", "CharSequence"):
            if "@NotBlank" in pending_ann or "@NotEmpty" in pending_ann:
                cons["minLength"] = "1"
        out.append(JField(name, jtype, pending_anyof, pending_required, pending_format,
                          pending_desc, pending_enum, cons))
        pending_anyof = []
        pending_required = False
        pending_format = ""
        pending_desc = ""
        pending_enum = []
        pending_cons = {}
        pending_ann = ""
    return out


def parse_enum_values(body: str) -> list:
    """枚举常量段（第一个顶层 ';' 之前）。"""
    consts = []
    for raw in body.split("\n"):
        line = raw.strip()
        if not line:
            continue
        if line.endswith(";"):
            line = line[:-1].strip()
            if line:
                consts.append(line)
            break
        line = line.rstrip(",").strip()
        m = re.match(r"^(\w+)\s*(?:\(\s*\"([^\"]*)\"\s*\))?$", line)
        if m:
            consts.append(m.group(1))
    return [(c.split("(")[0].strip(), None) for c in consts if c]


def getter_required_names(body: str) -> set:
    """getter 上带 @NotNull/@NotEmpty/@NotBlank 的属性名。

    原版里必填经常标在 **getter** 而不是字段上（如 AuditEvent 覆写父类 getter），
    只看字段会把这类必填全漏掉。
    """
    out = set()
    lines = body.split("\n")
    pending = ""
    i = 0
    while i < len(lines):
        s = lines[i].strip()
        if s.startswith("@"):
            ann, i = read_annotations(lines, i)
            pending += " " + ann
            continue
        m = re.match(
            r"^public\s+(?!class\b)([^\n(;{}]+?)\s+(get|is)([A-Z]\w*)\s*\(\s*\)\s*[;{]", s
        )
        if m and ann_required(pending):
            out.add(jackson_prop(m.group(3)))
        pending = ""
        i += 1
    return out


def computed_props(body: str, known_fields: set, req_names=None) -> list:
    """getter 推导出的「计算属性」——Jackson 会把它们序列化进 JSON。"""
    req_names = req_names or set()
    out = []
    for m in GETTER_RE.finditer(body):
        ret, _pfx, name = m.group(1).strip(), m.group(2), m.group(3)
        if name == "Class":
            continue                              # Jackson 显式忽略 getClass()
        prop = jackson_prop(name)
        if prop in known_fields:
            continue
        out.append(JField(prop, ret, [], prop in req_names, "", ""))
    return out


def parse_file(path: Path, root: Path) -> list:
    text = path.read_text(encoding="utf-8", errors="replace")
    text = strip_comments(text)
    pm = PKG_RE.search(text)
    pkg = pm.group(1) if pm else ""

    classes = []

    def walk(body: str, pkg: str, outer: str | None):
        for m in TYPE_RE.finditer(body):
            kind, name = m.group(1), m.group(2)
            ext = (m.group(4) or "").strip() or None
            tparams = []
            if m.group(3):
                for part in m.group(3).strip("<>").split(","):
                    part = part.strip()
                    if part:
                        tparams.append(part.split()[0].strip())
            open_at = body.index("{", m.end() - 1)
            close_at = match_brace(body, open_at)
            inner = body[open_at + 1: close_at]
            masked = mask_nested(inner)
            simple = f"{outer}.{name}" if outer else name
            fqn = f"{pkg}.{simple}" if pkg else simple
            # 类级注解：类声明之前紧邻的注解块（跨过上一个类的 "}" 就不算）
            cls_desc = ""
            at = body.rfind("@", 0, m.start())
            if at >= 0:
                seg = body[at:m.start()]
                if "@" not in seg[1:] and "{" not in seg and "}" not in seg and ";" not in seg:
                    dm = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', seg)
                    if dm:
                        cls_desc = clean_ws(unescape_java(dm.group(1)))
            fields = parse_fields(masked) if kind == "class" else []
            evals = parse_enum_values(masked) if kind == "enum" else []
            known = {f.name for f in fields}
            req_getters = getter_required_names(masked)
            for f in fields:
                if f.name in req_getters:
                    f.required = True
            fields += computed_props(masked, known, req_getters)
            classes.append(JClass(fqn, pkg, name, outer, kind, ext, tparams, fields, evals, cls_desc))
            walk(inner, pkg, simple)

    walk(text, pkg, None)
    return classes


# ------------------------------------------------------------- 类型解析

def strip_generics(t: str):
    """'Map<String, List<X>>' -> ('Map', ['String', 'List<X>'])"""
    t = t.strip()
    if "<" not in t:
        return t, []
    base = t[: t.index("<")].strip()
    inner = t[t.index("<") + 1: t.rindex(">")]
    args, depth, cur = [], 0, []
    for ch in inner:
        if ch == "<":
            depth += 1
        elif ch == ">":
            depth -= 1
        if ch == "," and depth == 0:
            args.append("".join(cur).strip())
            cur = []
            continue
        cur.append(ch)
    if cur:
        args.append("".join(cur).strip())
    return base, args


PRIMITIVES = {
    "String": "string", "CharSequence": "string", "Character": "string",
    "Integer": "i32", "int": "i32", "Short": "i32", "short": "i32", "Byte": "i32", "byte": "i32",
    "Long": "i64", "long": "i64",
    "Boolean": "bool", "boolean": "bool",
    "Double": "double", "double": "double", "Float": "double", "float": "double",
    "BigDecimal": "string", "BigInteger": "string",
    "Date": "string", "LocalDateTime": "string", "LocalDate": "string", "Instant": "string",
    "Object": "string", "UUID": "string", "byte[]": "binary",
    "void": "string", "Void": "string",
}
LISTY = {"List", "ArrayList", "Collection", "Set", "HashSet", "LinkedList", "Iterable"}
MAPY = {"Map", "HashMap", "LinkedHashMap", "TreeMap", "ConcurrentHashMap"}

# Java 里会被 Jackson 序列化成 ISO 时间串的类型（原版 springdoc 给 format: date-time）。
DATE_TYPES = {
    "Date", "LocalDateTime", "LocalDate", "LocalTime", "Timestamp",
    "Instant", "ZonedDateTime", "OffsetDateTime",
}
# Java 的「任意类型」：JSON Schema 里是空 schema（原版 springdoc 记作 type 缺失）
ANY_TYPES = {"Object", "?"}


def java_simple(t: str) -> str:
    return t.strip().split(".")[-1]


def jackson_prop(name: str) -> str:
    """Java 字段/getter 名 → Jackson 属性名（JSON 键）。

    规则（对齐 Jackson 的 stdManglePropertyName）：
      · 首字母大写、第二字母小写 ⇒ 只降首字母      （ApiVersion → apiVersion）
      · 开头连续大写                ⇒ 整段前缀降小写（XForwardedHost → xforwardedHost）
      · 全大写                      ⇒ 原样保留      （URL → URL）
    不照这个走，`getXForwardedHost()` 会写成 xForwardedHost，与原版 JSON 键不符。
    """
    if not name:
        return name
    if not name[0].isupper():
        return name
    i = 1
    while i < len(name) and name[i].isupper():
        i += 1
    if i == len(name):
        return name
    return name[:i].lower() + name[i:]


def is_datetime(t: str) -> bool:
    return java_simple(t) in DATE_TYPES


def is_any(t: str) -> bool:
    return java_simple(t) in ANY_TYPES


def clean_annot_text(s: str) -> str:
    """把任意文本变成 thrift 注解值能用的单行字面量内容。

    换行压成空格；双引号**转义成 \\"**（不再替换成单引号 —— 那会篡改原文，
    例如原版 `（core 组为 "api"）` 曾被写成 `\'api\'`）。
    """
    return escape_annot(clean_ws(s))


def unescape_java(s: str) -> str:
    """还原 Java 字符串字面量里的转义（\\" → "、\\n → 空格、\\\\ → \\）。

    反编译源码里的 description 是 Java 字面量，本就带 \\"，不还原的话
    输出时再转义一次就会变成 \\\\\\"（实测出现过）。
    """
    out = []
    i = 0
    while i < len(s):
        c = s[i]
        if c == "\\" and i + 1 < len(s):
            nxt = s[i + 1]
            if nxt == '"':
                out.append('"')
            elif nxt in "ntr":
                out.append(" ")
            elif nxt == "\\":
                out.append("\\")
            else:
                out.append(nxt)
            i += 2
            continue
        out.append(c)
        i += 1
    return "".join(out)


def clean_ws(s: str) -> str:
    """只把换行/连续空白压成单空格（解析阶段用，不转义）。"""
    s = (s or "").replace("\r", " ").replace("\n", " ")
    return re.sub(r"\s+", " ", s).strip()


def escape_annot(s: str) -> str:
    """把文本转成 thrift 注解字面量内容（转义反斜杠与双引号）。只在**输出**时调用，
    解析阶段若也转义就会双重转义（实测出现过 7 层反斜杠）。"""
    return s.replace("\\", "\\\\").replace('"', '\\"')


def enum_values_of(jtype: str, resolver, pkg: str) -> list:
    """字段类型若是 Java 枚举，返回其常量名列表（Jackson 按 name() 序列化）。"""
    base, _ = strip_generics(jtype)
    cls = resolver.find(base, pkg)
    if cls is not None and cls.kind == "enum" and cls.enum_values:
        return [v[0] for v in cls.enum_values]
    return []


def is_map_any_value(t: str) -> bool:
    """类型树里是否出现 Map<*, Object>（可能是 list 里层的 map，如 taints）。"""
    if not t:
        return False
    base, args = strip_generics(t)
    if base in MAPY:
        return len(args) > 1 and is_any(args[1])
    return any(is_map_any_value(a) for a in args)


class TypeResolver:
    def __init__(self, classes):
        self.by_fqn = {c.fqn: c for c in classes}
        self.by_simple = defaultdict(list)
        for c in classes:
            self.by_simple[c.name].append(c)
            if c.outer:
                self.by_simple[f"{c.outer}.{c.name}"].append(c)
        self.names = {}          # fqn -> thrift 名

    def find(self, jtype: str, cur_pkg: str):
        """按简单名/嵌套名在包内优先、其次全局唯一定位类（自动剥离泛型实参）。"""
        jtype = jtype.strip()
        if jtype.endswith("[]"):
            return None
        base, _args = strip_generics(jtype)
        cand = self.by_simple.get(base)
        if not cand:
            return None
        if len(cand) == 1:
            return cand[0]
        # 同名多类：优先同包
        same = [c for c in cand if c.pkg == cur_pkg]
        if len(same) == 1:
            return same[0]
        # 再试 "Outer.Inner" 形式
        if "." in base:
            tail = base.split(".")[-1]
            head = ".".join(base.split(".")[:-1])
            for c in cand:
                if c.outer and c.outer.endswith(head) and c.name == tail:
                    return c
        return None

    def thrift_name(self, fqn: str) -> str:
        # 本地名出口 ⇒ 统一过品牌化规则（上游名仍留在 names 之外：溯源注释用 c.fqn）
        return local_type_name(self.names.get(fqn, fqn.split(".")[-1]))

    @staticmethod
    def substitute(jtype: str, mapping: dict) -> str:
        """把形参名替换成实参：'T' + {T: KuboardUserSpec} → 'KuboardUserSpec'。"""
        if not mapping:
            return jtype
        for k, v in mapping.items():
            jtype = re.sub(rf"\b{re.escape(k)}\b", v.replace("\\", "\\\\"), jtype)
        return jtype

    def flatten_fields(self, c: JClass, mapping=None, depth=0) -> list:
        """父类字段在前、子类字段在后，并自顶向下完成泛型实参替换。

        mapping 绑定的是 **当前类** 的类型形参：
          KuboardUser extends KuboardObject<KuboardUserSpec, KuboardUserStatus>
        ⇒ KuboardObject 的字段 spec:T → KuboardUserSpec、status:S → KuboardUserStatus
        """
        mapping = mapping or {}
        out = []
        if depth < 8 and c.extends:
            sc = self.find(c.extends, c.pkg)
            if sc:
                _b, args = strip_generics(c.extends)
                child_map = dict(zip(sc.type_params, args))
                out += self.flatten_fields(sc, child_map, depth + 1)
        for f in c.fields:
            out.append(JField(f.name, self.substitute(f.jtype, mapping), list(f.anyof),
                              f.required, f.format, f.desc, list(f.enum_vals), dict(f.cons)))
        return out


# ---------------------------------------------------------------- 域（IDL 拆分维度）
#
# 一个域 = 一个 IDL 文件 = 一个 Go 包。域取自上游 Java 包路径的第 3 段
# （cn.kuboard.<domain>.*）—— 沿用上游自己的包划分，不另造维度。
#
# 拆分后跨域引用用 thrift 的「包含前缀」限定名（<domain>.Type），
# 并在文件头 include 对应的 IDL。thriftgo **不会**把 include 进来的类型
# 复制进当前包 ⇒ 每个类型只存在于一个包里，跨包走 Go import。
#
# ⚠️ 为什么不用 `namespace go kubuddy.model`：那是一个**假的**命名空间 ——
#    生成出来的 Go 包名是 `model`（取末段），与声明名不符，且 316 个结构体
#    全塞进一个包，域边界完全消失。删掉它、按域拆文件后，
#    包名与文件名一致（<domain>.thrift ⇒ package <domain>），域边界在代码里可见。
#
# ⚠️ **文件名 = 包名**：IDL 里没有 namespace 行 ⇒ thriftgo 用**文件名**派生
#    Go 包名。所以 IDL 文件名必须与目标包名逐字一致（auth.thrift ⇒ package auth）。


# ---- 本地类型名的品牌化规则 ----------------------------------------------
#
# 上游 Java 的类名带 Kuboard 前缀（KuboardUser / KuboardMetadata /
# KuboardPage / KuboardProxyController …）。**本地发射名**一律改用品牌
# Kubuddy：本地名是我们自己的命名，上游名是**关于上游的事实**，两者分开：
#
#   · 本地名（IDL 的 struct / service / 请求结构体 / 方法名）⇒ Kubuddy*
#   · 上游名（IDL 里的溯源注释、routes.meta.json 的 controller 字段、
#     泛型检测用的 KuboardResponse / KuboardPage）⇒ 原样保留。
#
# 规则本体在 tools/brandname.py（生成器与 patch_handlers.py 共用一份）。
def domain_of_fqn(fqn: str) -> str:
    """Java FQN → 域。cn.kuboard.<domain>.* ⇒ <domain>。"""
    parts = (fqn or "").split(".")
    if len(parts) >= 3 and parts[0] == "cn" and parts[1] == "kuboard":
        return parts[2]
    return "common"


def domain_of_route(r) -> str:
    """路由 → 域（按控制器所在的 Java 包）。"""
    f = (r.get("file") or "").replace("/", ".")
    parts = f.split(".")
    if len(parts) >= 3 and parts[0] == "cn" and parts[1] == "kuboard":
        return parts[2]
    return "common"


def idl_file_name(domain: str) -> str:
    """域 → IDL 文件名（不含扩展名）。也是 hz 生成的 Go 包名。

    IDL 里没有 namespace 行 ⇒ thriftgo 用文件名派生 Go 包名 ⇒ 两者必须逐字一致。
    """
    return domain


class EmitCtx:
    """一次发射的上下文：当前域 + 跨域依赖集合。

    deps 收集当前文件引用到的其它域 ⇒ 据此生成 include 行。
    """

    def __init__(self, domain: str = ""):
        self.domain = domain
        self.deps: set = set()

    def qualify(self, fqn: str, name: str) -> str:
        """类型名 →（跨域时）thrift 包含前缀限定名。"""
        dep = domain_of_fqn(fqn)
        if not self.domain or dep == self.domain:
            return name
        self.deps.add(dep)
        return f"{idl_file_name(dep)}.{name}"


# 分页包装由专门机制实例化（payload 归属、list/分页字段），不参与通用具体化，
# 否则会生成同名重复 struct。
PAGE_PACKS = {"KuboardPage", "KuboardContinuePage"}


def concrete_name(cls, args) -> str:
    """泛型实例化名：KuboardStatus<String> ⇒ KubuddyStatusString（品牌随仓改）。"""
    suffix = ""
    for a in args:
        base, _ = strip_generics(a)
        suffix += java_simple(base.split("<")[0])
    return local_type_name(cls.name) + suffix


def map_type(t: str, resolver: TypeResolver, cur_pkg: str, seen=None, ctx: EmitCtx | None = None) -> str:
    """Java 类型 → thrift 类型名。

    **Java 枚举在 JSON 里是字符串**（Jackson 按 name() 序列化），
    所以枚举类型统一映射为 thrift `string`，不能映射成结构体 ——
    否则前端会收到 {"kubeconfig":"","token":""} 而不是 "kubeconfig"。

    ctx 非空时，跨域类型会带上包含前缀限定名（并登记 include 依赖）。
    """
    seen = seen or set()
    t = t.strip()
    if t in PRIMITIVES:
        return PRIMITIVES[t]
    base, args = strip_generics(t)
    if base in LISTY:
        inner = map_type(args[0], resolver, cur_pkg, seen, ctx) if args else "string"
        return f"list<{inner}>"
    if base in MAPY:
        k = map_type(args[0], resolver, cur_pkg, seen, ctx) if args else "string"
        v = map_type(args[1], resolver, cur_pkg, seen, ctx) if len(args) > 1 else "string"
        return f"map<{k},{v}>"
    cls = resolver.find(t, cur_pkg)
    if cls:
        if cls.kind == "enum":
            return "string"
        # 泛型类被当作字段类型使用（KuboardStatus<String>）⇒ 需要**具体化**：
        # 原版 springdoc 会生成 KuboardStatusString 这种实例化 schema。
        # 无实参的泛型类无法表达，退化成 string（JSON 安全）。
        if cls.type_params:
            if not args:
                return "string"
            name = concrete_name(cls, args)
            return ctx.qualify(cls.fqn, name) if ctx else name
        name = resolver.thrift_name(cls.fqn)
        return ctx.qualify(cls.fqn, name) if ctx else name
    if base in PRIMITIVES:
        return PRIMITIVES[base]
    # 未知类型：退化成 string（JSON 安全）
    return "string"


# ------------------------------------------------------------------ 主流程

def split_var(v: str):
    """拆分 Spring 路径变量：'path:[^\\.]*' → ('path', '[^\\.]*')；'uid' → ('uid', None)。"""
    m = re.match(r"^([A-Za-z_]\w*)\s*:\s*(.+)$", v)
    if m:
        return m.group(1), m.group(2)
    return v, None


def regex_allows_slash(rx: str) -> bool:
    """Spring 的正则变量若能匹配 '/'，其语义等价于 catch-all。

    Spring Boot 3 用 PathPatternParser：`/{path:[^\\.]*}` 能跨 '/' 匹配，
    这正是 Kuboard SPA 兜底（forward:/index.html）能覆盖深层路由的原因。
    """
    rx = rx.strip()
    if not rx:
        return False
    m = re.search(r"\[\^([^\]]*)\]", rx)
    if m:
        excluded = m.group(1)
        return "/" not in excluded.replace("\\\\", "")
    # 正则表达式（如 .*）默认可以匹配 '/'
    return True


def spring_path_to_hertz(path: str):
    """Spring 路径 → Hertz 路径。返回 (hertz_path, merged_vars, regex_vars)。

    Hertz 一个路径段只允许一个参数（否则 tree.checkPathValid panic）。
    Spring 的 `{protocol}:{name}:{port}` 合并为 `:protocol_name_port`。
    """
    merged = {}
    regex_vars = {}
    segs = []
    for seg in path.split("/"):
        vs = re.findall(r"\{([^}]+)\}", seg)
        if not vs:
            if seg == "**":
                # Spring 的 '**'（匹配零或多段）→ Hertz 的 catch-all（要求至少一段）
                segs.append("*path")
                continue
            segs.append(seg)
            continue
        at_root = all(s == "" for s in segs)
        if len(vs) == 1:
            v = vs[0]
            if v.startswith("*"):
                segs.append("*" + v[1:])
                continue
            name, rx = split_var(v)
            if rx:
                regex_vars[name] = rx
                if at_root and regex_allows_slash(rx):
                    # 单段 + 正则可跨 '/' ⇒ 用根 catch-all
                    segs.append("*" + name)
                    continue
            segs.append(":" + name)
        else:
            key = "_".join(split_var(v)[0].replace("*", "") for v in vs)
            merged[key] = [split_var(v)[0] for v in vs]
            segs.append(":" + key)
    return "/".join(segs), merged, regex_vars


def thrift_field_id(n: int) -> int:
    return n


def main() -> int:
    java_root = Path(sys.argv[1])
    routes_json = Path(sys.argv[2])
    out_idl = Path(sys.argv[3])   # 输出目录（按域写出多个 IDL 文件）
    out_meta = Path(sys.argv[4])

    classes = []
    for p in sorted(java_root.rglob("*.java")):
        classes += parse_file(p, java_root)
    resolver = TypeResolver(classes)

    routes = json.loads(routes_json.read_text())["routes"]

    # 源码缺失的 DTO 补充定义（可选）。反编译丢类的场景下，路由表仍引用
    # `Outer.Inner`，但源码里没有该类的定义 ⇒ 用 tools/extra-dtos.json 兜底，
    # 字段来源在那里逐条注明（本仓实现 + 原版 /v3/api-docs 交叉核对）。
    extra_path = Path(__file__).resolve().parent / "extra-dtos.json"
    EXTRA = {}
    EXTRA_FIELDS = {}
    if extra_path.exists():
        _doc = json.loads(extra_path.read_text()) or {}
        EXTRA = _doc.get("types", {})
        # 字段级补丁：类在源码里存在但个别字段缺失（反编译不全）时用
        EXTRA_FIELDS = _doc.get("field_patches", {})
    extra_need = set()

    # ---- 1. 收集需要进 IDL 的类型 -------------------------------------
    need = set()

    def add_type(t: str, pkg: str):
        base, args = strip_generics(t.strip())
        # 传输层包装（ResponseEntity<T> / Optional<T>）：剥掉后按负载类型继续。
        # 不剥的后果是整棵类型图丢失 —— 实测 helm 的 HelmChart* 与 node-shell 的
        # StartNodeShellResult 全部因此没进 IDL，文档里对应接口的响应是空壳。
        if base in OUTER_WRAPPERS:
            for a in args:
                add_type(a, pkg)
            return
        if base in LISTY:
            if args:
                add_type(args[0], pkg)
            return
        if base in MAPY:
            for a in args:
                add_type(a, pkg)
            return
        if base in PAGE_LIKE:
            # 泛型分页类本身不生成结构体，只把负载类型纳入
            if args:
                add_type(args[0], pkg)
            return
        if base in PRIMITIVES or base in INJECTED:
            return
        c = resolver.find(t, pkg)
        if c and c.fqn not in need:
            need.add(c.fqn)
            resolve_super(c)
            return
        if c is None and base in EXTRA:
            extra_need.add(base)

    def resolve_super(c: JClass):
        if c.extends:
            base, args = strip_generics(c.extends)
            if base in PRIMITIVES:
                return
            sc = resolver.find(c.extends, c.pkg)
            if sc:
                if sc.fqn not in need:
                    need.add(sc.fqn)
                    resolve_super(sc)
                for a in args:
                    add_type(a, c.pkg)

    # 泛型包装类：KuboardResponse<X> / KuboardPage<X> / KuboardContinuePage<X>
    PAGE_LIKE = {"KuboardPage", "KuboardContinuePage"}
    # Spring 的传输层包装：只是 HTTP 容器，不改变 DTO 结构
    OUTER_WRAPPERS = {"ResponseEntity", "HttpEntity", "Optional"}

    def unwrap(t: str):
        """返回 (包装类名, 负载类型) —— 负载类型可能为空。"""
        base, args = strip_generics(t.strip())
        return base, (args[0] if args else "")

    for r in routes:
        pkg = ""
        # 响应类型
        rt = r["return_type"].strip()
        if rt and rt not in ("void", ""):
            base, payload = unwrap(rt)
            # 响应常见 ResponseEntity<KuboardResponse<X>>：先剥传输层包装（可能嵌套）
            while base in OUTER_WRAPPERS and payload:
                base, payload = unwrap(payload)
            if base in PRIMITIVES:
                pass
            elif base in PAGE_LIKE:
                if payload:
                    add_type(payload, pkg)
            elif base == "KuboardResponse":
                if payload:
                    add_type(payload, pkg)
            else:
                add_type(rt, pkg)
        # 请求体
        for p in r["params"]:
            t = p["type"].strip()
            if not t or t in INJECTED:
                continue
            if p["ann"] == "RequestBody":
                add_type(t, pkg)
            elif p["ann"] in ("RequestParam", "PathVariable", "RequestHeader"):
                # 查询/路径参数的类型同样是 IDL 里引用的结构体，必须纳入类型图
                base, _ = strip_generics(t)
                if base not in PRIMITIVES and base not in INJECTED:
                    add_type(t, pkg)

    # ---- 2. thrift 命名（处理同名类） ---------------------------------
    by_name = defaultdict(list)
    for fqn in need:
        by_name[resolver.thrift_name(fqn)].append(fqn)
    for tname, fqns in by_name.items():
        if len(fqns) == 1:
            resolver.names[fqns[0]] = tname
        else:
            # 用包名末段做前缀消歧
            for fqn in fqns:
                pkg = fqn.rsplit(".", 1)[0]
                prefix = "".join(w.capitalize() for w in pkg.split(".") if w and w not in ("cn", "kuboard", "model"))
                resolver.names[fqn] = f"{prefix}_{tname}"

    # ---- 3. 收集每个类的字段类型，扩张 need ---------------------------
    changed = True
    while changed:
        changed = False
        for fqn in list(need):
            c = resolver.by_fqn[fqn]
            for f in resolver.flatten_fields(c):
                before = len(need)
                add_type(f.jtype, c.pkg)
                if len(need) != before:
                    changed = True
                # @Schema(anyOf={A,B}) 的候选类也是真实的响应/字段结构，
                # 必须一起进类型图（原版 springdoc 会为它们各自生成 schema）
                for cand in f.anyof:
                    before = len(need)
                    add_type(cand, c.pkg)
                    if len(need) != before:
                        changed = True

    # ---- 4. 生成 thrift（按域拆成多个 IDL 文件） --------------------------
    #
    # 每个域一个文件、一个 Go 包。跨域类型引用带包含前缀限定名，
    # 并在文件头 include 对应 IDL（thriftgo 不会复制 include 的类型）。
    L_by = defaultdict(list)      # 域 → IDL 正文行
    deps_by = defaultdict(set)    # 域 → 引用到的其它域

    def emit(domain, *lines):
        L_by[domain].extend(lines)

    emitted = set()

    def emit_struct(c: JClass):
        if c.fqn in emitted:
            return
        emitted.add(c.fqn)
        if c.kind == "enum":
            # Java 枚举在 JSON 中是字符串，不需要结构体
            return
        if c.type_params and c.name not in PAGE_PACKS:
            # 泛型类本体不可实例化（原版 springdoc 也不生成），
            # 只生成下面「具体化」那一批（KubuddyStatusString 等）
            return
        domain = domain_of_fqn(c.fqn)
        ctx = EmitCtx(domain)
        emit(domain, f"// {c.fqn}")
        # 类级 @Schema(description) 也要带出去（原版会把类说明放在 schema 顶层）
        tail_ann = ""
        if c.desc:
            tail_ann = ' (api.desc = "%s")' % clean_annot_text(c.desc)
        emit(domain, f"struct {resolver.thrift_name(c.fqn)} {{")
        i = 1
        for f in resolver.flatten_fields(c):
            tt = map_type(f.jtype, resolver, c.pkg, ctx=ctx)
            fname = re.sub(r"[^A-Za-z0-9_]", "_", f.name)
            if not fname or fname[0].isdigit():
                fname = "f_" + fname
            # thrift 的类型系统表达不了「多态 / 任意类型 / 时间语义」，
            # 只能靠注解把这些信息带到 OpenAPI 生成端（swagger_thrift.go 读取）。
            anns = []
            if f.anyof:
                anns.append('api.anyof = "%s"' % "|".join(local_type_name(x) for x in f.anyof))
            if f.format:
                anns.append('api.format = "%s"' % f.format)
            elif is_datetime(f.jtype):
                anns.append('api.format = "date-time"')
            if is_any(f.jtype):
                anns.append('api.any = "1"')
            elif is_map_any_value(f.jtype):
                anns.append('api.anyvalue = "1"')
            desc_txt = f.desc
            if not desc_txt:
                # 字段自身没写描述时，用其类型的类级 @Schema(description)
                rc = resolver.find(f.jtype, c.pkg)
                if rc is not None:
                    desc_txt = rc.desc
            if desc_txt:
                anns.append('api.desc = "%s"' % clean_annot_text(desc_txt))
            evals = f.enum_vals or enum_values_of(f.jtype, resolver, c.pkg)
            if evals:
                anns.append('api.enum = "%s"' % "|".join(clean_annot_text(v) for v in evals))
            for ck, cv in sorted((f.cons or {}).items()):
                anns.append('api.constraint_%s = "%s"' % (ck, clean_annot_text(str(cv))))
            ann = (" (" + ", ".join(anns) + ")") if anns else ""
            kw = "required " if f.required else ""
            emit(domain, f"  {i}: {kw}{tt} {fname}{ann},")
            i += 1
        # 源码缺失的个别字段（反编译不全）在这里补，见 tools/extra-dtos.json 的 field_patches
        patch = EXTRA_FIELDS.get(resolver.thrift_name(c.fqn)) or EXTRA_FIELDS.get(c.name)
        for pair in patch or []:
            # [name, type, description?]
            ann2 = ""
            if len(pair) > 2 and pair[2]:
                ann2 = ' (api.desc = "%s")' % clean_annot_text(pair[2])
            emit(domain, f"  {i}: {pair[1]} {pair[0]}{ann2},")
            i += 1
        emit(domain, "}" + tail_ann)
        emit(domain, "")
        deps_by[domain] |= ctx.deps

    for fqn in sorted(need):
        emit_struct(resolver.by_fqn[fqn])

    # 补充定义同样要输出，否则那些接口的响应在文档里仍是空壳
    for key in sorted(extra_need):
        spec = EXTRA[key]
        domain = spec["domain"]
        emit(domain, "// %s（补充定义：反编译源码缺失，见 tools/extra-dtos.json）" % key)
        emit(domain, "struct %s {" % spec["thrift_name"])
        for i, pair in enumerate(spec["fields"], 1):
            emit(domain, "  %d: %s %s," % (i, pair[1], pair[0]))
        emit(domain, "}")
        emit(domain, "")

    # 分页包装：生成具体化结构
    #
    # 分页包装体归**负载类型所在的域**（KuboardPage_KuboardCluster → cluster 域），
    # 这样「包装体与其负载同域」，跨域路由再按跨域引用处理 ⇒ 归属唯一、无歧义。
    page_specs = {}
    for r in routes:
        rt = (r["return_type"] or "").strip()
        if not rt:
            continue
        base, args = strip_generics(rt)
        if base == "KuboardResponse" and args:
            ibase, iargs = strip_generics(args[0])
            if ibase in PAGE_LIKE and iargs and iargs[0].strip() not in ("?", "Object"):
                page_specs.setdefault((ibase, iargs[0]),
                                      page_owner(ibase, iargs[0], resolver, domain_of_route(r)))
        elif base in PAGE_LIKE and args and args[0].strip() not in ("?", "Object"):
            page_specs.setdefault((base, args[0]),
                                  page_owner(base, args[0], resolver, domain_of_route(r)))

    for (base, payload), domain in page_specs.items():
        ctx = EmitCtx(domain)
        tt = payload_thrift(payload, resolver, ctx)
        pname = page_struct_name(base, payload)
        emit(domain, f"// {base}<{payload}> 具体化")
        emit(domain, f"struct {pname} {{")
        emit(domain, f"  1: list<{tt}> list,")
        if base == "KuboardPage":
            emit(domain, "  2: i64 pageNum,")
            emit(domain, "  3: i64 pageSize,")
            emit(domain, "  4: i64 total,")
        else:
            emit(domain, "  2: string continueToken,")
            emit(domain, "  3: i64 limit,")
        emit(domain, "}")
        emit(domain, "")
        deps_by[domain] |= ctx.deps

    # 泛型具体化：字段/响应里出现的 <泛型类><实参> 各生成一个实例化结构
    concrete = set()

    def collect_concrete(t: str, pkg: str):
        base, args = strip_generics(t.strip())
        if not args:
            return
        cls = resolver.find(base, pkg)
        if cls and cls.type_params and cls.name not in PAGE_PACKS:
            key = (cls.fqn, tuple(a.strip() for a in args))
            if key not in concrete:
                concrete.add(key)
                for f in resolver.flatten_fields(cls, dict(zip(cls.type_params, args))):
                    collect_concrete(f.jtype, cls.pkg)
            return
        for a in args:
            collect_concrete(a, pkg)

    for fqn in sorted(need):
        for f in resolver.flatten_fields(resolver.by_fqn[fqn]):
            collect_concrete(f.jtype, resolver.by_fqn[fqn].pkg)

    for (fqn, args) in sorted(concrete):
        cls = resolver.by_fqn[fqn]
        name = concrete_name(cls, list(args))
        domain = domain_of_fqn(fqn)
        ctx = EmitCtx(domain)
        emit(domain, f"// {fqn}<{', '.join(args)}> 具体化")
        emit(domain, f"struct {name} {{")
        i = 1
        for f in resolver.flatten_fields(cls, dict(zip(cls.type_params, args))):
            tt = map_type(f.jtype, resolver, cls.pkg, ctx=ctx)
            fname = re.sub(r"[^A-Za-z0-9_]", "_", f.name)
            if not fname or fname[0].isdigit():
                fname = "f_" + fname
            anns = []
            if f.anyof:
                anns.append('api.anyof = "%s"' % "|".join(local_type_name(x) for x in f.anyof))
            if f.format:
                anns.append('api.format = "%s"' % f.format)
            elif is_datetime(f.jtype):
                anns.append('api.format = "date-time"')
            if is_any(f.jtype):
                anns.append('api.any = "1"')
            elif is_map_any_value(f.jtype):
                anns.append('api.anyvalue = "1"')
            if f.desc:
                anns.append('api.desc = "%s"' % clean_annot_text(f.desc))
            evals = enum_values_of(f.jtype, resolver, cls.pkg)
            if evals:
                anns.append('api.enum = "%s"' % "|".join(clean_annot_text(v) for v in evals))
            ann = (" (" + ", ".join(anns) + ")") if anns else ""
            kw = "required " if f.required else ""
            emit(domain, f"  {i}: {kw}{tt} {fname}{ann},")
            i += 1
        emit(domain, "}")
        emit(domain, "")
        deps_by[domain] |= ctx.deps

    # ---- 5. 请求结构 + service ----------------------------------------
    meta = {"routes": []}
    ctrl_routes = defaultdict(list)
    for r in routes:
        ctrl_routes[r["handler"]].append(r)

    # HEAD 也要映射：上游 @RequestMapping(method = {RequestMethod.HEAD}) 是
    # 真实的 HEAD 探针（K8sFileDownloadController.probe / K8sFileUploadController.probe），
    # 落到 Hertz 上必须是 api.head ⇒ 单独一条路由，而不是靠 GET 的自动 HEAD。
    VERB = {"GET": "get", "POST": "post", "PUT": "put", "DELETE": "delete",
            "PATCH": "patch", "HEAD": "head"}

    for ctrl in sorted(ctrl_routes):
        # ctrl 是**上游**控制器名 ⇒ 本地 service 名品牌化；上游拼写仍留在
        # 下面的溯源注释（// <file> :: <ctrl>.<method>）与 routes.meta.json 里
        svc_name = local_type_name(ctrl)
        req_structs = []
        domain = domain_of_route(ctrl_routes[ctrl][0])
        ctx = EmitCtx(domain)
        for r in ctrl_routes[ctrl]:
            hz_path, merged, regex_vars = spring_path_to_hertz(r["path"])
            method = r["java_method"] or "handler"
            req_name = f"{local_type_name(ctrl)}_{method}_req"

            path_vars = set(re.findall(r"\{([^}]+)\}", r["path"]))
            path_vars = {split_var(v)[0] for v in path_vars if not v.startswith("*")}
            # 按出现顺序的路径变量名：@PathVariable 未写 value 时，Spring 用**模板里的名字**
            path_var_order = [v for v in (split_var(x)[0] for x in re.findall(r"\{([^}]+)\}", r["path"])) if not v.startswith("*")]
            used_path_wires = set()

            fields = []
            seen_names = set()
            raw_body = False

            # fields 元组 = (字段名, 类型, 注解种类, required, not_empty, 线上名)
            #
            # ⚠️ 字段名（thrift 标识符）与**线上名**必须分开：header 名允许 '-'
            #   （@RequestHeader(value="X-User-Role")），thrift 字段名不允许 ⇒
            #   照抄会让 hz 解析报「parse error near Letter … "X"」。
            def add_field(name, jtype, ann, required=True, not_empty=False, wire=None):
                # 去重按 (name, binding)：同名参数可能既在请求体 DTO 里、又是显式
                # @RequestParam（实测 CdController 的 dryRun），二者必须都保留 ——
                # 一个进 body、一个进 query。thrift 结构体那边再按 name 去重。
                key = (name, ann)
                if key in seen_names:
                    return
                seen_names.add(key)
                fields.append((name, jtype, ann, required, not_empty, wire or name))

            # 合并段：整体作为一个 path 参数（其原始变量由它覆盖，不能再单独绑定）
            merged_vars = {v for vs in merged.values() for v in vs}
            for merged_key, orig_vars in merged.items():
                add_field(merged_key, "String", "path")

            for p in r["params"]:
                t = p["type"].strip()
                if not t or t in INJECTED:
                    continue
                base, _ = strip_generics(t)
                if base in INJECTED:
                    continue
                ann = p["ann"]
                wire = p.get("wire") or p["name"]
                if ann == "PathVariable":
                    if p["name"] in merged_vars:
                        continue
                    if wire not in path_vars:
                        # `@PathVariable("ns") String namespace` 或未写 value 时，
                        # 线上名取模板变量（ns），而不是 Java 变量名（namespace）
                        wire = next((v for v in path_var_order if v not in used_path_wires), wire)
                    used_path_wires.add(wire)
                    add_field(p["name"], t, "path", True, wire=wire)
                elif ann == "RequestParam":
                    # 有 defaultValue 的参数**不会**因为缺失而报 400
                    # （Spring：@RequestParam(defaultValue="1") 缺省时用默认值）
                    has_default = p.get("default") is not None
                    add_field(p["name"], t, "query",
                              bool(p.get("required", True)) and not has_default,
                              bool(p.get("not_empty")), wire=wire)
                elif ann == "RequestBody":
                    bcls = resolver.find(t, "")
                    if bcls is not None and bcls.kind == "class" and base not in ("Map", "List", "Set"):
                        # **结构体请求体：把字段内联进请求结构体**
                        # Hertz 的 preBindBody 会把整个 JSON body 反序列化进请求结构体，
                        # 而原系统的请求体就是 DTO 本身（顶层平铺），不是 {"body":{...}}。
                        # 因此这里内联 DTO 的字段，json 标签即原字段名。
                        for bf in resolver.flatten_fields(bcls):
                            bfname = re.sub(r"[^A-Za-z0-9_]", "_", bf.name)
                            if not bfname or bfname[0].isdigit():
                                bfname = "f_" + bfname
                            add_field(bfname, bf.jtype, "json", False)
                    else:
                        # 二进制 / Map / List 请求体：保留为单个 body 字段，
                        # 由业务层直接读取原始字节（K8s 代理需要原样透传）。
                        raw_body = True
                        add_field("body", t, "json", False)
                elif ann == "RequestHeader":
                    add_field(p["name"], t, "header", bool(p.get("required", True)), wire=wire)

            # 路径变量即使没在参数表里显式声明（Spring 允许），也要绑定。
            # 已绑定的判断看 **wire**（线上名），不是 Java 变量名：`namespace` 参数
            # 绑的 wire 是 ns，若按 name 判会再补一个重复的 ns。
            declared_path_wires = {w for (_n, _j, a, _r, _ne, w) in fields if a == "path"}
            for v in sorted(path_vars):
                if v in merged_vars or v in declared_path_wires:
                    continue
                add_field(v, "String", "path")

            emit(domain, f"// {r['file']} :: {ctrl}.{method}")
            emit(domain, f"struct {req_name} {{")
            i = 1
            seen_struct = set()
            for name, jtype, ann, _required, _not_empty, wire in fields:
                if name in seen_struct:
                    continue
                seen_struct.add(name)
                tt = map_type(jtype, resolver, "", ctx=ctx)
                # 字段名 = name（thrift 标识符）；注解字面量 = wire（线上名）。
                if ann == "path":
                    tag = f'api.path = "{wire}"'
                elif ann == "query":
                    tag = f'api.query = "{wire}"'
                elif ann == "json":
                    tag = f'api.body = "{wire}"'
                else:
                    tag = f'api.header = "{wire}"'
                emit(domain, f"  {i}: {tt} {name} ({tag});")
                i += 1
            emit(domain, "}")
            emit(domain, "")
            req_structs.append((req_name, r, hz_path, fields, merged, regex_vars, raw_body))

        emit(domain, f"service {svc_name} {{")
        for req_name, r, hz_path, fields, merged, regex_vars, raw_body in req_structs:
            verb = VERB.get(r["method"], "get")
            resp = response_thrift(r, resolver, ctx, page_specs)
            # hz 把同一 IDL 里的 service 放进同一个 Go 包 ⇒ 方法名必须包内唯一。
            # 用 <Controller><Method> 前缀消歧（KubeApiControllerGet vs KuboardProxyControllerGet）。
            emit(domain, f"  {resp} {go_method_name(local_type_name(ctrl), r['java_method'])}"
                         f"(1: {req_name} req) (api.{verb} = \"{hz_path}\");")
        emit(domain, "}")
        emit(domain, "")
        deps_by[domain] |= ctx.deps

        for req_name, r, hz_path, fields, merged, regex_vars, raw_body in req_structs:
            # 参数描述（@Parameter/@RequestParam 的 description）按 name/wire 索引
            desc_by_name = {}
            for p2 in r["params"]:
                d = (p2.get("description") or "").strip()
                if d:
                    desc_by_name[p2["name"]] = d
                    if p2.get("wire"):
                        desc_by_name[p2["wire"]] = d
            meta["routes"].append({
                "controller": ctrl,
                "java_method": r["java_method"],
                "http_method": r["method"],
                "spring_path": r["path"],
                "hertz_path": hz_path,
                "request_struct": req_name,
                "merged_segments": merged,
                "regex_vars": regex_vars,
                "raw_body": raw_body,
                "fields": [{"name": n, "java_type": j, "binding": a, "required": rq,
                            "not_empty": ne, "wire": w,
                            "description": desc_by_name.get(w) or desc_by_name.get(n) or ""}
                           for n, j, a, rq, ne, w in fields],
                "required_query": [w for n, j, a, rq, _ne, w in fields
                                   if a == "query" and rq],
                # @NotEmpty 的 query 参数：存在但为空串 ⇒ 400（Spring 方法级校验）
                "not_empty_query": [w for n, j, a, rq, ne, w in fields
                                    if a == "query" and ne],
                "tag_name": r.get("tag_name") or "",
                "tag_desc": r.get("tag_desc") or "",
                "summary": r.get("summary") or "",
                "description": r.get("description") or "",
                "deprecated": bool(r.get("deprecated")),
                "api_response_500": bool(r.get("api_response_500")),
                "return_type": r["return_type"],
                # 单个 @RequestBody 的 Java 类型（原版 springdoc 的 requestBody 是
                # 对该 DTO 的 $ref；展开成字段后文档侧就只剩 inline object 了）
                "request_body_type": next(
                    (p2["type"] for p2 in r["params"] if p2.get("ann") == "RequestBody"), ""
                ) if len([p2 for p2 in r["params"] if p2.get("ann") == "RequestBody"]) == 1 else "",
                "file": r["file"],
            })

    # ---- 6. 写出：每个域一个 IDL 文件 ---------------------------------
    out_idl.mkdir(parents=True, exist_ok=True)
    written = set()
    for domain in sorted(L_by):
        name = idl_file_name(domain)
        lines = [
            "// Code generated by tools/gen_thrift_idl.py. DO NOT EDIT.",
            "//",
            "// 来源：Kuboard v4.3.3.0 反编译 Java 源码（652 文件） + 路由表（168 条）",
            "// 生成器：tools/gen_thrift_idl.py",
            f"// 域：{domain}（上游 Java 包 cn.kuboard.{domain}.*）",
            "",
        ]
        deps = sorted(deps_by.get(domain, ()))
        if deps:
            lines += [f'include "{idl_file_name(d)}.thrift"' for d in deps]
            lines += [""]
        lines += L_by[domain]
        (out_idl / f"{name}.thrift").write_text("\n".join(lines), encoding="utf-8")
        written.add(f"{name}.thrift")

    # 清理上一轮的 IDL 文件（拆分前的单体 kubuddy.thrift、以及旧命名
    # kubuddy_<域>.thrift 都会被删掉 ⇒ idl/ 里只留本轮写出的那批）
    for old in sorted(out_idl.glob("*.thrift")):
        if old.name not in written:
            old.unlink()

    out_meta.parent.mkdir(parents=True, exist_ok=True)
    out_meta.write_text(json.dumps(meta, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"classes={len(classes)} reachable_types={len(need)} routes={len(routes)} "
          f"-> {len(written)} 个 IDL 文件（{out_idl}）")
    return 0


def payload_thrift(t: str, resolver: TypeResolver, ctx: EmitCtx | None = None) -> str:
    """负载类型 → thrift 类型（处理 List/Map/直接类）。"""
    t = (t or "").strip()
    if not t:
        return "string"
    base, args = strip_generics(t)
    if base in LISTY:
        return f"list<{payload_thrift(args[0], resolver, ctx)}>" if args else "list<string>"
    if base in MAPY:
        k = payload_thrift(args[0], resolver, ctx) if args else "string"
        v = payload_thrift(args[1], resolver, ctx) if len(args) > 1 else "string"
        return f"map<{k},{v}>"
    if base in PRIMITIVES:
        return PRIMITIVES[base]
    c = resolver.find(t, "")
    if not c:
        return "string"
    if c.kind == "enum":
        return "string"
    name = resolver.thrift_name(c.fqn)
    return ctx.qualify(c.fqn, name) if ctx else name


def go_method_name(ctrl: str, java_method: str) -> str:
    """thrift 方法名 ⇒ 唯一且合法的 Go 导出名。

    hz 会把同一 IDL 里所有 service 的 handler 放进**同一个** Go 包，
    因此方法名必须全局唯一：'get' 在 KubeApiController 与 KubuddyProxyController
    都存在 ⇒ 用 '<Controller><Method>' 消歧（本地名已品牌化 ⇒ KubuddyProxyController）。
    """
    m = (java_method or "handler").strip()
    if not m:
        m = "handler"
    return f"{ctrl}{m[0].upper()}{m[1:]}"


def page_struct_name(base: str, payload: str) -> str:
    # base/payload 进来时是**上游**拼写（KuboardPage<KuboardCluster>）⇒ 本地名品牌化
    return f"{local_type_name(base)}_{re.sub(r'[^A-Za-z0-9_]', '_', local_type_name(payload))}"


def page_owner(base: str, payload: str, resolver: TypeResolver, fallback: str) -> str:
    """分页包装体归属的域：负载类型所在的域（负载不是类时退回路由域）。"""
    c = resolver.find(payload, "")
    if c is not None:
        return domain_of_fqn(c.fqn)
    return fallback


def _qualify_page(name: str, key, ctx: EmitCtx | None, pages) -> str:
    """分页包装体跨域引用 → 限定名 + 登记 include 依赖。"""
    if ctx is None or not pages:
        return name
    owner = pages.get(key)
    if owner and owner != ctx.domain:
        ctx.deps.add(owner)
        return f"{idl_file_name(owner)}.{name}"
    return name


def response_thrift(r, resolver, ctx: EmitCtx | None = None, pages=None) -> str:
    """路由响应类型 → thrift 类型名（返回负载本身，外层信封在 biz 层手工包）。

    需要拆开嵌套泛型：KuboardResponse<KuboardPage<KuboardCluster>> ⇒ KuboardPage_KuboardCluster
    """
    rt = (r["return_type"] or "").strip()
    if not rt or rt == "void":
        return "string"
    base, args = strip_generics(rt)
    if base in PRIMITIVES:
        return PRIMITIVES[base]
    if base == "KuboardResponse":
        if not args:
            return "string"
        ibase, iargs = strip_generics(args[0])
        if ibase in ("KuboardPage", "KuboardContinuePage") and iargs:
            return _qualify_page(page_struct_name(ibase, iargs[0]),
                                 (ibase, iargs[0]), ctx, pages)
        return payload_thrift(args[0], resolver, ctx)
    if base in ("KuboardPage", "KuboardContinuePage") and args:
        return _qualify_page(page_struct_name(base, args[0]),
                             (base, args[0]), ctx, pages)
    return payload_thrift(rt, resolver, ctx)


if __name__ == "__main__":
    raise SystemExit(main())
