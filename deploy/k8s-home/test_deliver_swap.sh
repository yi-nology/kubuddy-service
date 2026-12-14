#!/usr/bin/env bash
# deliver_vben.sh 换装逻辑的行为测试 —— 测的是**真逻辑**（swap-lib.sh 的 kb_swap_dirs）。
#
# 背景：2026-12-12 实测事故 —— 旧判据「目录存在就换」在 SKIP_BACKEND=1（包里 bin/ 是
# **空目录**）时把现网后端二进制覆盖删除 ⇒ `/app/bin/kubuddy-service: not found` ⇒ 现网下线。
# 本测试用**哨兵文件**断言：空 bin/ 场景下现网后端必须存活；含后端场景下后端必须被换掉。
set -uo pipefail

SELF_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$SELF_DIR/swap-lib.sh"

ROOT=$(mktemp -d /tmp/kb_swap_test.XXXXXX)
fail=0

check() {
  if [ "$2" = 'yes' ]; then echo "PASS $1"; else echo "FAIL $1"; fail=1; fi
}

# ---------- 场景 A：包里 bin/ 是空目录（SKIP_BACKEND=1）----------
APP="$ROOT/a-app"; STAGE="$ROOT/a-stage"
mkdir -p "$APP"/{bin,conf,public} "$STAGE"/{bin,conf,public}
printf 'SENTINEL-BACKEND' > "$APP/bin/kubuddy-service"
printf 'old-conf' > "$APP/conf/config.yaml"
printf 'old-html' > "$APP/public/index.html"
printf 'new-html' > "$STAGE/public/index.html"
printf 'new-conf' > "$STAGE/conf/config.yaml"
# 关键：$STAGE/bin **存在但是空的**
kb_swap_dirs "$APP" "$STAGE" stampA > "$ROOT/a.log" 2>&1
cat "$ROOT/a.log"
[ -f "$APP/bin/kubuddy-service" ] && check 'A: 哨兵后端文件存活' yes || check 'A: 哨兵后端文件存活' no
grep -q 'SENTINEL-BACKEND' "$APP/bin/kubuddy-service" 2>/dev/null && check 'A: 哨兵内容未变' yes || check 'A: 哨兵内容未变' no
[ ! -d "$APP/bin.legacy.bak-stampA" ] && check 'A: 未产生空 bin 的 legacy 备份' yes || check 'A: 未产生空 bin 的 legacy 备份' no
[ "$(cat "$APP/public/index.html")" = 'new-html' ] && check 'A: 前端已更新' yes || check 'A: 前端已更新' no
[ "$(cat "$APP/conf/config.yaml")" = 'new-conf' ] && check 'A: 配置已更新' yes || check 'A: 配置已更新' no

# ---------- 场景 B：包里带后端二进制（完整包）----------
APP="$ROOT/b-app"; STAGE="$ROOT/b-stage"
mkdir -p "$APP"/{bin,conf,public} "$STAGE"/{bin,conf,public}
printf 'OLD-BACKEND' > "$APP/bin/kubuddy-service"
printf 'new-html' > "$STAGE/public/index.html"
printf 'NEW-BACKEND' > "$STAGE/bin/kubuddy-service"
kb_swap_dirs "$APP" "$STAGE" stampB > "$ROOT/b.log" 2>&1
grep -q 'NEW-BACKEND' "$APP/bin/kubuddy-service" 2>/dev/null && check 'B: 后端被换成包内版本' yes || check 'B: 后端被换成包内版本' no
[ -d "$APP/bin.legacy.bak-stampB" ] && check 'B: 旧后端留了 legacy 备份' yes || check 'B: 旧后端留了 legacy 备份' no

rm -rf "$ROOT"
echo "--- 结论: $([ $fail -eq 0 ] && echo PASS || echo FAIL) ---"
exit $fail
