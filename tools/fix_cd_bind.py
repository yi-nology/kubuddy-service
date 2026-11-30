#!/usr/bin/env python3
"""把 CD 域两个 handler 改成不绑结构体（原版语义由 AuditFilter + 消息转换器决定）。

背景（2026-11-29 实测，ISSUE-075）：

  原版的请求处理顺序是

    ① AuditFilter（Servlet 过滤器，**先于** DispatcherServlet）：
       只在「Content-Type 缺席 或 含 text/json」时读体；读体失败或
       cluster/namespace/kind/name 缺失 ⇒ NPE ⇒ 500 白标；
    ② 消息转换器：Content-Type 不是 application/json / *+json ⇒ 415；
       CT 缺席或空 ⇒ 415 'application/octet-stream'；
    ③ Jackson 解析：body 不是合法 JSON ⇒ 400 "Failed to read request"。

  hz 的胶水层在 handler 里先 c.BindAndValidate(&req)：只在 application/json
  时解析，失败就直接 400 ⇒ **抢在 ① 之前** ⇒ 与原版顺序不符
  （实测：CT=application/json + 非 JSON 体 ⇒ 原版 500，复刻 400）。

  ⇒ 这里改成「不绑结构体」：三段的先后全部交给 service 层
  （biz/service/cd.go 已按原版顺序实现：审计门 → CT 门 → 读体/字段提取）。

幂等：重跑结果一致（已是目标形态则不改）。
"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HANDLER_DIR = ROOT / "biz" / "handler"

# Go 函数名 → (req 结构体, 派发 key)
TARGETS = {
    "CdControllerUpdateImageTag": (
        "model.CdControllerUpdateImageTagReq",
        "CdController.updateImageTag"),
    "CdControllerRestartWorkload": (
        "model.CdControllerRestartWorkloadReq",
        "CdController.restartWorkload"),
}

BODY_TMPL = """\t// 原版顺序：AuditFilter（先读体，读体失败/缺字段 ⇒ 500 白标）
\t// → 消息转换器 CT 门（415）→ Jackson 解析（400 "Failed to read request"）。
\t// hz 的结构体绑定只认 application/json，且会抢在审计之前报错
\t// ⇒ 这里不绑结构体；三段顺序由 service 层（biz/service/cd.go）按原版实现。
\tservice.Invoke(ctx, c, "{key}", &{req}{{}})
"""


def func_end(text: str, start: int) -> int:
    """返回函数体闭合大括号之后的下标（按大括号配平，不靠固定缩进）。"""
    depth = 0
    i = start
    while i < len(text):
        ch = text[i]
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
            if depth == 0:
                return i + 1
        i += 1
    raise SystemExit("function end not found")


def patch(path: Path) -> int:
    original = path.read_text(encoding="utf-8")
    text = original
    changed = 0
    for func, (req, key) in TARGETS.items():
        marker = "func %s(ctx context.Context, c *app.RequestContext) {" % func
        if marker not in text:
            continue
        start = text.index(marker)
        end = func_end(text, start)
        body = BODY_TMPL.format(req=req, key=key)
        new_text = text[:start] + marker + "\n" + body + "}" + text[end:]
        if new_text != text:
            text = new_text
            changed += 1
    # import 收拾：problem 不再被引用 ⇒ 移除；service 必须存在
    if "problem." not in text and '"github.com/kuboard/kubuddy/pkg/problem"' in text:
        text = text.replace('\t"github.com/kuboard/kubuddy/pkg/problem"\n', "", 1)
    if "service." in text and '"github.com/kuboard/kubuddy/biz/service"' not in text:
        text = text.replace('\t"github.com/cloudwego/hertz/pkg/app"',
                            '\t"github.com/cloudwego/hertz/pkg/app"\n'
                            '\t"github.com/kuboard/kubuddy/biz/service"', 1)
    if text != original:
        path.write_text(text, encoding="utf-8")
    return changed


def main() -> int:
    total = 0
    for f in sorted(HANDLER_DIR.rglob("*.go")):
        total += patch(f)
    print("CD handler 改写 %d 处" % total)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
