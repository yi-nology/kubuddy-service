#!/usr/bin/env python3
"""从反编译出的 Java 源码抽取**完整**的 REST 路由表。

v1 (extract_api.py) 的缺陷：只认 `value=` / `path=` 关键字，
而 Spring 允许位置参数 `@GetMapping({"/{clusterId}/**"})`，
于是这类注解全部退化成 path="/"（201 条里有 169 条被压扁）。

v2 修正：
  * 位置参数取注解实参里的第一个字符串字面量
  * 同时抽取方法签名（参数名 / 类型 / 注解），供 IDL 生成使用
  * 抽取 produces / consumes、请求体类型、返回值类型
  * 区分类级 @RequestMapping 与方法级 @RequestMapping(method=...)
"""
import json
import re
import sys
from pathlib import Path

METHOD_ANN = re.compile(
    r"@(GetMapping|PostMapping|PutMapping|DeleteMapping|PatchMapping|RequestMapping)\b"
)
STRING_LIT = re.compile(r'"((?:[^"\\]|\\.)*)"')
CLASS_DECL = re.compile(r"^(?:public\s+)?(?:final\s+)?(?:abstract\s+)?class\s+(\w+)", re.M)
MCP_TOOL = re.compile(r"@Tool\b(?!\w)", re.M)
META_ANN = re.compile(r"@KuboardToolMeta\b(?!\w)")
MCP_DESC = re.compile(r'\bdescription\s*=\s*"([^"]*)"')
# Spring AI 的 @ToolParam：描述 + 是否必填（required 缺省 true）。
TOOL_PARAM_ANN = re.compile(r"@ToolParam\b(?!\w)")
# TOOL_DESC_MAX 是 @Tool description 的截断上限。
# 原值 400 会把 v4.3.7.1 新工具的描述**拦腰截断**（如 list_plan_events 结尾
# 停在 "await_plan_eve"），而这些工具在旧版 tools/list 抓取里没有描述可回落
# ⇒ 截断文案会直接进 tools/list。故放宽到 2000（仍远小于上游最长描述）。
TOOL_DESC_MAX = 2000

HTTP = {
    "GetMapping": "GET",
    "PostMapping": "POST",
    "PutMapping": "PUT",
    "DeleteMapping": "DELETE",
    "PatchMapping": "PATCH",
    "RequestMapping": "ANY",
}

# 形如 @PathVariable("uid") / @RequestParam(value = "x", required = false)
#
# ⚠️ 必须容忍**全限定名**：反编译源码里同一个注解有两种写法，
#    `@RequestBody` 与 `@org.springframework.web.bind.annotation.RequestBody`。
#    只匹配简单名时，后者整条参数会被丢掉 —— 实测
#    ClusterController.updateClusterConfig 的 @RequestBody KuboardClusterConfigUpdate
#    就是这样消失的（路由里只剩 uid），文档侧连带丢掉一个 DTO。
PARAM_ANN = re.compile(
    r"@(?:[\w.]+\.)?(PathVariable|RequestParam|RequestBody|RequestHeader|ModelAttribute)\b"
)
SPRING_DEFAULT = "javax.annotation.Nullable"


def read(p: Path) -> str:
    return p.read_text(encoding="utf-8", errors="replace")


def ann_args(text: str, pos: int) -> str:
    """返回注解自己的实参列表文本；无括号时返回空串。"""
    i = pos
    while i < len(text) and text[i] in " \t\r\n":
        i += 1
    if i >= len(text) or text[i] != "(":
        return ""
    depth = 0
    j = i
    while j < len(text):
        c = text[j]
        if c == '"':
            j += 1
            while j < len(text) and text[j] != '"':
                j += 2 if text[j] == "\\" else 1
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
            if depth == 0:
                return text[i + 1: j]
        j += 1
    return ""


def ann_paths(args: str) -> list:
    """抽取注解声明的路径列表。

    优先 `value=` / `path=` 关键字；都没有时取第一个字符串字面量（位置参数）。
    """
    kw = re.search(r'\b(?:value|path)\s*=\s*\{?\s*"((?:[^"\\]|\\.)*)"', args)
    if kw:
        return [kw.group(1)]
    lits = STRING_LIT.findall(args)
    if lits:
        return [lits[0]]
    return []


