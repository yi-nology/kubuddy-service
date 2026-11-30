#!/usr/bin/env python3
"""生成后修补 model（把 hz/thriftgo 的产物改回与原版 Java 契约一致）。

为什么需要这一步：thrift IDL 里 Java 的 `Object` 类型只能映射成 thrift `string`，
但线上 `spec.data` 是**嵌套 JSON 对象** ⇒ 生成模型把 `Data` 定成 `string` 时，
Hertz 的 BindAndValidate 恒失败（UI「修改系统参数」全坏）。

原修复（见 docs/ISSUES.md「PUT system-config 恒 white500」）把 `Data` 改成
`json.RawMessage`（对齐 Java Object 的真实形态），并让 thrift read/write 适配；
自 hz 改用 `template=slim` 后 model **不再生成 thrift read/write**，
`json.RawMessage` 也不再需要额外适配 —— 只改字段类型与访问器即可。

⚠️ 本脚本必须在 `hz new` 之后、`gofmt` 之前执行；gen.sh 已接入。
幂等：重复执行不会二次改写。
"""
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MODEL = ROOT / "model" / "kuboard" / "model" / "kuboard.go"

# (结构体名, 字段名, 期望 Go 类型)
JSON_RAW_FIELDS = [
    ("KuboardSystemConfigSpec", "Data", "json.RawMessage"),
]


def patch_struct(text: str, struct: str, field: str, gotype: str) -> tuple[str, bool]:
    """把指定结构体的指定字段改成目标 Go 类型（保持其余 tag 不变）。"""
    m = re.search(
        r"(type %s struct \{.*?^\})" % re.escape(struct), text, re.S | re.M
    )
    if not m:
        return text, False
    block = m.group(1)
    fm = re.search(
        r"(?m)^(\s*)%s(\s+)(\S+)(\s+`[^`]*`)$" % re.escape(field), block
    )
    if not fm:
        return text, False
    if fm.group(3) == gotype:
        return text, False
    new_block = block[: fm.start()] + "".join(
        [fm.group(1), field, fm.group(2), gotype, fm.group(4)]
    ) + block[fm.end():]
    return text[: m.start()] + new_block + text[m.end():], True


def patch_getter(text: str, struct: str, field: str) -> tuple[str, bool]:
    """访问器随字段类型联动：json.RawMessage 字段的 Get 返回 string(p.Field)。"""
    pat = re.compile(
        r"(func \(p \*%s\) Get%s\(\) \(v string\) \{\n)(\s*)return p\.%s(\n\})"
        % (re.escape(struct), re.escape(field), re.escape(field))
    )
    m = pat.search(text)
    if not m:
        return text, False
    new = m.group(1) + m.group(2) + "return string(p.%s)" % field + m.group(3)
    return text[: m.start()] + new + text[m.end():], True


def ensure_json_import(text: str) -> tuple[str, bool]:
    if re.search(r'(?m)^\s*"encoding/json"$', text):
        return text, False
    m = re.search(r"(?m)^import \(\n", text)
    if not m:
        return text, False
    return text[: m.end()] + '\t"encoding/json"\n' + text[m.end():], True


def main() -> int:
    if not MODEL.exists():
        print(f"[patch_model] 找不到 {MODEL}", file=sys.stderr)
        return 1
    text = MODEL.read_text(encoding="utf-8")
    orig = text
    changed = []
    for struct, field, gotype in JSON_RAW_FIELDS:
        text, hit = patch_struct(text, struct, field, gotype)
        if hit:
            changed.append(f"{struct}.{field} -> {gotype}")
        text, hit = patch_getter(text, struct, field)
        if hit:
            changed.append(f"{struct}.Get{field}() -> string(p.{field})")
    if changed:
        text, imp = ensure_json_import(text)
        if imp:
            changed.append('+ import "encoding/json"')
    if text != orig:
        MODEL.write_text(text, encoding="utf-8")
    print("[patch_model] " + ("; ".join(changed) if changed else "无需修补"))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
