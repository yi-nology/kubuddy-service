#!/usr/bin/env bash
# scripts/check-dep-latest.sh —— 报「本仓 oekit 依赖落后站点 latest 几拍」（**不判红**）
#
# 为什么单独一个不判红的脚本：站点 latest 是上游最新，本仓采纳哪一版是**人工决策**
#   ——跨 BREAKING 版本要过对拍回归，不能自动升。落后是**信息**，不是违规。
#   门禁红线在 scripts/check-dep-versions.sh（go.mod ⇄ 本仓采用组合必须一致）。
#
# 用法：./scripts/check-dep-latest.sh
#   无网络时静默跳过（退出 0），不把「拉不到」写成「不落后」。

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LOCK="$ROOT/tools/oekit-versions.lock"
URL="$(printenv OEKIT_VERSIONS_URL 2>/dev/null || true)"
[ -n "$URL" ] || URL="https://oekit.github.io/versions.json"

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
if ! curl -fsS --max-time 20 "$URL" -o "$tmp" 2>/dev/null; then
  echo "⚠ 拉不到版本表（${URL}）⇒ 跳过本次落后检查（不判红，也不当作已对齐）"
  exit 0
fi

python3 - "$tmp" "$LOCK" <<'PY'
import json, sys
versions_path, lock_path = sys.argv[1], sys.argv[2]
try:
    data = json.load(open(versions_path, encoding="utf-8"))
except Exception as exc:
    print("⚠ 版本表解析失败（%s）⇒ 跳过本次落后检查" % exc)
    raise SystemExit(0)

latest = {}
for m in data.get("modules", []):
    name = m.get("module")
    ver = m.get("latest")
    if name and ver:
        latest["github.com/oekit/" + name] = ver

rows = []
missing = []
for line in open(lock_path, encoding="utf-8"):
    line = line.strip()
    if not line or line.startswith("#"):
        continue
    parts = line.split()
    mod, ver = parts[0], parts[1]
    up = latest.get(mod)
    if up is None:
        missing.append(mod)
        continue
    rows.append((mod, ver, up, ver == up))

lag = [r for r in rows if not r[3]]
print("版本表 generatedAt=%s  模块数=%d" % (data.get("generatedAt"), len(latest)))
for mod, ver, up, same in sorted(rows):
    mark = "✓" if same else "↓"
    extra = "" if same else "  (落后：站点 %s)" % up
    print("  %s %s  本仓 %s%s" % (mark, mod, ver, extra))
if missing:
    print("  ? 站点版本表里没有的模块：" + ", ".join(sorted(missing)))
print("结论：%d/%d 与站点 latest 一致，落后 %d 个" % (len(rows) - len(lag), len(rows), len(lag)))
raise SystemExit(0)
PY
