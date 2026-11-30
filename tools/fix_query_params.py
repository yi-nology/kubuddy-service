#!/usr/bin/env python3
"""把生成胶水层里的 **query 参数绑定语义** 改写成原版 Spring 的形态。

对应 2026-11-29 第十一轮盘点的三个缺陷：

  ISSUE-081  List 型 query 参数的空串语义
             原版：?uid= ⇒ 绑成**空列表**（不是 [""]）⇒ 删 0 行、200
             复刻：?uid= ⇒ 绑成 [""] ⇒ selectById("") ⇒ 500 NPE
             （另：单值按逗号切分、多值不切分）

  ISSUE-082  query 参数**类型转换失败**的 400 形态不对
             原版：MethodArgumentTypeMismatchException
                   ⇒ 400 ProblemDetail detail="Failed to convert 'x' with value: 'y'"
             复刻：hz 的 query 绑定失败 ⇒ 一律 detail="Failed to read request"
                   （那是 **body** 读不出来的形态）

  ISSUE-083  必填 query 参数**给空串**时，原版判 missing、复刻放行
             原版：?type=（枚举/日期目标）⇒ "Required parameter 'type' is not present."
             原版：?apiGroup=（String 目标）⇒ 200（空串被接受）
             原版：?uid=（List 目标）⇒ 空列表（不判 missing）

本脚本做两件事（幂等）：

  ① 必填 query 的判定改成 service.QueryParamMissing(c, "<路由键>", name)
     —— 路由键按**函数**取（同一文件里常有多个 handler，文件级会串键）
  ② 绑定失败的整个错误块改写成**唯一形态**：
     query 类型转换失败走自己的 detail，其余走 "Failed to read request"

⚠️ 为什么②按「整块」改写而不是按行替换：目标形态里**包含**旧的
  "Failed to read request" 片段 ⇒ 行级替换会自我增殖（实测一次跑出
  1476 处重复块，把生成物写坏）。整块替换天然幂等。

⚠️ 与 tools/fix_bind_error.py 的关系：那个脚本负责把「body 绑定失败 ⇒ 500」
  改写成「⇒ 400 ProblemDetail"Failed to read request"」；本脚本负责在**其上**
  再分出 query 类型转换失败这一支。两处必须保持一致，否则下次 ./tools/gen.sh
  重跑会把本脚本的改动冲掉 —— tools/patch_handlers.py 已同步更新。
"""
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HANDLER_DIR = ROOT / "biz" / "handler"

NL = chr(10)
TAB = chr(9)
Q = chr(34)

# 绑定失败时新增的这一支：query 参数类型转换失败走自己的 detail。
QUERY_BRANCH = (
    TAB + TAB + "// query 参数类型转换失败 ⇒ 原版 MethodArgumentTypeMismatchException" + NL +
    TAB + TAB + "// ⇒ 400 ProblemDetail detail=" + Q + "Failed to convert 'x' with value: 'y'" + Q + NL +
    TAB + TAB + "//（ISSUE-082 实测）" + NL +
    TAB + TAB + "if qe, ok := problem.AsQueryConvertError(err); ok {" + NL +
    TAB + TAB + TAB + "problem.BadRequest(c, qe.Detail)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL
)

CANON_ERR_BLOCK = (
    TAB + "if err != nil {" + NL +
    TAB + TAB + "// query 参数类型转换失败 ⇒ 原版 MethodArgumentTypeMismatchException" + NL +
    TAB + TAB + "// ⇒ 400 ProblemDetail detail=" + Q + "Failed to convert 'x' with value: 'y'" + Q + NL +
    TAB + TAB + "//（ISSUE-082 实测）" + NL +
    TAB + TAB + "if qe, ok := problem.AsQueryConvertError(err); ok {" + NL +
    TAB + TAB + TAB + "problem.BadRequest(c, qe.Detail)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL +
    TAB + TAB + "// body 形态/类型不可绑定 ⇒ 原版 HttpMessageNotReadableException ⇒" + NL +
    TAB + TAB + "// 400 ProblemDetail detail=" + Q + "Failed to read request" + Q + "（ISSUE-053 实测）" + NL +
    TAB + TAB + "problem.BadRequest(c, " + Q + "Failed to read request" + Q + ")" + NL +
    TAB + "return" + NL +
    TAB + "}" + NL
)

