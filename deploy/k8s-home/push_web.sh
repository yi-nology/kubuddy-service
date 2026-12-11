#!/usr/bin/env bash
# 只推前端 dist（后端二进制不变时用，比整包快得多）。
#
# 用法：bash push_web.sh
set -euo pipefail
ROOT=/Users/zhangyi/kuboard
WEB_TGZ=/tmp/kuboard-web.tgz
rm -f "$WEB_TGZ"
tar -czf "$WEB_TGZ" -C "$ROOT/kuboard-web/dist" .
echo "==> 前端包 $(du -h "$WEB_TGZ" | cut -f1)"
bash "$(dirname "$0")/push_bundle.sh" "$WEB_TGZ" kb-seed /app/public
