#!/usr/bin/env python3
r"""路由清单静态对账（2026-11-30 新增，变更 #16）。

为什么需要它：
  · 运行态对拍（168 路由差分 / 819 契约）比的都是**已知清单**里的路径，
    **清单外的路由永远不会被问** ⇒「原版没有、复刻自己造出来的路由」是结构性盲区
    （ISSUE-092 即是：复刻自造 GET /healthz 抢占了原版的 SPA fallback）；
  · 本探针**不跑服务、不发请求**，直接静态解析两侧的路由声明做集合差：
      Java：@RestController 类上的 @RequestMapping 前缀 + 方法上的
            @GetMapping/@PostMapping/@PutMapping/@DeleteMapping/@PatchMapping/@RequestMapping
        Go  ：router/<域>/<域>.go 的 Group 树（14 个域文件，逐个解析后合并）
              + 业务层的补充路由

解析要点（每一条都是踩过的坑）：
  · **括号/花括号/引号配平**：@GetMapping(value = {"/a"}, produces = {"x"}) 的实参里
    路径本身含 {clusterId} ⇒ 不能用 [^}]* 截（会在路径中间的 } 提前截断）。
  · **不能用固定字符窗口**关联注解与方法：注解与方法之间可能隔着 @Operation
    （含长 description）⇒ 窗口一截就把映射丢了（Helm 的 events/chart-upload 即是）。
    ⇒ 改成「按位置排序的事件流：最近的、且在上一个方法之后的映射注解」。
  · **无括号形式**：@GetMapping（ChangePlanController.listPlans）路径为空 ⇒ 取类前缀。
  · **段内多变量**：Java 的 {protocol}:{name}:{port} 是一个段里的三个变量，
    Go 的 :protocol_name_port 是一个参数 ⇒ 归一化必须**按段**做（整段 ⇒ :x）。
  · Java 未限定 method 的 @RequestMapping（SPA forward：SpaController / VueController）
    ⇒ 单列为「forward 面」，不参与路由集合差。

用法：
    python3 tools/probe/probe_route_inventory.py \
        --java-root /path/to/kuboard-v4-source/server/src/main/java/cn/kuboard \
        --go-root /path/to/kubuddy-service [--out /tmp/kb_route_inventory.json]

退出码：0 = 两侧集合一致；1 = 有差集。
"""
import argparse
import json
import os
import re
import sys

MAP_KIND_RE = re.compile(r"@(Get|Post|Put|Delete|Patch)Mapping\b|@RequestMapping\b")
# 原版只做 forward:/index.html 的控制器（不是业务路由）
SPA_FORWARD_CONTROLLERS = {"SpaController", "VueController"}
CLASS_RE = re.compile(r"\bpublic\s+(?:final\s+|abstract\s+)?class\s+(\w+)")
METHOD_RE = re.compile(r"\bpublic\s+[\w<>\[\], .?]*\s(\w+)\s*\(")


def read_balanced(text, start):
    """text[start] 必须是 '(' 或 '{' ⇒ 返回 (内部文本, 结束位置)。配平括号/花括号/引号。"""
    open_ch = text[start]
    close_ch = ")" if open_ch == "(" else "}"
    depth = 0
    i = start
    in_str = False
    while i < len(text):
        ch = text[i]
        if in_str:
            if ch == "\\":
                i += 2
                continue
            if ch == '"':
                in_str = False
        else:
            if ch == '"':
                in_str = True
            elif ch in "({":
                depth += 1
            elif ch in ")}":
                depth -= 1
                if depth == 0:
                    return text[start + 1:i], i + 1
        i += 1
    return text[start + 1:], len(text)


def extract_paths(args):
    """从注解实参里取出路径列表：支持 value = {...} / value = "x" / {...} / "x"。"""
    s = args
    m = re.search(r"\bvalue\s*=\s*", s)
    if m:
        s = s[m.end():]
    s = s.lstrip()
    if s.startswith("{"):
        inner, _ = read_balanced(s, 0)
        return re.findall(r'"([^"]*)"', inner)
    if s.startswith('"'):
        j = 1
        while j < len(s):
            if s[j] == "\\":
                j += 2
                continue
            if s[j] == '"':
                break
            j += 1
        return [s[1:j]]
    return []


def norm_seg(seg):
    if not seg:
        return seg
    if "*" in seg:
        return "*"
    if "{" in seg or "}" in seg or seg.startswith(":"):
        return ":x"
    return seg


def norm(path):
    p = path.strip()
    parts = [norm_seg(s) for s in p.split("/")]
    out = re.sub(r"/+", "/", "/".join(parts))
    if len(out) > 1 and out.endswith("/"):
        out = out[:-1]
    return out


