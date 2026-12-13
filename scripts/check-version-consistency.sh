#!/usr/bin/env bash
# check-version-consistency.sh —— KuBuddy 版本一致性门禁。
#
# 对账口径（任一不一致非零退出）：
#   1. pkg/version.DefaultVersion —— 构建期兜底常量（无 tag 构建时用）
#   2. pkg/version.UpstreamVersion —— 上游基线（契约常量，不参与本门禁）
#   3. CHANGELOG.md 顶部版本段
#   4. git tag —— **EXPECT_VERSION 给定时，该 tag 必须真实存在**
#
# ⚠️ 为何要「兜底常量 vs tag」对账：pkg/version.DefaultVersion 是**编译进二进制的
#    字面量**（go run / 无 tag 构建时的回退），若它与最近 tag 漂移，则「本地看到的
#    版本」与「发布出去的版本」不一致 ⇒ 官网版本页、诊断接口会显示错版本。
#
# ⚠️ 2026-12-12 修掉的真 bug：EXPECT_VERSION 之前**只被拼进错误提示**，从未参与判定
#    ⇒ 「Verify version consistency」这一步对 workflow_dispatch 传入的任意 tag 一律放行
#    （实测：EXPECT_VERSION=v99.0.0 仍然 exit 0）。现在 EXPECT_VERSION 是**硬断言**，
#    并且要求该 tag 在 git 里真实存在 ⇒ 不能凭空造版本发布。
#
# EXPECT_VERSION 可显式给定期望值（CI 传 tag 名）。
set -euo pipefail
cd "$(dirname "$0")/.."

ver='v[0-9]+\.[0-9]+\.[0-9]+'

# 提取一律 grep -oE（BSD/GNU sed 对 BRE 的 "+" 支持不一致，不用 sed 正则）
default_v=$(grep -m1 -oE "DefaultVersion *= *\"${ver}\"" pkg/version/version.go | grep -oE "$ver")
changelog=$(grep -m1 -oE "^## \[${ver}\] " CHANGELOG.md 2>/dev/null | grep -oE "$ver" || true)
latest_tag=$(git tag --list 'v[0-9]*' --sort=-v:refname 2>/dev/null | head -1)

expect="${EXPECT_VERSION:-}"
fail=0
note() { printf '%s\n' "$*"; }
bad() { note "✗ $1 = ${2:-<空>}，期望 ${3:-<空>}"; fail=1; }

[ -n "$default_v" ] || bad "pkg/version.DefaultVersion 未解析" "$default_v" "$expect"

# ── EXPECT_VERSION 给定 = CI 正在发布这个版本 ⇒ 它是**硬判据** ──────────────
if [ -n "$expect" ]; then
  if ! printf '%s' "$expect" | grep -qE "^${ver}$"; then
    bad "EXPECT_VERSION 格式" "$expect" "vX.Y.Z"
  else
    [ "$default_v" = "$expect" ] || bad "pkg/version.DefaultVersion" "$default_v" "$expect"
    if [ -n "$changelog" ]; then
      [ "$changelog" = "$expect" ] || bad "CHANGELOG 顶部版本" "$changelog" "$expect"
    else
      bad "CHANGELOG 顶部版本" "<无>" "$expect"
    fi
    # tag 必须真实存在：不存在 ⇒ 这次「发布」会凭空造一个 tag（发布物与仓库历史脱钩）
    if ! git rev-parse --verify "refs/tags/${expect}" >/dev/null 2>&1; then
      bad "git tag（发布版本必须已存在）" "<不存在>" "$expect"
    fi
    # 兜底常量与「最新 tag」一致（保留旧口径：本地看到的版本不能漂移）
    if [ -n "$latest_tag" ] && [ "$latest_tag" != "$expect" ]; then
      bad "最新 tag（拒绝重发旧版本以免覆盖既有 Release）" "$latest_tag" "$expect"
    fi
  fi
else
  # 无 EXPECT_VERSION（本地开发态）：只做「兜底常量 == 最新 tag」与 CHANGELOG 对账
  if [ -n "$latest_tag" ]; then
    [ "$default_v" = "$latest_tag" ] || bad "pkg/version.DefaultVersion" "$default_v" "$latest_tag"
  fi
  if [ -n "$changelog" ]; then
    [ "$changelog" = "$default_v" ] || bad "CHANGELOG 顶部版本" "$changelog" "$default_v"
  fi
fi

# tag 构建再对账 git tag（GITHUB_REF 指向 tag 时）
if [ -n "${GITHUB_REF:-}" ] && [ "${GITHUB_REF#refs/tags/}" != "$GITHUB_REF" ]; then
  [ "${GITHUB_REF#refs/tags/}" = "$default_v" ] || bad "git tag" "${GITHUB_REF#refs/tags/}" "$default_v"
fi

if [ "$fail" -ne 0 ]; then
  note "版本一致性检查失败（兜底常量 / CHANGELOG / tag）"
  exit 1
fi
note "✓ 版本一致：${default_v}（CHANGELOG=${changelog:-<无>}；最新 tag=${latest_tag:-<无>}；发布版本=${expect:-<未指定>}）"
