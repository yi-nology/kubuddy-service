#!/usr/bin/env bash
# sandbox-case.sh —— 对交付脚本做「不碰现网」的行为回归（一个用例一次运行）。
#
# 用法: sandbox-case.sh <交付脚本路径> <用例名>
#   用例: corrupt-tar | good-bundle | stale-view
# 退出码: 0 = 该用例的期望成立；非 0 = 不成立（回归失败）
set -uo pipefail
SCRIPT="${1:?需要脚本路径}"
# 下面会 cd 进沙箱目录跑脚本 ⇒ 脚本路径必须是绝对路径
SCRIPT="$(cd "$(dirname "$SCRIPT")" && pwd)/$(basename "$SCRIPT")"
CASE="${2:?需要用例名}"
HERE="$(cd "$(dirname "$0")" && pwd)"
SB="${SANDBOX_ROOT:?需要 SANDBOX_ROOT}"

rm -rf "$SB"
mkdir -p "$SB/app/public" "$SB/incoming" "$SB/tmp"

# 现网「旧内容」
printf '<html>OLD-FRONTEND</html>\n' > "$SB/app/public/index.html"
printf 'old-js-payload\n' > "$SB/app/public/old-chunk.js"
mkdir -p "$SB/app/bin"
printf 'OLD-BINARY\n' > "$SB/app/bin/kubuddy-service"

BUILD="$SB/build"
rm -rf "$BUILD"; mkdir -p "$BUILD/public"
if [ "$CASE" = "corrupt-tar" ]; then
  # 截断的 gzip：sha256 与期望一致，但 tar 解不开（模拟传输损坏）
  printf 'not-a-real-gzip-stream' > "$SB/incoming/kuboard-bundle-vben.tgz"
else
  printf '<html>NEW-FRONTEND</html>\n' > "$BUILD/public/index.html"
  printf 'new-js-payload\n' > "$BUILD/public/app.js"
  COPYFILE_DISABLE=1 tar -czf "$SB/incoming/kuboard-bundle-vben.tgz" -C "$BUILD" .
fi
EXPECT=$(shasum -a 256 "$SB/incoming/kuboard-bundle-vben.tgz" | awk '{print $1}')

# good-bundle 用例跳过外部自检（沙箱里没有隧道，外部自检必然失败）；
# no-tunnel 用例反过来专门验证「外部自检失败 ⇒ 不得报成功」。
if [ "$CASE" = "good-bundle" ]; then
  export CASE_SKIP_EXT=1
else
  export CASE_SKIP_EXT="${SKIP_EXTERNAL_CHECK:-0}"
fi

# stale-view：让「应用 Pod」看到旧副本（模拟旧 Pod 仍在服务、内容没换）
if [ "$CASE" = "stale-view" ]; then
  mkdir -p "$SB/view"
  cp -R "$SB/app/." "$SB/view/"
  export SANDBOX_VIEW="$SB/view"
else
  export SANDBOX_VIEW="$SB/app"
fi
export SANDBOX="$SB"

K="$SB/fake-k.sh"
cp "$HERE/fake-k.sh" "$K" || { echo "!! 缺少 fake-k.sh" >&2; exit 2; }

set +e
OUT=$(cd "$SB" && EXPECT="$EXPECT" BRIDGE=127.0.0.1 PORT=8899 \
      K="$K" EXPECT_VERSION=v0.3.1 EXPECT_COMMIT=deadbeef \
      SKIP_EXTERNAL_CHECK=${CASE_SKIP_EXT:-0} \
      bash "$SCRIPT" 2>&1)
RC=$?
set -e

fail() { echo "FAIL[$CASE]: $*" >&2; echo "--- 脚本输出 ---"; printf '%s\n' "$OUT" | tail -20; exit 1; }

case "$CASE" in
  corrupt-tar)
    [ "$RC" != "0" ] || fail "截断包却 exit 0（解包失败被当成成功）"
    printf '%s' "$OUT" | grep -q 'DEPLOY_VBEN_OK' && fail "截断包却打印了 DEPLOY_VBEN_OK"
    [ -f "$SB/app/public/index.html" ] || fail "现网 public 被搞没了（半截产物被推上线）"
    grep -q 'OLD-FRONTEND' "$SB/app/public/index.html" || fail "现网内容被改动了"
    ;;
  good-bundle)
    [ "$RC" = "0" ] || fail "正常包却失败（exit=$RC）"
    printf '%s' "$OUT" | grep -q 'DEPLOY_VBEN_OK' || fail "正常包却没打印 DEPLOY_VBEN_OK"
    grep -q 'NEW-FRONTEND' "$SB/app/public/index.html" || fail "新内容没换上"
    [ -f "$SB/app/public/old-chunk.js" ] || fail "旧哈希分包被删了（会让已加载站点的动态导入 404）"
    [ -f "$SB/app/.release-manifest.json" ] || fail "没写发布清单（版本↔内容凭据缺失）"
    grep -q 'frontendIndexSha256' "$SB/app/.release-manifest.json" || fail "发布清单缺指纹字段"
    ;;
  stale-view)
    [ "$RC" != "0" ] || fail "旧 Pod 仍在服务却判成功（看起来成功其实没生效）"
    printf '%s' "$OUT" | grep -q 'DEPLOY_VBEN_OK' && fail "旧 Pod 场景却打印了 DEPLOY_VBEN_OK"
    ;;
  no-tunnel)
    [ "$RC" != "0" ] || fail "外部自检失败却判成功（未闭环却报成功）"
    printf '%s' "$OUT" | grep -q 'DEPLOY_VBEN_OK' && fail "外部自检失败却打印了 DEPLOY_VBEN_OK"
    ;;
  *)
    echo "未知用例: $CASE" >&2; exit 2 ;;
esac

echo "PASS[$CASE] exit=$RC"
