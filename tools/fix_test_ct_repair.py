#!/usr/bin/env python3
"""修 tools/fix_test_ct.py 误留的右括号（fixJSONBody(c, X) 多了一个 ')'）。"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1] / "biz" / "service"
MARK = "fixJSONBody(c, "


def scan_close(text: str, start: int) -> int:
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


total = 0
for f in sorted(ROOT.glob("*_test.go")):
    text = f.read_text(encoding="utf-8")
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
        end = scan_close(text, arg_start)
        out.append(text[j:end + 1])
        i = end + 1
        if i < len(text) and text[i] == ")":
            i += 1
            n += 1
    if n:
        f.write_text("".join(out), encoding="utf-8")
        total += n
print("修回多余右括号 %d 处" % total)
