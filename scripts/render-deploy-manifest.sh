#!/usr/bin/env bash
# scripts/render-deploy-manifest.sh —— 按版本渲染**镜像版**部署清单（issue #20 判据 3）
#
# 为什么要有渲染器：镜像 tag 与 digest 都只在发布那一刻才确定（digest 由镜像构建产出）
# ⇒ 清单里的镜像锚点**不能手写**（手写就等于「锚点与发布物无绑定关系」）。
#   本脚本把模板里的 __KUBOARD_IMAGE__ 渲染成
#   `<仓库>:<tag>@<sha256:digest>`（tag + digest 双锚定 ⇒ 不可漂移）。
#
# 用法：render-deploy-manifest.sh <tag> <sha256:digest> <输出路径> [镜像仓库]
#   例：render-deploy-manifest.sh v0.3.3 sha256:abc… dist/deploy/kuboard-v0.3.3.yaml
#
# 口径：digest 必须是 sha256: 开头（只接受 digest 形态，不接受裸 tag ——
#   裸 tag 是**可变引用**，digest 才是不可变锚点）。

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TPL="$ROOT/deploy/k8s-home/10-kuboard-image.yaml.tmpl"

if [ "$#" -lt 3 ]; then
  echo "用法：$0 <tag> <sha256:digest> <输出路径> [镜像仓库]"
  exit 2
fi

TAG="$1"
DIGEST="$2"
OUT="$3"
REPO="${4:-ghcr.io/yi-nology/kubuddy-service}"

[ -f "$TPL" ] || { echo "✗ 找不到模板：$TPL"; exit 2; }

case "$TAG" in
  v[0-9]*) ;;
  *) echo "✗ tag 形态不对（应形如 v0.3.3）：$TAG"; exit 2 ;;
esac

case "$DIGEST" in
  sha256:*) ;;
  *) echo "✗ digest 形态不对（应为 sha256:<64 hex>）：$DIGEST"; exit 2 ;;
esac

IMAGE="${REPO}:${TAG}@${DIGEST}"
mkdir -p "$(dirname "$OUT")"
sed "s|__KUBOARD_IMAGE__|${IMAGE}|g" "$TPL" > "$OUT"

grep -q "image: ${IMAGE}" "$OUT" || { echo "✗ 渲染失败：占位符未被替换"; exit 1; }
grep -q '__KUBOARD_IMAGE__' "$OUT" && { echo "✗ 渲染失败：仍有未替换的占位符"; exit 1; }

echo "✓ 已渲染 $OUT"
echo "  image = ${IMAGE}"