def join(prefix, sub):
    if not sub:
        return norm(prefix)
    if not prefix:
        return norm(sub)
    if sub.startswith("/"):
        return norm(prefix + sub)
    return norm(prefix + "/" + sub)


def scan_mappings(text):
    """扫出所有映射注解：(位置, 方法, 实参文本, 是否有括号)。方法 None = 未限定（forward 面）。"""
    out = []
    for m in MAP_KIND_RE.finditer(text):
        kind = m.group(1).upper() if m.group(1) else None
        i = m.end()
        while i < len(text) and text[i].isspace():
            i += 1
        if i < len(text) and text[i] == "(":
            args, _ = read_balanced(text, i)
            out.append((m.start(), kind, args, True))
        else:
            out.append((m.start(), kind, "", False))
    return out


def parse_java_file(path):
    with open(path, encoding="utf-8", errors="replace") as fh:
        text = fh.read()
    if "@RestController" not in text and "@Controller" not in text:
        return {}, {}
    mappings = scan_mappings(text)
    classes = list(CLASS_RE.finditer(text))
    methods = list(METHOD_RE.finditer(text))

    routes = {}
    forwards = {}
    src = os.path.basename(path)
    # SPA/Vue 转发控制器：原版这些控制器只做 forward:/index.html，
    # 不是「业务路由」⇒ 归入 forward 面，不参与路由集合差。
    is_spa = bool(classes) and classes[0].group(1) in SPA_FORWARD_CONTROLLERS

    # 类级前缀：class 声明之前、且之后不再有 class 的那个 @RequestMapping
    prefixes = [""]
    if classes:
        head = text[:classes[0].start()]
        head_maps = [x for x in mappings if x[0] < classes[0].start()]
        if head_maps:
            last = head_maps[-1]
            if last[1] is None:
                ps = extract_paths(last[2])
                if ps:
                    prefixes = [norm(p) for p in ps]

    # 事件流：映射注解 + 方法签名 + 类声明 ⇒ 最近的（且在上一个方法之后的）映射注解归给该方法
    events = []
    for pos, kind, args, has_parens in mappings:
        events.append((pos, "map", kind, args, has_parens))
    for m in methods:
        events.append((m.start(), "method", m.group(1), None, None))
    if classes:
        events.append((classes[0].start(), "class", None, None, None))
    events.sort(key=lambda e: e[0])

    last_map = None
    for pos, what, a, b, c in events:
        if what == "class":
            last_map = None
            continue
        if what == "map":
            last_map = (a, b, c)
            continue
        # method
        if last_map is None:
            continue
        kind, args, has_parens = last_map
        paths = extract_paths(args)
        if not paths and (not has_parens or args.strip() == ""):
            # @GetMapping / @GetMapping() ⇒ 路径为空 ⇒ 取类前缀
            paths = [""]
        methods_here = [kind] if kind else []
        if kind is None:
            ms = re.findall(r"RequestMethod\.(\w+)", args)
            methods_here = [x.upper() for x in ms]
            if not methods_here:
                for pre in prefixes:
                    for p in paths:
                        forwards.setdefault(join(pre, p), []).append(src + ":" + a)
                last_map = None
                continue
        for pre in prefixes:
            for p in paths:
                full = join(pre, p)
                if is_spa:
                    forwards.setdefault(full, []).append(src + ":" + a)
                    continue
                for meth in methods_here:
                    routes.setdefault((meth, full), []).append(src + ":" + a)
        last_map = None
    return routes, forwards


def parse_java(root):
    routes = {}
    forwards = {}
    for dirpath, _, files in os.walk(root):
        for fn in files:
            if not fn.endswith(".java"):
                continue
            r, f = parse_java_file(os.path.join(dirpath, fn))
            for k, v in r.items():
                routes.setdefault(k, []).extend(v)
            for k, v in f.items():
                forwards.setdefault(k, []).extend(v)
    return routes, forwards


def parse_go(router_file):
    routes = {}
    if not os.path.exists(router_file):
        return routes
    with open(router_file, encoding="utf-8") as fh:
        lines = fh.readlines()
    prefixes = {}
    for line in lines:
        g = re.search(r"(\w+)\s*:?=\s*(\w+)\.Group\(\s*\"([^\"]*)\"", line)
        if g:
            var, parent, seg = g.group(1), g.group(2), g.group(3)
            base = prefixes.get(parent, "") if parent != "r" else ""
            prefixes[var] = norm(base + seg)
            continue
        c = re.search(r"(\w+)\.(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\(\s*\"([^\"]*)\"", line)
        if c:
            var, meth, seg = c.group(1), c.group(2), c.group(3)
            base = prefixes.get(var, "")
            routes.setdefault((meth, norm(base + seg)), []).append("router:" + seg)
    return routes


