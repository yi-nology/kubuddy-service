#!/usr/bin/env python3
"""给单测夹具补 Content-Type（auth/login 域写端点带 415 门）。

背景（2026-11-29）：上一轮给 auth 域 12 个写端点 + login 补了 **Content-Type 门**
（原版实测：无 CT + 有体 ⇒ 415 'application/octet-stream'），而这些夹具原先只
SetBody 不设 CT ⇒ 请求被 415 门拦下 ⇒ 测不到本该测的校验分支。

⇒ 判据侧（夹具）补 CT，**不是**把 415 门改回去（实现已对原版实测过）。
"""
import sys
from pathlib import Path

MARK = "c.Request.SetBody([]byte("
HELPER = """package service

import "github.com/cloudwego/hertz/pkg/app"

// fixJSONBody 设置 JSON 请求体并**补上 Content-Type: application/json**。
//
// ⚠️ 为什么必须补 CT（2026-11-29 记档）：auth / login 域的写端点带
// **Content-Type 门**（原版实测：无 CT + 有体 ⇒ 415
// "Content-Type 'application/octet-stream' is not supported."），
// 而这些夹具原先只 SetBody 不设 CT ⇒ 请求被 415 门拦下 ⇒ 测不到校验分支。
// ⇒ 这是**夹具过期**（判据侧），不是实现错：门的行为已对原版实测钉死。
func fixJSONBody(c *app.RequestContext, body string) {
	c.Request.SetBody([]byte(body))
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
}
"""

HELPER_PATH = Path(__file__).resolve().parents[1] / "biz" / "service" / "fix_json_body_test.go"


def scan_args(text: str, start: int) -> int:
    """返回 marker 之后的 ')' 位置（跳过字符串字面量里的括号）。"""
    i = start
    depth = 1
    while i < len(text):
        ch = text[i]
        if ch in '"\u0060':
            quote = ch
            i += 1
            while i < len(text):
                if text[i] == "\\" and quote == '"':
                    i += 2
                    continue
                if text[i] == quote:
                    break
                i += 1
        elif ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return i
        i += 1
    raise SystemExit("unbalanced")


def patch(path: Path) -> int:
    text = path.read_text(encoding="utf-8")
    out = []
    i = 0
    n = 0
    while True:
        j = text.find(MARK, i)
        if j < 0:
            out.append(text[i:])
            break
        out.append(text[i:j])
        arg_start = j + len(MARK)
        end = scan_args(text, arg_start)
        inner = text[arg_start:end]
        out.append("fixJSONBody(c, " + inner + ")")
        i = end + 1
        # SetBody 的闭括号也要吃掉（[]byte(...) 之后还有一个 ')'）
        if i < len(text) and text[i] == ")":
            i += 1
        n += 1
    if n:
        path.write_text("".join(out), encoding="utf-8")
    return n


def main() -> int:
    root = Path(__file__).resolve().parents[1] / "biz" / "service"
    total = 0
    for f in sorted(root.glob("*_test.go")):
        total += patch(f)
    if not HELPER_PATH.exists():
        HELPER_PATH.write_text(HELPER, encoding="utf-8")
    print("夹具补 CT %d 处" % total)
    return 0


if __name__ == "__main__":
    sys.exit(main())
