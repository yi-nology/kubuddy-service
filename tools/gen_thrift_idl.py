#!/usr/bin/env python3
"""Java DTO + 路由表 → thrift IDL（cloudwego/hz）生成器。

输入：
  * 反编译出的 Java 源码树（解析 DTO 结构：字段、枚举、getter 推导出的计算属性）
  * extract_api_v2.py 产出的路由表（method / path / 参数注解）

输出：
  * idl/kubuddy.thrift    —— hz 可直接消费（hz new --idl）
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
import json
import re
import sys
from collections import defaultdict
from dataclasses import dataclass, field
from pathlib import Path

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
GETTER_RE = re.compile(
    r"^[ \t]*public[ \t]+(?!class\b)([^\n(;{}]+?)[ \t]+(get|is)([A-Z]\w*)[ \t]*\([ \t]*\)[ \t]*\{",
    re.M,
)

# Spring 容器注入的「伪参数」：不是业务入参，不进 IDL
INJECTED = {
    "HttpServletRequest", "HttpServletResponse", "HttpMethod", "ModelMap",
    "ModelAndView", "HttpHeaders", "Principal", "Authentication",
    "BindingResult", "MultipartFile", "ResponseBodyEmitter", "SseEmitter",
    "javax.servlet.http.HttpServletRequest", "jakarta.servlet.http.HttpServletRequest",
    "jakarta.servlet.http.HttpServletResponse",
}

# Jackson 的默认可见性：字段 PUBLIC_ONLY ⇒ public 字段会被序列化，private 字段经 getter 也会
MODIFIERS = ("public", "protected", "private", "static", "final", "transient", "volatile")


@dataclass
class JField:
    name: str
    jtype: str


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

    @property
    def simple(self) -> str:
        return self.name


def strip_comments(text: str) -> str:
    text = re.sub(r"/\*.*?\*/", "", text, flags=re.S)
    text = re.sub(r"//[^\n]*", "", text)
    # 字符串字面量里的 // 不该被当注释（简单处理：先占位）
    return text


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


def parse_fields(body: str) -> list:
    """逐行解析字段声明，跳过方法、静态字段、注解行。"""
    out = []
    for raw in body.split("\n"):
        line = raw.strip()
        if not line.endswith(";"):
            continue
        if line.startswith("@"):
            continue
        decl = line[:-1].strip()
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
        rest = m.group(2)
        rest = rest.split("=")[0].strip()
        if not rest:
            continue
        parts = rest.rsplit(None, 1)
        if len(parts) != 2:
            continue
        jtype, name = parts[0].strip(), parts[1].strip()
        if not re.match(r"^\w+$", name):
            continue
        out.append(JField(name, jtype))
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


def computed_props(body: str, known_fields: set) -> list:
    """getter 推导出的「计算属性」——Jackson 会把它们序列化进 JSON。"""
    out = []
    for m in GETTER_RE.finditer(body):
        ret, _pfx, name = m.group(1).strip(), m.group(2), m.group(3)
        if name == "Class":
            continue                              # Jackson 显式忽略 getClass()
        prop = name[0].lower() + name[1:]
        if prop in known_fields:
            continue
        out.append(JField(prop, ret))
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
            fields = parse_fields(masked) if kind == "class" else []
            evals = parse_enum_values(masked) if kind == "enum" else []
            known = {f.name for f in fields}
            fields += computed_props(masked, known)
            classes.append(JClass(fqn, pkg, name, outer, kind, ext, tparams, fields, evals))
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
        return self.names.get(fqn, fqn.split(".")[-1])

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
            out.append(JField(f.name, self.substitute(f.jtype, mapping)))
        return out


def map_type(t: str, resolver: TypeResolver, cur_pkg: str, seen=None) -> str:
    """Java 类型 → thrift 类型名。

    **Java 枚举在 JSON 里是字符串**（Jackson 按 name() 序列化），
    所以枚举类型统一映射为 thrift `string`，不能映射成结构体 ——
    否则前端会收到 {"kubeconfig":"","token":""} 而不是 "kubeconfig"。
    """
    seen = seen or set()
    t = t.strip()
    if t in PRIMITIVES:
        return PRIMITIVES[t]
    base, args = strip_generics(t)
    if base in LISTY:
        inner = map_type(args[0], resolver, cur_pkg, seen) if args else "string"
        return f"list<{inner}>"
    if base in MAPY:
        k = map_type(args[0], resolver, cur_pkg, seen) if args else "string"
        v = map_type(args[1], resolver, cur_pkg, seen) if len(args) > 1 else "string"
        return f"map<{k},{v}>"
    cls = resolver.find(t, cur_pkg)
    if cls:
        if cls.kind == "enum":
            return "string"
        return resolver.thrift_name(cls.fqn)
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
    out_thrift = Path(sys.argv[3])
    out_meta = Path(sys.argv[4])

    classes = []
    for p in sorted(java_root.rglob("*.java")):
        classes += parse_file(p, java_root)
    resolver = TypeResolver(classes)

    routes = json.loads(routes_json.read_text())["routes"]

    # ---- 1. 收集需要进 IDL 的类型 -------------------------------------
    need = set()

    def add_type(t: str, pkg: str):
        base, args = strip_generics(t.strip())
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

    # ---- 4. 生成 thrift ----------------------------------------------
    L = []
    L.append("// Code generated by tools/gen_thrift_idl.py. DO NOT EDIT.")
    L.append("//")
    L.append("// 来源：Kuboard v4.3.3.0 反编译 Java 源码（652 文件） + 路由表（168 条）")
    L.append("// 生成器：tools/gen_thrift_idl.py")
    L.append("")
    L.append("namespace go kuboard.model")
    L.append("")

    emitted = set()

    def emit_struct(c: JClass):
        if c.fqn in emitted:
            return
        emitted.add(c.fqn)
        if c.kind == "enum":
            # Java 枚举在 JSON 中是字符串，不需要结构体
            return
        L.append(f"// {c.fqn}")
        L.append(f"struct {resolver.thrift_name(c.fqn)} {{")
        i = 1
        if c.kind == "enum":
            for name, _v in c.enum_values:
                L.append(f"  {i}: string {name},")
                i += 1
        else:
            for f in resolver.flatten_fields(c):
                tt = map_type(f.jtype, resolver, c.pkg)
                fname = re.sub(r"[^A-Za-z0-9_]", "_", f.name)
                if not fname or fname[0].isdigit():
                    fname = "f_" + fname
                L.append(f"  {i}: {tt} {fname},")
                i += 1
        L.append("}")
        L.append("")

    for fqn in sorted(need):
        emit_struct(resolver.by_fqn[fqn])

    # 分页包装：生成具体化结构
    page_specs = {}
    for r in routes:
        rt = (r["return_type"] or "").strip()
        if not rt:
            continue
        base, args = strip_generics(rt)
        if base == "KuboardResponse" and args:
            ibase, iargs = strip_generics(args[0])
            if ibase in PAGE_LIKE and iargs:
                page_specs[(ibase, iargs[0])] = True
        elif base in PAGE_LIKE and args:
            page_specs[(base, args[0])] = True

    for (base, payload), _ in page_specs.items():
        tt = payload_thrift(payload, resolver)
        pname = page_struct_name(base, payload)
        L.append(f"// {base}<{payload}> 具体化")
        L.append(f"struct {pname} {{")
        L.append(f"  1: list<{tt}> list,")
        if base == "KuboardPage":
            L.append("  2: i64 pageNum,")
            L.append("  3: i64 pageSize,")
            L.append("  4: i64 total,")
        else:
            L.append("  2: string continueToken,")
            L.append("  3: i64 limit,")
        L.append("}")
        L.append("")

    # ---- 5. 请求结构 + service ----------------------------------------
    meta = {"routes": []}
    ctrl_routes = defaultdict(list)
    for r in routes:
        ctrl_routes[r["handler"]].append(r)

    VERB = {"GET": "get", "POST": "post", "PUT": "put", "DELETE": "delete", "PATCH": "patch"}

    for ctrl in sorted(ctrl_routes):
        svc_name = ctrl
        req_structs = []
        for r in ctrl_routes[ctrl]:
            hz_path, merged, regex_vars = spring_path_to_hertz(r["path"])
            method = r["java_method"] or "handler"
            req_name = f"{ctrl}_{method}_req"

            path_vars = set(re.findall(r"\{([^}]+)\}", r["path"]))
            path_vars = {split_var(v)[0] for v in path_vars if not v.startswith("*")}

            fields = []
            seen_names = set()
            raw_body = False

            def add_field(name, jtype, ann, required=True, not_empty=False):
                if name in seen_names:
                    return
                seen_names.add(name)
                fields.append((name, jtype, ann, required, not_empty))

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
                if ann == "PathVariable":
                    if p["name"] in merged_vars:
                        continue
                    add_field(p["name"], t, "path", True)
                elif ann == "RequestParam":
                    # 有 defaultValue 的参数**不会**因为缺失而报 400
                    # （Spring：@RequestParam(defaultValue="1") 缺省时用默认值）
                    has_default = p.get("default") is not None
                    add_field(p["name"], t, "query",
                              bool(p.get("required", True)) and not has_default,
                              bool(p.get("not_empty")))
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
                    add_field(p["name"], t, "header", bool(p.get("required", True)))

            # 路径变量即使没在参数表里显式声明（Spring 允许），也要绑定
            for v in sorted(path_vars):
                if v in merged_vars or v in seen_names:
                    continue
                add_field(v, "String", "path")

            L.append(f"// {r['file']} :: {ctrl}.{method}")
            L.append(f"struct {req_name} {{")
            i = 1
            for name, jtype, ann, _required, _not_empty in fields:
                tt = map_type(jtype, resolver, "")
                if ann == "path":
                    tag = f'api.path = "{name}"'
                elif ann == "query":
                    tag = f'api.query = "{name}"'
                elif ann == "json":
                    tag = f'api.body = "{name}"'
                else:
                    tag = f'api.header = "{name}"'
                L.append(f"  {i}: {tt} {name} ({tag});")
                i += 1
            L.append("}")
            L.append("")
            req_structs.append((req_name, r, hz_path, fields, merged, regex_vars, raw_body))

        L.append(f"service {svc_name} {{")
        for req_name, r, hz_path, fields, merged, regex_vars, raw_body in req_structs:
            verb = VERB.get(r["method"], "get")
            resp = response_thrift(r, resolver)
            # hz 把所有 service 的 handler 放进同一个 Go 包 ⇒ 方法名必须全局唯一。
            # 用 <Controller><Method> 前缀消歧（KubeApiControllerGet vs KuboardProxyControllerGet）。
            L.append(f"  {resp} {go_method_name(ctrl, r['java_method'])}"
                     f"(1: {req_name} req) (api.{verb} = \"{hz_path}\");")
        L.append("}")
        L.append("")

        for req_name, r, hz_path, fields, merged, regex_vars, raw_body in req_structs:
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
                            "not_empty": ne}
                           for n, j, a, rq, ne in fields],
                "required_query": [n for n, j, a, rq, _ne in fields
                                   if a == "query" and rq],
                # @NotEmpty 的 query 参数：存在但为空串 ⇒ 400（Spring 方法级校验）
                "not_empty_query": [n for n, j, a, rq, ne in fields
                                    if a == "query" and ne],
                "return_type": r["return_type"],
                "file": r["file"],
            })

    out_thrift.parent.mkdir(parents=True, exist_ok=True)
    out_thrift.write_text("\n".join(L), encoding="utf-8")
    out_meta.parent.mkdir(parents=True, exist_ok=True)
    out_meta.write_text(json.dumps(meta, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"classes={len(classes)} reachable_types={len(need)} routes={len(routes)} "
          f"-> {out_thrift}")
    return 0


def payload_thrift(t: str, resolver: TypeResolver) -> str:
    """负载类型 → thrift 类型（处理 List/Map/直接类）。"""
    t = (t or "").strip()
    if not t:
        return "string"
    base, args = strip_generics(t)
    if base in LISTY:
        return f"list<{payload_thrift(args[0], resolver)}>" if args else "list<string>"
    if base in MAPY:
        k = payload_thrift(args[0], resolver) if args else "string"
        v = payload_thrift(args[1], resolver) if len(args) > 1 else "string"
        return f"map<{k},{v}>"
    if base in PRIMITIVES:
        return PRIMITIVES[base]
    c = resolver.find(t, "")
    if not c:
        return "string"
    if c.kind == "enum":
        return "string"
    return resolver.thrift_name(c.fqn)


def go_method_name(ctrl: str, java_method: str) -> str:
    """thrift 方法名 ⇒ 唯一且合法的 Go 导出名。

    hz 会把同一 IDL 里所有 service 的 handler 放进**同一个** Go 包，
    因此方法名必须全局唯一：'get' 在 KubeApiController 与 KuboardProxyController
    都存在 ⇒ 用 '<Controller><Method>' 消歧。
    """
    m = (java_method or "handler").strip()
    if not m:
        m = "handler"
    return f"{ctrl}{m[0].upper()}{m[1:]}"


def page_struct_name(base: str, payload: str) -> str:
    return f"{base}_{re.sub(r'[^A-Za-z0-9_]', '_', payload)}"


def response_thrift(r, resolver) -> str:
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
            return page_struct_name(ibase, iargs[0])
        return payload_thrift(args[0], resolver)
    if base in ("KuboardPage", "KuboardContinuePage") and args:
        return page_struct_name(base, args[0])
    return payload_thrift(rt, resolver)


if __name__ == "__main__":
    raise SystemExit(main())