def parse_request_methods(args: str) -> list:
    r"""抽取 @RequestMapping(method = {...}) 声明的 HTTP 方法列表。

    Spring 的写法有两种，都要认：
      · method = {RequestMethod.HEAD}      —— 枚举常量
      · method = {RequestMethod.GET, RequestMethod.POST} —— 多个方法

    ⚠️ 历史缺陷（2026-12-02 修）：旧实现用 \bmethod\s*=\s*\{?\s*(\w+) 抓第一个词，
    于是 "RequestMethod.HEAD" 抓到的是 **"RequestMethod"**（不是 HEAD）⇒ 路由表里
    出现名为 "REQUESTMETHOD" 的假方法 ⇒ 生成器把 HEAD 探针当成一条独立路由，
    与同路径的 GET 路由在 Hertz 路由树里撞车 ⇒ 注册时 panic
    （"handlers are already registered for path ..."）。
    """
    mm = re.search(r"\bmethod\s*=\s*\{([^}]*)\}", args)
    if not mm:
        # 没有花括号时（method = RequestMethod.HEAD）也能取到
        mm = re.search(r"\bmethod\s*=\s*([^,}\s]+)", args)
        body = mm.group(1) if mm else ""
    else:
        body = mm.group(1)
    verbs = []
    for v in re.findall(r"RequestMethod\.(\w+)", body):
        v = v.upper()
        if v not in verbs:
            verbs.append(v)
    if not verbs:
        for v in re.findall(r"\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|TRACE)\b", body):
            if v not in verbs:
                verbs.append(v)
    return verbs or ["ANY"]


def class_base_path(text: str):
    """类级 @RequestMapping 的路径列表（只看 class 声明之前的）。"""
    m = CLASS_DECL.search(text)
    if not m:
        return []
    head = text[: m.start()]
    anns = list(METHOD_ANN.finditer(head))
    if not anns:
        return []
    last = anns[-1]
    return ann_paths(ann_args(text, last.end()))


def class_produces(text: str) -> list:
    m = CLASS_DECL.search(text)
    head = text[: m.start()] if m else text
    out = []
    for am in re.finditer(r"@RequestMapping\b", head):
        args = ann_args(head, am.end())
        pm = re.search(r"\bproduces\s*=\s*\{([^}]*)\}", args)
        if pm:
            out += STRING_LIT.findall(pm.group(1))
    return out


def split_params(sig: str) -> list:
    """按顶层逗号切分参数列表。"""
    parts, depth, cur, in_str = [], 0, [], False
    i = 0
    while i < len(sig):
        c = sig[i]
        if in_str:
            cur.append(c)
            if c == "\\":
                if i + 1 < len(sig):
                    cur.append(sig[i + 1])
                    i += 2
                    continue
            elif c == '"':
                in_str = False
        elif c == '"':
            in_str = True
            cur.append(c)
        elif c in "<([{":
            depth += 1
            cur.append(c)
        elif c in ">)]}":
            depth -= 1
            cur.append(c)
        elif c == "," and depth == 0:
            parts.append("".join(cur))
            cur = []
        else:
            cur.append(c)
        i += 1
    if "".join(cur).strip():
        parts.append("".join(cur))
    return [p.strip() for p in parts if p.strip()]