OLD_MISSING = (
    TAB + TAB + "if !c.Request.URI().QueryArgs().Has(name) {" + NL +
    TAB + TAB + TAB + "problem.MissingParameter(c, name)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL
)
OLD_MISSING_V2 = (
    TAB + TAB + "if service.QueryParamMissing(c, &req, name) {" + NL +
    TAB + TAB + TAB + "problem.MissingParameter(c, name)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL
)
NEW_MISSING = (
    TAB + TAB + "// ISSUE-083：原版把「必填参数给空串」也判成 missing" + NL +
    TAB + TAB + "//（?type= ⇒ " + Q + "Required parameter 'type' is not present." + Q + "），" + NL +
    TAB + TAB + "// 但 List<String> 参数的空串 ⇒ 空列表（不是 missing）。" + NL +
    TAB + TAB + "if service.QueryParamMissing(c, ROUTE_KEY, name) {" + NL +
    TAB + TAB + TAB + "problem.MissingParameter(c, name)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL
)

# 按函数切块：同一文件里常有多个 handler，路由键必须按函数取。
FUNC_SPLIT = re.compile(r'(?m)^func ')


def find_route_key(block):
    marker = 'service.Invoke(ctx, c, "'
    i = block.find(marker)
    if i < 0:
        return ""
    j = block.find('"', i + len(marker))
    if j < 0:
        return ""
    return block[i + len(marker):j]


def replace_err_block(block):
    """在绑定失败的处理块里插入「query 类型转换失败」这一支。

    ⚠️ 只做**插入**，不做整块替换：目标形态里包含旧的
    "Failed to read request" 片段 ⇒ 整块/行级替换会自我增殖
    （实测一次跑出 1476 处重复块，把生成物写坏）。
    插入前先看这一支是否已在 ⇒ 天然幂等。
    """
    marker = "problem.AsQueryConvertError(err)"
    if marker in block:
        return block, 0
    anchor = (
        TAB + TAB + "// body 形态/类型不可绑定 ⇒ 原版 HttpMessageNotReadableException ⇒" + NL
    )
    i = block.find(anchor)
    if i < 0:
        return block, 0
    return block[:i] + QUERY_BRANCH + block[i:], 1


def fix_func(block):
    route_key = find_route_key(block)
    if not route_key:
        return block, 0
    new_missing = NEW_MISSING.replace("ROUTE_KEY", Q + route_key + Q)
    spots = 0
    for old in (OLD_MISSING, OLD_MISSING_V2):
        n = block.count(old)
        if n:
            block = block.replace(old, new_missing)
            spots += n
    # 修正已写进去的路由键（上一轮可能是文件级 ⇒ 会串键）
    kmk = 'service.QueryParamMissing(c, "'
    hits = []
    pos = 0
    while True:
        k = block.find(kmk, pos)
        if k < 0:
            break
        e = block.find('"', k + len(kmk))
        if e < 0:
            break
        hits.append((k, e))
        pos = e + 1
    for k, e in reversed(hits):
        if block[k + len(kmk):e] != route_key:
            block = block[:k] + kmk + route_key + '"' + block[e + 1:]
            spots += 1
    block, n = replace_err_block(block)
    spots += n
    return block, spots


changed_files = 0
changed_spots = 0
for f in sorted(HANDLER_DIR.rglob("*.go")):
    text = f.read_text(encoding="utf-8")
    parts = FUNC_SPLIT.split(text)
    if len(parts) < 2:
        continue
    out = [parts[0]]
    for part in parts[1:]:
        fixed, n = fix_func(part)
        changed_spots += n
        out.append(fixed)
    new_text = "func ".join(out)
    # errors 不再需要（收编进 problem.AsQueryConvertError）
    if "errors.As(" not in new_text:
        new_text = new_text.replace(TAB + Q + "errors" + Q + NL, "")
    if new_text == text:
        continue
    f.write_text(new_text, encoding="utf-8")
    changed_files += 1

print("query 参数语义改写 %d 处，覆盖 %d 个文件" % (changed_spots, changed_files))
