#!/usr/bin/env bash
# 把 Go 版 Kuboard（kubuddy-service 后端 + kuboard-web 前端）部署到 home-k8s 集群（10.10.10.20）。
#
# 交付通道说明：本地镜像仓库 10.10.10.253:50080 需要认证、节点 SSH 不通 ⇒ 不用镜像，
# 改为「静态二进制 + 前端 dist 打包成 tgz → kubectl cp 进 PVC → alpine 容器里执行」。
#
# 用法：
#   bash deploy.sh bundle     # 组包（bin/public/etc/certs → /tmp/kuboard-bundle.tgz）
#   bash deploy.sh apply      # 部署 + 播种文件 + 等待就绪 + 自检
#   bash deploy.sh status     # 查看状态
set -euo pipefail

CTX="${CTX:-prod-home}"
NS=kuboard
# 不再钉 nodeSelector：调度位置由 local-path PV 的 nodeAffinity 决定
# （钉死 hostname 会与 PV 亲和冲突 ⇒ Pod 永远 Pending，见 docs/incident-rpi5-022-pvc-2026-12-14.md）
NODE_DB=rpi5-023
NODEPORT=30893
ROOT=/Users/zhangyi/kuboard
BIN=/tmp/kubuddy-service-linux-arm64
STAGE=/tmp/kuboard-bundle
TGZ=/tmp/kuboard-bundle.tgz
# rpi5-022（10.10.10.22）已于 2026-12-14 整机失联 ⇒ 入口改用存活节点；NodePort 在任一 Ready 节点上都可达
URL="http://10.10.10.21:${NODEPORT}"

k() { kubectl --context "$CTX" "$@"; }

# 部署期口令注入（公开仓不落真口令）：清单里是占位符，真值从本机取。
# shellcheck source=../secret-render.sh
. "$(cd "$(dirname "$0")/.." && pwd)/secret-render.sh"

bundle() {
  echo "==> 组包"
  [ -x "$BIN" ] || { echo "!! 缺少后端二进制 ${BIN}（先跑 GOOS=linux GOARCH=arm64 go build -tags timetzdata）" >&2; exit 1; }
  [ -f "$ROOT/kuboard-web/dist/index.html" ] || { echo "!! 缺少前端 dist/index.html" >&2; exit 1; }
  rm -rf "$STAGE"; mkdir -p "$STAGE"/{bin,etc,certs}
  cp "$BIN" "$STAGE/bin/kubuddy-service"
  cp -R "$ROOT/kuboard-web/dist" "$STAGE/public"
  cp "$ROOT/kubuddy-service/etc/config.yaml" "$STAGE/etc/config.yaml"
  cp /etc/ssl/cert.pem "$STAGE/certs/ca-certificates.crt"
  chmod +x "$STAGE/bin/kubuddy-service"
  tar -czf "$TGZ" -C "$STAGE" .
  echo "    $(du -h "$TGZ" | cut -f1)  $TGZ"
  shasum -a 256 "$TGZ"
}

preflight_legacy() {
  # 改名守卫（2026-12-06）：Deployment 名换过两轮 kuboard-go → kubuddy → kubuddy-service，
  # 新旧名字**共用同一个 RWO PVC（kuboard-app-v3）与容器端口 9090（NodePort 30893）** ⇒
  # 旧名 Deployment 还在就 apply 新清单，新 Pod 会卡在挂载/端口上，或者反过来把 PVC 抢走。
  # 这里不猜，检测到旧名就中止，并打印处置顺序。
  local legacy found=""
  for legacy in kuboard-go kubuddy; do
    if k -n "$NS" get deploy "$legacy" --ignore-not-found -o name 2>/dev/null | grep -q .; then
      found="${found} ${legacy}"
    fi
  done
  if [ -n "$found" ]; then
    {
      echo "!! 检测到旧的 Deployment:${found}"
      echo "   它与本清单的 kubuddy-service 共用 RWO PVC kuboard-app-v3 与 NodePort 30893，"
      echo "   直接下发会让新 Pod 起不来（或两者互相抢挂载）。请先删旧、确认 Pod 消失，再重跑："
      echo "       kubectl --context ${CTX} -n ${NS} delete deploy <上面列出的旧名>"
      echo "   卷上的旧二进制 /app/bin/kuboard-go 保留，可回滚。"
    } >&2
    exit 3
  fi
}