def parse_method(tail: str):
    """解析紧跟注解之后的方法签名。

    返回 (java_method, return_type, params[])
    params[i] = {name, type, ann, required, default}
    """
    mm = re.search(
        r"\n\s+(?:public|protected|private)\s+(?!class\b)([\w<>\[\],.?\s]+?)\s+(\w+)\s*\(",
        tail,
    )
    if not mm:
        return None, None, []
    ret_type = mm.group(1).strip()
    name = mm.group(2)
    # 找到与该 "(" 配对的 ")"
    start = mm.end() - 1
    depth, j, in_str = 0, start, False
    while j < len(tail):
        c = tail[j]
        if in_str:
            if c == "\\":
                j += 2
                continue
            if c == '"':
                in_str = False
        elif c == '"':
            in_str = True
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
            if depth == 0:
                break
        j += 1
    sig = tail[start + 1: j]

    params = []
    for raw in split_params(sig):
        anns = []
        for am in PARAM_ANN.finditer(raw):
            anns.append((am.group(1), ann_args(raw, am.end())))
        # 去掉注解（连同实参一起去掉，否则会残留 '("protocol")' 这类碎片）
        # 注解剥离必须按**括号配对 + 字符串感知**扫描：
        # `@Parameter(description = "… key notin (a,b) …")` 里的 ')' 与 ',' 都不能
        # 提前结束注解，否则描述文本会混进参数类型（实测 labelSelector 的类型变成
        # `/ key notin (a,b)") String`）。
        clean = strip_annotations(raw)
        clean = clean.strip().rstrip(",")
        parts = clean.rsplit(None, 1)
        if len(parts) == 2:
            ptype, pname = parts[0].strip(), parts[1].strip()
        else:
            ptype, pname = clean, ""
        pname = pname.split("=")[0].strip()
        # 泛型/数组里的空格要还原，例如 Map<String, Object> opts
        ptype = re.sub(r"\s+", " ", ptype).strip()
        if not pname:
            pname = ptype.split(".")[-1].lower()
        # Java 变量名（thrift 字段名的合法来源）。
        java_name = pname

        # 线上名（query key / header 名 / path 段名）优先取注解里的 value= / name=。
        #
        # ⚠️ 2026-12-02 修：原先只用 Java 变量名，注解里的 value= / name= 被忽略
        # ⇒ 线上名与变量名不同的参数会绑错（实测 4 处，全是对拍差异）：
        #   · @RequestParam(value="logout_token") String logoutToken
        #   · @RequestParam(value="origin")        String originParam
        #   · @RequestHeader(value="X-User-Role")  String userRole
        #   · @RequestHeader(value="Content-Type") String contentType
        wire_name = ""
        for _kind, _aargs in anns:
            vm = re.search(r'\b(?:value|name)\s*=\s*"((?:[^"\\]|\\.)*)"', _aargs)
            if vm:
                wire_name = vm.group(1)
        if wire_name:
            # ⚠️ 2026-12-02 修：线上名 ≠ thrift 字段名。
            #   header 名允许 '-'（如 @RequestHeader(value="X-User-Role")），
            #   但 thrift 字段名是标识符，不允许 '-' ⇒ 直接照抄会让 hz 解析报
            #   「parse error near Letter … "X"」。故两者分开：
            #     · name（thrift 字段名）⇒ Java 变量名（合法标识符）
            #     · wire（api.header / api.query 的字面量）⇒ 注解里的 value=
            pname = java_name
            wire_name_out = wire_name
        else:
            wire_name_out = java_name

        # 参数描述：@Parameter(description=…) 或 @RequestParam(description=…)
        desc = ""
        for _kind, _aargs in anns:
            dm2 = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', _aargs)
            if dm2:
                desc = dm2.group(1)
                break
        # 描述可能写在 @Parameter(description=…) 或参数上的 @Schema(description=…)
        # （实测 UserController 用的是后者）。两者都要看，实参用括号配对解析。
        if not desc:
            for ann_name in ("Parameter", "Schema"):
                am = re.search(r"@(?:[\w.]+\.)?" + ann_name + r"\b", raw)
                if not am:
                    continue
                aargs = ann_args(raw, am.end())
                dm2 = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', aargs)
                if dm2:
                    desc = dm2.group(1)
                    break

        required, default = True, None
        ann_kind = ""
        for kind, aargs in anns:
            ann_kind = kind
            if kind == "RequestParam":
                rm = re.search(r"\brequired\s*=\s*(true|false)", aargs)
                if rm:
                    required = rm.group(1) == "true"
                dm = re.search(r"\bdefaultValue\s*=\s*\"((?:[^\"\\]|\\.)*)\"", aargs)
                if dm:
                    default = dm.group(1)
            elif kind == "PathVariable":
                required = True
            elif kind in ("RequestHeader", "ModelAttribute"):
                # @RequestHeader(name = "X-User-Role", required = false) 同样可选
                rm = re.search(r"\brequired\s*=\s*(true|false)", aargs)
                if rm:
                    required = rm.group(1) == "true"
        params.append(
            {
                "name": pname,
                # wire = **线上名**（query key / header 名 / path 段名），
                # 与 thrift 字段名 name 分开：header 名允许 '-'（X-User-Role），
                # thrift 字段名是标识符不允许 ⇒ 两者不能共用一个值。
                "wire": wire_name_out,
                "type": ptype,
                "ann": ann_kind,
                "description": desc,
                "required": required,
                "default": default,
                # @NotEmpty ⇒ **空串也非法**（Spring 方法级校验）
                # @NotNull 只要求参数存在
                "not_empty": "@NotEmpty" in raw,
            }
        )
    return name, ret_type, params