def parse_go_dir(router_root):
    """解析拆分后的**按域**路由文件（router/<域>/<域>.go），合并成一张表。

    ⚠️ 为什么不能只指向一个文件：IDL 按域拆分后，原来的单体
    router/kubuddy/model/kuboard.go 已经不存在了（现在是 router/<域>/<域>.go，
    14 个域各一个文件），而 register.go 只是逐域调 <域>.Register(r)。

    ⚠️ 合并而不是拼字符串：每个域文件里都有一棵**自洽**的 Group 树
    （root := r.Group("/") 起头），前缀链互不相干 ⇒ 逐文件解析再按 (method, path)
    合并，不能把 14 个文件拼成一个大文本再按行解析（那样前缀变量会互相覆盖）。

    顺带说明：域目录下的 middleware.go 里没有路由声明，register.go 里只有
    <域>.Register(r) 调用 ⇒ 一并扫进来不会产生噪声（下面仍显式跳过 register.go）。
    """
    routes = {}
    for dirpath, dirnames, files in os.walk(router_root):
        dirnames[:] = sorted(d for d in dirnames if not d.startswith("."))
        for fn in sorted(files):
            if not fn.endswith(".go") or fn.endswith("_test.go"):
                continue
            if fn == "register.go":
                continue
            for k, v in parse_go(os.path.join(dirpath, fn)).items():
                routes.setdefault(k, []).extend(v)
    return routes


def parse_go_extra(root):
    routes = {}
    for dirpath, _, files in os.walk(root):
        for fn in files:
            if not fn.endswith(".go") or fn.endswith("_test.go"):
                continue
            path = os.path.join(dirpath, fn)
            # 路由目录下的文件由 parse_go_dir 负责 ⇒ 这里跳过，避免重复计入
            if "router" in path.split(os.sep):
                continue
            with open(path, encoding="utf-8", errors="replace") as fh:
                text = fh.read()
            for m in re.finditer(r"h\.(GET|POST|PUT|DELETE|PATCH|HEAD)\(\s*\"([^\"]*)\"", text):
                routes.setdefault((m.group(1), norm(m.group(2))), []).append(
                    os.path.basename(path))
    return routes


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--java-root", required=True)
    ap.add_argument("--go-root", required=True)
    ap.add_argument("--out", default="")
    args = ap.parse_args()

    java, java_forwards = parse_java(args.java_root)
    go = parse_go_dir(os.path.join(args.go_root, "router"))
    go_extra = parse_go_extra(os.path.join(args.go_root, "biz"))

    jk = set(java.keys())
    gk = set(go.keys())
    # Go 的 SPA 兜底（GET /*）覆盖一切未匹配路径 ⇒ 不参与集合差
    jk.discard(("GET", "/*path"))
    gk.discard(("GET", "/*"))
    gk.discard(("GET", "/*path"))
    extra_keys = set(go_extra.keys())
    # Java forward 面在 Go 侧是「路由」表示（/audit/event、/helm/*）⇒ 视为已覆盖
    fwd_paths = set(java_forwards.keys())
    go_only = sorted(k for k in (gk | extra_keys) - jk
                     if k[0] != "HEAD" and k[1] not in fwd_paths)
    java_only = sorted(k for k in jk - gk if k[1] not in fwd_paths)

    print("路由清单静态对账")
    print("Java 声明路由 %d 条 ／ Go 生成路由 %d 条 ／ Go 业务层补充 %d 条 ／ Java forward 面 %d 条"
          % (len(java), len(go), len(go_extra), len(java_forwards)))
    print("Java 有 Go 无：%d 条" % len(java_only))
    for k in java_only[:40]:
        print("   - %s %s   （%s）" % (k[0], k[1], ",".join(java[k][:1])))
    print("Go 有 Java 无：%d 条" % len(go_only))
    for k in go_only[:40]:
        src = go.get(k) or go_extra.get(k) or []
        print("   - %s %s   （%s）" % (k[0], k[1], ",".join(src[:1])))
    if java_forwards:
        print("Java forward 面（forward:/index.html，不参与路由差）：%s"
              % ", ".join(sorted(java_forwards)[:12]))

    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump({
                "java_count": len(java), "go_count": len(go),
                "go_extra_count": len(go_extra),
                "java_forward": sorted(java_forwards),
                "java_only": [{"method": k[0], "path": k[1], "src": java[k][:1]} for k in java_only],
                "go_only": [{"method": k[0], "path": k[1],
                             "src": (go.get(k) or go_extra.get(k) or [])[:1]} for k in go_only],
            }, fh, ensure_ascii=False, indent=1)
        print("证据：%s" % args.out)
    return 1 if (java_only or go_only) else 0


if __name__ == "__main__":
    sys.exit(main())
