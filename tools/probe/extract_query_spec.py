#!/usr/bin/env python3
"""从 Java 控制器源码抽取 **query 参数规格**（真相源）。

产出：每个 (method, path) 的 query 参数列表：
  name / java_type / required / default / min / max / date_format / enum_values

判据依据：Spring 的 @RequestParam 语义
  · required=true  缺参 ⇒ MissingServletRequestParameterException
  · defaultValue   缺参 ⇒ 用默认值（注意：**空串**也会触发 defaultValue）
  · @Min/@Max      ⇒ ConstraintViolationException
  · 枚举型        ⇒ 非法值 ⇒ MethodArgumentTypeMismatchException
  · Date + @DateTimeFormat ⇒ 格式不符 ⇒ MethodArgumentTypeMismatchException
"""
import re, json
from pathlib import Path

ROOT = Path("/Users/zhangyi/kuboard/kuboard-v4-source/server/src/main/java/cn/kuboard")
OUT = Path("/Users/zhangyi/kuboard/kubuddy-service/tools/probe/golden/query_spec.json")
MAPPINGS = {"GetMapping": "GET", "PostMapping": "POST", "PutMapping": "PUT",
            "DeleteMapping": "DELETE", "PatchMapping": "PATCH"}

def ann_block(text, start):
    m = re.match(r'@(\w+)', text[start:]); name = m.group(1)
    i = start + m.end()
    while i < len(text) and text[i] in " \t\r\n": i += 1
    if i >= len(text) or text[i] != "(": return name, ""
    depth = 0; j = i
    while j < len(text):
        c = text[j]
        if c == '"':
            j += 1
            while j < len(text) and text[j] != '"': j += 2 if text[j] == '\\' else 1
        elif c == '(': depth += 1
        elif c == ')':
            depth -= 1
            if depth == 0: return name, text[i+1:j]
        j += 1
    return name, ""

def balanced(text, i):
    depth = 0; j = i
    while j < len(text):
        c = text[j]
        if c == '"':
            j += 1
            while j < len(text) and text[j] != '"': j += 2 if text[j] == '\\' else 1
        elif c == '{': depth += 1
        elif c == '}':
            depth -= 1
            if depth == 0: return text[i:j+1]
        j += 1
    return text[i:]

def path_of(args):
    if not args: return []
    m = re.search(r'(?:value|path)\s*=\s*', args)
    if m:
        k = m.end()
        while k < len(args) and args[k] in " \t\r\n": k += 1
        if k < len(args) and args[k] == "{": seg = balanced(args, k)
        elif k < len(args) and args[k] == '"':
            m2 = re.match(r'"((?:[^"\\]|\\.)*)"', args[k:]); seg = '"' + m2.group(1) + '"'
        else: return []
        return re.findall(r'"((?:[^"\\]|\\.)*)"', seg)
    ss = re.findall(r'"((?:[^"\\]|\\.)*)"', args)
    return ss[:1] if ss else []

def http_methods_of(args, default):
    m = re.search(r'method\s*=\s*', args)
    if not m: return [default]
    k = m.end()
    while k < len(args) and args[k] in " \t\r\n": k += 1
    seg = balanced(args, k) if k < len(args) and args[k] == "{" else args[k:k+40]
    out = re.findall(r'\b(GET|POST|PUT|DELETE|PATCH)\b', seg)
    return out or [default]

def join(base, p):
    full = (base.rstrip("/") + "/" + p.lstrip("/")) if p else (base or "/")
    return re.sub(r'/{2,}', '/', full) or "/"

# ---- 枚举取值表（取 enum 体里的常量名）----
ENUMS = {}
for f in ROOT.rglob("*.java"):
    t = f.read_text(encoding="utf-8", errors="replace")
    m = re.search(r'\benum\s+(\w+)[^{]*\{', t)
    if not m: continue
    depth = 0; j = m.end()-1
    while j < len(t):
        if t[j] == "{": depth += 1
        elif t[j] == "}":
            depth -= 1
            if depth == 0: break
        j += 1
    body = t[m.end():j]
    vals = re.findall(r'(?:^|\n)\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:\([^)]*\))?\s*(?:,|;|$)', body)
    vals = [v for v in vals if v not in ("public", "private", "final", "static")]
    ENUMS[m.group(1)] = vals