def extract_routes(root: Path):
    routes = []
    for p in sorted(root.rglob("*.java")):
        text = read(p)
        bases = class_base_path(text)
        produces = class_produces(text)
        cls = p.stem
        # 类级 @Tag(name=…, description=…)：OpenAPI 里 tag 的名字与说明。
        # 原版文档按 Controller 分 34 个 tag（Login / ClusterCache / …），
        # 名字来自这个注解，不是类名推导。
        tag_name = tag_desc = ""
        tagm = re.search(r"@(?:[\w.]+\.)?Tag\b", text)
        if tagm:
            targs = ann_args(text, tagm.end())
            tn = re.search(r'\bname\s*=\s*"((?:[^"\\]|\\.)*)"', targs)
            td = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', targs)
            tag_name = tn.group(1) if tn else ""
            tag_desc = td.group(1) if td else ""
        # 类声明之前的 @RequestMapping 是类级映射，不是方法路由 —— 跳过
        decl = CLASS_DECL.search(text)
        decl_at = decl.start() if decl else 0
        for m in METHOD_ANN.finditer(text):
            if m.start() < decl_at:
                continue
            kind = m.group(1)
            args = ann_args(text, m.end())
            paths = ann_paths(args)
            if kind == "RequestMapping":
                verbs = parse_request_methods(args)
            else:
                verbs = [HTTP[kind]]

            tail = text[m.end(): m.end() + 6000]
            java_method, ret_type, params = parse_method(tail)

            # 方法级注解：@Operation(summary/description)、@Deprecated、@ApiResponse(500)。
            #
            # 这些注解可能写在 @GetMapping **之前**也可能在之后 ⇒ 取「前一个语句边界之后」
            # 到「方法签名之前」的整段上下文，避免误抓上一个方法或漏掉。
            # 窗口要够大：@Operation 里的 requestBody 示例可能上千字符
            window = text[max(0, m.start() - 20000): m.start()]
            before = trailing_operation(window)
            # 方法签名之前的整段（注解可能很长，固定 1200 字符足够覆盖）
            head_end = tail.find("public")
            head = before + tail[:(head_end if 0 < head_end < 3000 else 1200)]
            summary = description = ""
            opm = re.search(r"@(?:[\w.]+\.)?Operation\b", head)
            if opm:
                oargs = ann_args(head, opm.end())
                # 去掉嵌套的 requestBody 定义，只留本操作的 summary/description
                flat = drop_nested_annotation(oargs, "requestBody")
                sm = re.search(r'\bsummary\s*=\s*"((?:[^"\\]|\\.)*)"', flat)
                dm = re.search(r'\bdescription\s*=\s*"((?:[^"\\]|\\.)*)"', flat)
                summary = sm.group(1) if sm else ""
                description = dm.group(1) if dm else ""
            # @Deprecated / @ApiResponses 可能写在 @Operation 之前 ⇒ 在整个窗口里找，
            # 并用「其后剥离注解只剩空白」确认属于本方法
            deprecated = any(
                strip_annotations(window[mm.start():]).strip() == ""
                for mm in re.finditer(r"@Deprecated\b", window)
            )
            # 500 响应常写成 @ApiResponses({@ApiResponse(responseCode = "500", …)})，
            # 嵌套括号用 [^)]* 匹配不到 ⇒ 直接找 responseCode = "500"，同样要求归属本方法
            has500 = False
            for mm in re.finditer(r'responseCode\s*=\s*"500"', window):
                # 取**最外层**注解起点（@ApiResponses 优先于内层 @ApiResponse），
                # 否则从内层起剥会残留 "}, @ApiResponse(...)" 判不出归属
                cands = [window.rfind(pat, 0, mm.start()) for pat in ("@ApiResponses", "@ApiResponse")]
                cands = [c for c in cands if c >= 0]
                if not cands:
                    continue
                if strip_annotations(window[min(cands):]).strip() == "":
                    has500 = True
                    break

            for verb in verbs:
                for bp in (bases or [""]):
                    for sub in (paths or [""]):
                        # Spring 的 PathPatternParser 默认 **不匹配尾斜杠**：
                        #   @RequestMapping("/api/x") + @GetMapping("")  ⇒  /api/x（不是 /api/x/）
                        #   实测原版 v4.3.3.0：/api/config.kuboard.cn/v4/backup/ → 404
                        #                              /api/config.kuboard.cn/v4/backup  → 200
                        # 所以方法级路径为空时不能拼出尾斜杠。
                        if not sub or sub == "/":
                            full = bp.rstrip("/") or "/"
                        else:
                            full = (bp.rstrip("/") + "/" + sub.lstrip("/")) if bp else sub
                        full = re.sub(r"//+", "/", full)
                        if not full:
                            full = "/"
                        routes.append(
                            {
                                "method": verb,
                                "path": full,
                                "handler": cls,
                                "java_method": java_method or "",
                                "return_type": ret_type or "",
                                "tag_name": tag_name,
                                "tag_desc": tag_desc,
                                "summary": summary,
                                "description": description,
                                "deprecated": deprecated,
                                "api_response_500": has500,
                                "params": params,
                                "produces": produces,
                                "file": str(p.relative_to(root)),
                            }
                        )
    # 去重（同一 method+path+java_method 只留一条）
    seen = set()
    uniq = []
    for r in routes:
        k = (r["method"], r["path"], r["java_method"])
        if k in seen:
            continue
        seen.add(k)
        uniq.append(r)
    return uniq


