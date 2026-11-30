#!/usr/bin/env bash
# check-version-consistency.sh —— KuBuddy 版本一致性门禁。
#
# 对账四处口径（任一不一致非零退出）：
#   1. pkg/version.DefaultVersion —— 构建期兜底常量（无 tag 构建时用）
#   2. pkg/version.UpstreamVersion —— 上游基线（契约常量，不参与本门禁）
#   3. CHANGELOG.md 顶部版本段
#   4. git tag（仅在 tag 构建/CI 的 tag 触发时对账）
#
# ⚠️ 为何要「兜底常量 vs tag」对账：pkg/version.DefaultVersion 是**编译进二进制的
#    字面量**（go run / 无 tag 构建时的回退），若它与最近 tag 漂移，则「本地看到的
#    版本」与「发布出去的版本」不一致 ⇒ 官网版本页、诊断接口会显示错版本。
#
# EXPECT_VERSION 可显式给定期望值（CI 传 tag 名）。
set -euo pipefail
cd "$(dirname "$0")/.."

ver='v[0-9]+\.[0-9]+\.[0-9]+'

# 提取一律 grep -oE（BSD/GNU sed 对 BRE 的 "+" 支持不一致，不用 sed 正则）
default_v=$(grep -m1 -oE "DefaultVersion *= *\"${ver}\"" pkg/version/version.go | grep -oE "$ver")
changelog=$(grep -m1 -oE "^## \[${ver}\] " CHANGELOG.md 2>/dev/null | grep -oE "$ver" || true)
latest_tag=$(git tag --list 'v[0-9]*' --sort=-v:refname 2>/dev/null | head -1)

expect="${EXPECT_VERSION:-${latest_tag:-}}"
fail=0
note() { printf '%s\n' "$*"; }
bad() { note "✗ $1 = ${2:-<空>}，期望 ${3:-<空>}"; fail=1; }

[ -n "$default_v" ] || bad "pkg/version.DefaultVersion 未解析" "$default_v" "$expect"

# 有 tag 时，兜底常量必须与最新 tag 一致（否则本地版本显示漂移）
if [ -n "$latest_tag" ]; then
  [ "$default_v" = "$latest_tag" ] || bad "pkg/version.DefaultVersion" "$default_v" "$latest_tag"
fi

# 有 CHANGELOG 时，顶部段必须与兜底常量一致
if [ -n "$changelog" ]; then
  [ "$changelog" = "$default_v" ] || bad "CHANGELOG 顶部版本" "$changelog" "$default_v"
fi

# tag 构建再对账 git tag
if [ -n "${GITHUB_REF:-}" ] && [ "${GITHUB_REF#refs/tags/}" != "$GITHUB_REF" ]; then
  [ "${GITHUB_REF#refs/tags/}" = "$default_v" ] || bad "git tag" "${GITHUB_REF#refs/tags/}" "$default_v"
fi

if [ "$fail" -ne 0 ]; then
  note "版本一致性检查失败（兜底常量 / CHANGELOG / tag）"
  exit 1
fi
note "✓ 版本一致：${default_v}（CHANGELOG=${changelog:-<无>}；最新 tag=${latest_tag:-<无>}）"
