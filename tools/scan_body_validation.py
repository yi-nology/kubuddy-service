#!/usr/bin/env python3
"""扫描原版 Java 源码里 @Valid 请求体的 @NotBlank/@NotNull 字段，
输出「路由 → 必填 body 字段」清单。

这些字段在 Spring 里是 **参数绑定阶段** 的校验（@Valid @RequestBody），
失败时返回 400 ProblemDetail {"detail":"Invalid request content."}，
**不会进 Controller** —— 与业务层校验是两回事。
"""
import json
import re
from pathlib import Path

SRC = Path("/Users/zhangyi/kuboard/kuboard-v4-source/server/src/main/java")
META = Path("/Users/zhangyi/kuboard/kubuddy-service/idl/routes.meta.json")

# 控制器文件 → 路由 spring_path
meta = json.loads(META.read_text(encoding="utf-8"))
by_file = {}
for r in meta["routes"]:
    f = r.get("file", "")
    by_file.setdefault(f, []).append(r)

out = []
for f, routes in sorted(by_file.items()):
    p = SRC / f
    if not p.exists():
        continue
    src = p.read_text(encoding="utf-8", errors="replace")
    # 找每个方法的 @Valid @RequestBody XxxRequest 参数 + 该内部类里的 @NotBlank 字段
    for m in re.finditer(
        r"public\s+[^\n]*?\s(\w+)\s*\([^)]*@Valid\s+@RequestBody\s+([\w.]+)\s+body[^)]*\)",
        src,
    ):
        method, cls = m.group(1), m.group(2)
        cls = cls.split(".")[-1]
        # 取内部类定义（到下一个 "public static class" 或文件尾）
        cm = re.search(
            r"(?:public\s+)?static\s+class\s+" + cls + r"\s*\{(.*?)\n   \}", src, re.S
        )
        if not cm:
            continue
        body = cm.group(1)
        required = []
        # @NotBlank / @NotNull / @NotEmpty 之后的字段声明
        for bm in re.finditer(
            r"@(NotBlank|NotNull|NotEmpty)\s+(?:@[\w.]+\s+)*private\s+([\w<>,\s\[\]]+?)\s+(\w+)\s*;",
            body,
        ):
            required.append((bm.group(1), bm.group(3)))
        if required:
            out.append(
                {
                    "file": f,
                    "method": method,
                    "class": cls,
                    "required": [r[1] for r in required],
                    "routes": [
                        {"key": r["controller"] + "." + r["java_method"],
                         "method": r["http_method"], "path": r["spring_path"]}
                        for r in routes
                    ],
                }
            )

print(json.dumps(out, ensure_ascii=False, indent=1))
print(f"\n# 带 @Valid 必填 body 字段的方法数: {len(out)}", file=__import__("sys").stderr)
