#!/usr/bin/env python3
"""把已生成胶水层里的「body 绑定失败 ⇒ 400 KuboardResponse」改写成原版的
「body 绑定失败 ⇒ **400 ProblemDetail**」。

对应 tools/patch_handlers.py 生成的同一段代码 —— 两处必须保持一致，
否则下次 `./tools/gen.sh` 重跑会把本脚本的改动冲掉。

⚠️ 本脚本的前提在 2026-11-23 被实测推翻（docs/ISSUES.md ISSUE-053）：
旧版注释写「原版是 500 白标（Spring 默认错误页）」——那是按反编译源码的
推断；**真原版容器实测**对 `{"metadata":"x"}`、数组体 `[]`、标量体 `"abc"`
一律返回 **400 + application/problem+json**：

    {"type":"about:blank","title":"Bad Request","status":400,
     "detail":"Failed to read request","instance":"/api/..."}

原版语义（Spring，已实测校准）：
  · body 不是合法 JSON / 字段类型不符 ⇒ HttpMessageNotReadableException
    ⇒ **400 ProblemDetail** detail="Failed to read request"
  · 必填 query 参数缺失 ⇒ MissingServletRequestParameterException
    ⇒ **400 ProblemDetail**（{"detail":"Required parameter 'x' is not present."}）
"""
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HANDLER_DIR = ROOT / "biz" / "handler"

OLD = '\t\tresponse.Fail(c, consts.StatusBadRequest, err.Error())\n'
NEW = (
    "\t\t// query 参数类型转换失败 ⇒ 原版 MethodArgumentTypeMismatchException\n"
    "\t\t// ⇒ 400 ProblemDetail detail=\"Failed to convert 'x' with value: 'y'\"\n"
    "\t\t//（ISSUE-082 实测）\n"
    "\t\tif qe, ok := err.(*problem.QueryConvertError); ok {\n"
    "\t\t\tproblem.BadRequest(c, qe.Detail)\n"
    "\t\t\treturn\n"
    "\t\t}\n"
    "\t\t// body 形态/类型不可绑定 ⇒ 原版 HttpMessageNotReadableException ⇒\n"
    "\t\t// 400 ProblemDetail detail=\"Failed to read request\"（ISSUE-053 实测）\n"
    "\t\tproblem.BadRequest(c, \"Failed to read request\")\n"
)

changed_files = 0
changed_spots = 0
# 上一版（ISSUE-051 前提）已经把 OLD 改写成过 500 白标 —— 现存树里就是这个形态；
# 只认 OLD 的话重跑会 0 命中，改不动存量产物。两种来源都收敛到同一目标。
LEGACY = (
    "\t\t// body 解析失败 ⇒ 原版白标 500\n"
    "\t\tresponse.WhiteLabel(c, 500, \"Internal Server Error\", "
    "string(c.Request.URI().Path()), false, false, response.ModeChunked)\n"
)

for f in sorted(HANDLER_DIR.rglob("*.go")):
    text = f.read_text(encoding="utf-8")
    new_text = text
    if OLD in new_text:
        new_text = new_text.replace(OLD, NEW)
        changed_spots += text.count(OLD)
    if LEGACY in new_text:
        new_text = new_text.replace(LEGACY, NEW)
        changed_spots += text.count(LEGACY)
    # consts 若不再被引用则移除 import（绑定期改用 problem.BadRequest 后不用 consts）
    if "consts." not in new_text:
        new_text = new_text.replace(
            '\t"github.com/cloudwego/hertz/pkg/protocol/consts"\n', "", 1
        )
    # 绑定失败改写成 problem.BadRequest ⇒ 补 pkg/problem 导入（ISSUE-053）
    if "problem." in new_text and '"github.com/kuboard/kubuddy/pkg/problem"' not in new_text:
        new_text = new_text.replace(
            '\t"github.com/cloudwego/hertz/pkg/app"',
            '\t"github.com/cloudwego/hertz/pkg/app"\n'
            '\t"github.com/kuboard/kubuddy/pkg/problem"',
            1,
        )
    # 确保 response 已 import（仅当本文件用到 response. 时）
    if "response." in new_text and '"github.com/kuboard/kubuddy/pkg/response"' not in new_text:
        new_text = new_text.replace(
            '\t"github.com/cloudwego/hertz/pkg/app"',
            '\t"github.com/cloudwego/hertz/pkg/app"\n'
            '\t"github.com/kuboard/kubuddy/pkg/response"',
            1,
        )
    # 反之：本文件不用 response 却 import 了 ⇒ 移除
    if "response." not in new_text:
        new_text = new_text.replace(
            '\t"github.com/kuboard/kubuddy/pkg/response"\n', "", 1
        )
    if new_text != text:
        f.write_text(new_text, encoding="utf-8")
        changed_files += 1

print(f"改写 {changed_spots} 处，覆盖 {changed_files} 个文件")
