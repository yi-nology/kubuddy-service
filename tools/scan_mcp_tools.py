#!/usr/bin/env python3
"""扫描原版 MCP 工具的 @KuboardToolMeta 注解，产出工具实现清单。

每个工具的元数据：
  scopeType / apiGroup / resource / verb   —— RBAC 判定用
  dangerLevel                              —— LOW / MEDIUM / HIGH
  dryRunSupported                          —— 是否支持 dryRun
  capability                               —— K8s 能力门（capability gate）

用法：python3 tools/scan_mcp_tools.py
"""
import json
import re
from pathlib import Path

SRC = Path("/Users/zhangyi/kuboard/kuboard-v4-source/server/src/main/java/cn/kuboard/mcp/tool")

# 工具名 ← Spring AI 的 @Tool(name=...) 注解
TOOL_NAME = re.compile(r'@Tool\s*\(\s*(?:name\s*=\s*)?"([^"]+)"', re.S)
META = re.compile(r"@KuboardToolMeta\s*\((.*?)\)\s*\n", re.S)


def attr(block, key, default=None):
    m = re.search(key + r'\s*=\s*([^,)\n]+)', block)
    if not m:
        return default
    v = m.group(1).strip()
    if v.startswith('"') and v.endswith('"'):
        return v[1:-1]
    return v


def enum_tail(v):
    """KuboardAuthScopeTypeEnum.kuboard ⇒ kuboard"""
    if v is None:
        return None
    if "." in v:
        v = v.rsplit(".", 1)[-1]
    return v


out = []
for f in sorted(SRC.glob("*.java")):
    src = f.read_text(encoding="utf-8", errors="replace")
    # 逐个方法块：@Tool ... @KuboardToolMeta ... public ...
    for m in re.finditer(
        r'((?:[ \t]*@Tool\s*\((?:[^()]|\([^()]*\))*\)\s*\n)?)'      # @Tool(...)
        r'((?:[ \t]*@KuboardToolMeta\s*\((?:[^()]|\([^()]*\))*\)\s*\n)?)'  # @KuboardToolMeta(...)
        r'(?:[ \t]*@\w+(?:\([^()]*(?:\([^()]*\)[^()]*)*\))?\s*\n)*'       # 其它注解
        r'[ \t]*(public\s+[^\n{]+)',                                # 方法签名（吃掉缩进）
        src,
    ):
        tool_block, meta_block, sig = m.group(1), m.group(2), m.group(3)
        if not tool_block:
            continue
        tn = TOOL_NAME.search(tool_block)
        if tn:
            name = tn.group(1)
        else:
            # @Tool 未写 name ⇒ Spring AI 用**方法名**作工具名（原版所有工具都是这种形态）
            mm = re.search(r"([A-Za-z_]\w*)\s*\(", sig)
            if not mm:
                continue
            name = mm.group(1)
        mb = meta_block or ""
        body = META.search(mb)
        blk = body.group(1) if body else ""
        out.append({
            "name": name,
            "file": f.name,
            "sig": " ".join(sig.split()),
            "scopeType": enum_tail(attr(blk, "scopeType", "KuboardAuthScopeTypeEnum.kuboard")),
            "apiGroup": attr(blk, "apiGroup", ""),
            "resource": attr(blk, "resource", ""),
            "verb": enum_tail(attr(blk, "verb", "KuboardRoleSpecRuleVerbEnum.list")),
            "dangerLevel": enum_tail(attr(blk, "dangerLevel", "KuboardDangerLevel.LOW")),
            "dryRunSupported": attr(blk, "dryRunSupported", "false") == "true",
            "capability": attr(blk, "capability", ""),
            "kuboardSkipRbac": attr(blk, "kuboardSkipRbac", "false") == "true",
        })

out.sort(key=lambda x: x["name"])
print(json.dumps(out, ensure_ascii=False, indent=1))

# 汇总
from collections import Counter
print("\n# 汇总", file=__import__("sys").stderr)
print(f"# 工具总数: {len(out)}", file=__import__("sys").stderr)
for k, v in Counter(x["dangerLevel"] for x in out).most_common():
    print(f"#   dangerLevel={k}: {v}", file=__import__("sys").stderr)
for k, v in Counter(x["dryRunSupported"] for x in out).most_common():
    print(f"#   dryRunSupported={k}: {v}", file=__import__("sys").stderr)