def java_string_value(text: str, pos: int):
    """解析一个 Java 字符串字面量（text[pos] 必须是 '"'）。

    返回 (字面值, 结束下标)。必须自己处理反斜杠转义（引号 / 反斜杠 /
    换行 / unicode）—— 正则会在**转义引号**处截断
    （上游 @Tool description 里就有 clusterId=\"kuboard-dev-128\"）。
    """
    out = []
    i = pos + 1
    while i < len(text):
        c = text[i]
        if c == '"':
            return "".join(out), i + 1
        if c == "\\":
            i += 1
            if i >= len(text):
                break
            e = text[i]
            if e == "n":
                out.append("\n")
            elif e == "t":
                out.append("\t")
            elif e == "r":
                out.append("\r")
            elif e == "b":
                out.append("\b")
            elif e == "f":
                out.append("\f")
            elif e == '"':
                out.append('"')
            elif e == "'":
                out.append("'")
            elif e == "\\":
                out.append("\\")
            elif e == "u":
                hexs = text[i + 1: i + 5]
                try:
                    out.append(chr(int(hexs, 16)))
                    i += 4
                except ValueError:
                    out.append(e)
            else:
                out.append(e)
            i += 1
            continue
        out.append(c)
        i += 1
    return "".join(out), i


def ann_string_arg(args: str, key: str):
    """取注解实参里 key = "字面量" 的值（正确处理转义）。"""
    m = re.search(r"\b" + re.escape(key) + r"\s*=\s*", args)
    if not m:
        return None
    i = m.end()
    while i < len(args) and args[i] in " \t\r\n":
        i += 1
    if i >= len(args) or args[i] != '"':
        return None
    return java_string_value(args, i)[0]


def ann_span(text: str, pos: int):
    """返回注解的结束下标与其实参文本（无括号时实参为空串）。

    ann_args 只给实参；这里还要知道注解**占了多少字符**，才能把
    @ToolParam(description = "...", required = false) 整段从参数文本里剥掉
    ——描述里可能带 ASCII 括号，用正则截断实参会截错。
    """
    i = pos
    while i < len(text) and text[i] in " \t\r\n":
        i += 1
    if i >= len(text) or text[i] != "(":
        return i, ""
    depth = 0
    j = i
    while j < len(text):
        c = text[j]
        if c == '"':
            j += 1
            while j < len(text) and text[j] != '"':
                j += 2 if text[j] == "\\" else 1
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
            if depth == 0:
                return j + 1, text[i + 1: j]
        j += 1
    return len(text), text[i + 1:]


def drop_nested_annotation(s: str, key: str) -> str:
    """删掉 `key = @Xxx(...)` 这段（括号配对），用于剔除 @Operation 里嵌套的
    `requestBody = @RequestBody(description = …)` —— 否则会取到它的 description。"""
    m = re.search(r"\b" + key + r"\s*=\s*@[\w.]+\s*\(", s)
    if not m:
        return s
    start = s.rindex("(", m.start(), m.end())
    depth, i, in_str = 0, start, False
    end = len(s)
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
            if depth == 0:
                end = i + 1
                break
        i += 1
    return s[:m.start()] + s[end:]


