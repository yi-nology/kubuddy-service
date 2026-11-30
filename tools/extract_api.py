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

HTTP = {
    "GetMapping": "GET",
    "PostMapping": "POST",
    "PutMapping": "PUT",
    "DeleteMapping": "DELETE",
    "PatchMapping": "PATCH",
    "RequestMapping": "ANY",
}

# 形如 @PathVariable("uid") / @RequestParam(value = "x", required = false)
PARAM_ANN = re.compile(
    r"@(PathVariable|RequestParam|RequestBody|RequestHeader|ModelAttribute)\b"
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
        clean = re.sub(r"@\w+(\([^)]*\))?", " ", raw)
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
                vm = re.search(r'\bvalue\s*=\s*"((?:[^"\\]|\\.)*)"', aargs)
                if vm and not pname:
                    pname = vm.group(1)
            elif kind == "PathVariable":
                vm = re.search(r'\bvalue\s*=\s*"((?:[^"\\]|\\.)*)"', aargs)
                if vm and not pname:
                    pname = vm.group(1)
                required = True
        params.append(
            {
                "name": pname,
                "type": ptype,
                "ann": ann_kind,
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
                mm = re.search(r"\bmethod\s*=\s*\{?\s*(\w+)", args)
                verbs = [mm.group(1).upper()] if mm else ["ANY"]
            else:
                verbs = [HTTP[kind]]

            tail = text[m.end(): m.end() + 6000]
            java_method, ret_type, params = parse_method(tail)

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
            d = MCP_DESC.search(args)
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
                    "description": (d.group(1)[:400] if d else ""),
                    "meta": meta,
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