PARAM_RE = re.compile(
    r'@RequestParam\s*\((?P<args>[^)]*)\)\s*'
    r'(?:@Min\s*\(\s*(?P<min>-?\d+)L?\s*\)\s*)?'
    r'(?:@Max\s*\(\s*(?P<max>-?\d+)L?\s*\)\s*)?'
    r'(?:@DateTimeFormat\s*\((?P<fmt>[^)]*)\)\s*)?'
    r'(?:@NotNull\s*\)?\s*)?'
    r'(?:@NotBlank\s*\)?\s*)?'
    r'(?P<type>[\w<>.,\s\[\]]+?)\s+(?P<name>\w+)\s*(?:,|$)',
    re.S)
REQ_RE = re.compile(r'required\s*=\s*(true|false)')
DEF_RE = re.compile(r'defaultValue\s*=\s*"([^"]*)"')
VAL_RE = re.compile(r'(?:value|name)\s*=\s*"([^"]*)"')

specs = {}
for f in sorted(ROOT.rglob("*.java")):
    text = f.read_text(encoding="utf-8", errors="replace")
    cls = f.stem
    anns = []
    for m in re.finditer(r'@(GetMapping|PostMapping|PutMapping|DeleteMapping|PatchMapping|RequestMapping)\b', text):
        name, args = ann_block(text, m.start())
        after = text[m.end():m.end()+400]
        is_class = bool(re.search(r'\n\s*public\s+(?:final\s+)?(?:abstract\s+)?class\s', after))
        anns.append((name, args, is_class, m.end()))
    base = ""
    for name, args, is_class, _ in anns:
        if is_class and name == "RequestMapping":
            ps = path_of(args)
            if ps: base = ps[0]
    for mm in re.finditer(r'\n\s*public\s+(?:static\s+)?[\w<>.,\[\]\s]+?\s+(?P<mname>\w+)\s*\(', text):
        mname = mm.group("mname")
        if mname == cls: continue
        i = text.index("(", mm.end()-1)
        depth = 0; j = i
        while j < len(text):
            if text[j] == "(": depth += 1
            elif text[j] == ")":
                depth -= 1
                if depth == 0: break
            j += 1
        params_text = text[i+1:j]
        maps = [(n, a) for (n, a, isc, e) in anns if isc is False and e < mm.start() and e > mm.start()-900]
        if not maps: continue
        name, args = maps[-1]
        default = MAPPINGS.get(name)
        if default is None and not re.search(r'method\s*=', args): continue
        ps = path_of(args) or [""]
        qparams = []
        for p in PARAM_RE.finditer(params_text):
            a = p.group("args")
            rq = REQ_RE.search(a)
            required = (rq.group(1) == "true") if rq else ("defaultValue" not in a)
            dv = DEF_RE.search(a); vv = VAL_RE.search(a)
            pname = vv.group(1) if vv else p.group("name")
            jtype = " ".join(p.group("type").split())
            fmt = p.group("fmt")
            qparams.append({
                "name": pname,
                "java_type": jtype,
                "required": required,
                "default": dv.group(1) if dv else None,
                "min": int(p.group("min")) if p.group("min") else None,
                "max": int(p.group("max")) if p.group("max") else None,
                "date_format": (re.search(r'pattern\s*=\s*"([^"]*)"', fmt).group(1) if fmt and re.search(r'pattern\s*=\s*"([^"]*)"', fmt) else None),
                "enum_values": ENUMS.get(jtype.split("<")[0].strip(), []),
            })
        if not qparams: continue
        for p in ps:
            full = join(base, p)
            ms = http_methods_of(args, default) if default else http_methods_of(args, "GET")
            for mth in ms:
                specs[f"{mth} {full}"] = {"controller": cls, "method": mname, "params": qparams}

OUT.parent.mkdir(parents=True, exist_ok=True)
OUT.write_text(json.dumps(specs, ensure_ascii=False, indent=1), encoding="utf-8")
n = sum(len(v["params"]) for v in specs.values())
print("routes_with_query =", len(specs), " params =", n)
print("required =", sum(1 for v in specs.values() for p in v["params"] if p["required"]))
print("min/max =", sum(1 for v in specs.values() for p in v["params"] if p["min"] is not None or p["max"] is not None))
print("date    =", sum(1 for v in specs.values() for p in v["params"] if p["java_type"] == "Date"))
print("enum    =", sum(1 for v in specs.values() for p in v["params"] if p["enum_values"]))
import collections
print("by method:", dict(collections.Counter(k.split()[0] for k in specs)))
for k, v in specs.items():
    for p in v["params"]:
        if p["enum_values"]:
            print("ENUM sample:", k, p["name"], p["enum_values"][:6]); break
    else: continue
    break