def trailing_operation(seg: str) -> str:
    """取 seg 里「最后一个 @Operation 之后」的部分，且要求其后剥离注解只剩空白。

    为什么不用语句边界：@Operation/@ApiResponses 可能紧跟在类声明、上一个方法体、
    或另一个注解块之后，按 '}' / ';' 找边界会把它们切掉（实测
    IngressControllerRegistryController.listIngressControllers、ClusterController 的
    ping-apiserver 都因此丢 summary）。「其后无代码」这一条同时能排除上一个方法的
    @Operation。
    """
    for m in reversed(list(re.finditer(r"@(?:[\w.]+\.)?Operation\b", seg))):
        tail = seg[m.start():]
        if strip_annotations(tail).strip() == "":
            return tail
    return ""


def annotations_only_tail(seg: str) -> str:
    """取 seg 里「最后一个真语句边界之后」的部分（旧实现，保留给非 @Operation 场景）。"""
    for cut in range(len(seg) - 1, -1, -1):
        if seg[cut] in "};":
            if strip_annotations(seg[cut + 1:]).strip() == "":
                return seg[cut + 1:]
    return seg if strip_annotations(seg).strip() == "" else ""


def last_stmt_boundary(s: str) -> int:
    """返回**顶层**语句边界（'}' 或 ';'）的下标，忽略注解/括号内部。

    @ApiResponses({@ApiResponse(...)}) 里的 '}' 属于注解，不能当作方法边界，
    否则注解会被整段切掉（实测 @ApiResponse(500) 因此全部丢失）。
    """
    depth, pos, in_str, i = 0, -1, False, 0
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
        elif c in "({[":
            depth += 1
        elif c in ")}]":
            depth -= 1
            if depth <= 0 and c == "}":
                pos = i
        elif c == ";" and depth == 0:
            pos = i
        i += 1
    return pos


def strip_annotations(raw: str) -> str:
    """剥掉一段文本里的全部注解（连同实参），留下类型 + 名字。"""
    out = []
    i = 0
    while i < len(raw):
        if raw[i] == "@":
            # 必须容忍**全限定注解名**（@org.springframework…RequestBody）：
            # 只认 @\w+ 会停在 "org" 之后，把 ".springframework…" 残留进参数类型。
            m = re.match(r"@[\w.]+", raw[i:])
            if m:
                end = i + m.end()
                span, _ = ann_span(raw, end)
                i = span
                continue
        out.append(raw[i])
        i += 1
    return "".join(out)


# Java 类型 → JSON Schema type（Spring AI 的映射口径）。
JAVA_SCALAR_TO_JSON = {
    "String": "string",
    "CharSequence": "string",
    "Integer": "integer",
    "int": "integer",
    "Long": "integer",
    "long": "integer",
    "Short": "integer",
    "short": "integer",
    "Byte": "integer",
    "byte": "integer",
    "Double": "number",
    "double": "number",
    "Float": "number",
    "float": "number",
    "Boolean": "boolean",
    "boolean": "boolean",
    "Object": "object",
}


# Java 标量 → JSON Schema 的 "format"（上游 Spring AI + victools 的输出口径）。
#
# ⚠️ 口径依据 = 原版 **运行实例** 的 tools/list 抓取（analysis/mcp-tools-schema.json）：
#   · diagnose_workload.metricBaselines（List<Double>）的 items 是
#     {"type":"number","format":"double"}；
#   · 所有 Integer 参数都**没有** format（上游 schema 里 format 只出现这 1 处）。
# ⇒ Integer / BigDecimal / BigInteger 不带 format；Double / Float / Long / Short / Byte 带。
JAVA_SCALAR_TO_JSON_FORMAT = {
    "Double": "double",
    "Float": "float",
    "Long": "int64",
    "Short": "int32",
    "Byte": "int32",
}


def json_schema_format(java_type: str):
    """返回该 Java 类型的 JSON Schema "format"；无 format 时返回 None。

    ⚠️ 只对**标量**有意义；数组请用 json_schema_type 返回的 items_format。
    """
    t = (java_type or "").strip()
    if "." in t:
        t = t.rsplit(".", 1)[1]
    if t.endswith("[]"):
        t = t[:-2]
    return JAVA_SCALAR_TO_JSON_FORMAT.get(t)