apply() {
  preflight_legacy
  echo "==> [1/6] 建命名空间 + MySQL"
  # 口令占位符 → 本机真值：缺口令就直接中止，别把占位符发下去（应用会 1045）。
  kb_load_secrets
  KB_RENDER_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kb-render.XXXXXX")"
  trap 'rm -rf "$KB_RENDER_DIR"' EXIT
  kb_render_dir "$ROOT/deploy/k8s-home" "$KB_RENDER_DIR"
  k apply -f "$KB_RENDER_DIR/00-mysql.yaml"
  k -n "$NS" rollout status deploy/mysql --timeout=300s
  echo "==> [2/6] 建应用 PVC / 播种 Pod / Deployment"
  k apply -f "$KB_RENDER_DIR/10-kuboard.yaml"
  k apply -f "$ROOT/deploy/k8s-home/05-seed.yaml"
  k -n "$NS" wait --for=condition=Ready pod/kb-seed --timeout=180s
  echo "==> [3/6] 投递应用包到 PVC"
  k -n "$NS" cp "$TGZ" kb-seed:/tmp/kuboard-bundle.tgz
  # 落地自证（2026-12-12 收紧）：解包失败必须立刻停。
  # 旧实现只 ls 一下就往下走 ⇒ 半截产物会被"自检通过 + 报告完成"掩盖。
  k -n "$NS" exec kb-seed -- sh -c 'cd /app && tar -xzf /tmp/kuboard-bundle.tgz && chmod +x /app/bin/kubuddy-service && test -f /app/public/index.html && test -s /app/bin/kubuddy-service && test -s /app/etc/config.yaml && echo LANDED_OK'
  # 指纹：解包后与重启后各取一次，用来证明"跑着的确实是刚投的那份"
  LANDED_HTML_SHA=$(k -n "$NS" exec kb-seed -- sha256sum /app/public/index.html | awk '{print $1}')
  LANDED_BIN_SHA=$(k -n "$NS" exec kb-seed -- sha256sum /app/bin/kubuddy-service | awk '{print $1}')
  echo "    落地 index.html sha256 = $LANDED_HTML_SHA"
  k -n "$NS" delete pod kb-seed --wait=false
  echo "==> [4/6] 重启应用并等就绪"
  # ⚠️ 必须显式 rollout restart：只换文件不重启 = 静默空操作（进程仍持旧 inode），
  #    而旧实现恰恰没有 restart ⇒ 同版本重投"看起来成功、其实没生效"。
  k -n "$NS" rollout restart deploy/kubuddy-service
  k -n "$NS" rollout status deploy/kubuddy-service --timeout=300s
  echo "==> [5/6] 节点侧自检（/ping 免鉴权；用带鉴权的接口会返回 401 误判为失败）"
  k -n "$NS" exec deploy/kubuddy-service -- sh -c 'wget -qO- http://127.0.0.1:9090/ping; echo'
  # 验收判据：**比对实际生效的文件指纹**，不能只看 /ping（旧 Pod 也会 pong）
  LIVE_HTML_SHA=$(k -n "$NS" exec deploy/kubuddy-service -- sha256sum /app/public/index.html | awk '{print $1}')
  LIVE_BIN_SHA=$(k -n "$NS" exec deploy/kubuddy-service -- sha256sum /app/bin/kubuddy-service | awk '{print $1}')
  [ "$LIVE_HTML_SHA" = "$LANDED_HTML_SHA" ] || { echo "!! 前端指纹不符（线上 $LIVE_HTML_SHA / 落地 ${LANDED_HTML_SHA}）" >&2; exit 1; }
  [ "$LIVE_BIN_SHA" = "$LANDED_BIN_SHA" ] || { echo "!! 后端二进制指纹不符（线上 $LIVE_BIN_SHA / 落地 ${LANDED_BIN_SHA}）" >&2; exit 1; }
  echo "    指纹一致（前端 $LIVE_HTML_SHA / 后端 ${LIVE_BIN_SHA}）"
  echo "==> [6/6] 本机可达性"
  curl -s -o /dev/null -w "    ${URL}/ping → %{http_code}\n" "${URL}/ping"
  curl -s -o /dev/null -w "    ${URL}/ (首页) → %{http_code}\n" "${URL}/"
  echo "完成：$URL"
}

status() {
  k -n "$NS" get pods,svc,deploy,pvc 2>&1
  k -n "$NS" logs deploy/kubuddy-service --tail=30 2>&1
}

case "${1:-apply}" in
  bundle) bundle ;;
  apply) bundle; apply ;;
  status) status ;;
  *) echo "用法: $0 {bundle|apply|status}" >&2; exit 2 ;;
esac