def json_schema_type(java_type: str):
    """返回 (type, items_type, items_format)；非数组时后两项为 None。

    items_format = 元素类型的 format（见 JAVA_SCALAR_TO_JSON_FORMAT 的口径依据）。
    """
    t = (java_type or "").strip()
    if "." in t:
        t = t.rsplit(".", 1)[1]
    for coll in ("List<", "Set<", "Collection<", "Iterable<"):
        if t.startswith(coll):
            inner = t[len(coll): t.rfind(">")] if ">" in t else ""
            itype, ifmt, _ = json_schema_type(inner) if inner else ("object", None, None)
            return "array", itype, ifmt
    if t.startswith("Map<"):
        return "object", None, None
    if t.endswith("[]"):
        itype, ifmt, _ = json_schema_type(t[:-2])
        return "array", itype, ifmt
    return JAVA_SCALAR_TO_JSON.get(t, "object"), None, json_schema_format(t)


def parse_tool_params(tail: str):
    """抽取 @Tool 方法的参数。

    返回 [{name, java_type, required, description, schema_type, items_type}]。
    required 取 @ToolParam(required=...)；Spring AI 的 ToolParam.required()
    缺省是 **true**（不写 required= 即必填）。
    """
    mm = re.search(r"\n\s+public\s+[\w<>\[\],.?\s]+?\s+(\w+)\s*\(", tail)
    if not mm:
        return []
    start = mm.end() - 1
    depth, j, in_str = 0, start, False
    while j < len(tail):
        c = tail[j]
        if in_str:
            if c == "\\":
                j += 2
                continue
            if c == '"':
                in_str = False
        elif c == '"':
            in_str = True
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
            if depth == 0:
                break
        j += 1
    sig = tail[start + 1: j]

    params = []
    for raw in split_params(sig):
        desc = ""
        required = True
        for am in TOOL_PARAM_ANN.finditer(raw):
            aargs = ann_args(raw, am.end())
            dv = ann_string_arg(aargs, "description")
            if dv is not None:
                desc = dv
            rm = re.search(r"\brequired\s*=\s*(true|false)", aargs)
            if rm:
                required = rm.group(1) == "true"
        clean = strip_annotations(raw).strip()
        parts = clean.rsplit(None, 1)
        if len(parts) == 2:
            ptype, pname = parts[0].strip(), parts[1].strip()
        else:
            ptype, pname = clean, ""
        pname = pname.split("=")[0].strip()
        if not pname:
            continue
        stype, items, items_fmt = json_schema_type(ptype)
        params.append(
            {
                "name": pname,
                "java_type": ptype,
                "required": required,
                "description": desc,
                "schema_type": stype,
                "items_type": items,
                "format": json_schema_format(ptype),
                "items_format": items_fmt,
            }
        )
    return params


def extract_mcp_tools(root: Path):
    """抽 MCP 工具：Spring AI 的 @Tool 无 name 属性 ⇒ 工具名 = Java 方法名。

    同时抽取自定义的 @KuboardToolMeta（scope / apiGroup / resource / dangerLevel 等）。
    """
    tools = []
    for p in sorted(root.rglob("*.java")):
        text = read(p)
        if "@Tool" not in text:
            continue
        for m in MCP_TOOL.finditer(text):
            args = ann_args(text, m.end())
            d = ann_string_arg(args, "description")
            tail = text[m.end(): m.end() + 8000]
            mm = re.search(r"\n\s+public\s+[\w<>\[\],.?\s]+?\s+(\w+)\s*\(", tail)
            meta = {}
            km = META_ANN.search(tail)
            if km:
                margs = ann_args(tail, km.end())
                for field in (
                    "scopeType", "apiGroup", "resource", "verb", "dangerLevel",
                    "dryRunSupported", "kuboardSkipRbac",
                ):
                    fm = re.search(rf"\b{field}\s*=\s*([^,)\n]+)", margs)
                    if fm:
                        meta[field] = fm.group(1).strip()
            tools.append(
                {
                    "name": mm.group(1) if mm else "",
                    "description": (d[:TOOL_DESC_MAX] if d else ""),
                    "meta": meta,
                    "params": parse_tool_params(tail),
                    "file": str(p.relative_to(root)),
                }
            )
    return tools


def main() -> int:
    root = Path(sys.argv[1])
    out = Path(sys.argv[2])
    routes = extract_routes(root)
    tools = extract_mcp_tools(root)
    out.write_text(
        json.dumps({"routes": routes, "mcp_tools": tools}, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )
    print(f"routes={len(routes)} mcp_tools={len(tools)} -> {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
