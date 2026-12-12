#!/usr/bin/env bash
# fake-k.sh —— 本地沙箱版 kubectl 助手。
#
# 把 "kubectl exec <pod> -- <cmd>" 映射到沙箱目录，让交付脚本能在**不碰现网**的
# 前提下被完整跑一遍（解包失败、指纹不符、外部自检失败等路径都能复现）。
#
# 沙箱布局：
#   $SANDBOX/app       模拟 PVC（kb-seed 看到的视图）
#   $SANDBOX/view      模拟「应用 Pod 看到的视图」（默认 = app；指向旧副本可模拟旧 Pod 仍在服务）
#   $SANDBOX/incoming/ 跳板机上待下载的包
set -uo pipefail
SANDBOX="${SANDBOX:?需要 SANDBOX}"
POD_DIR_KB_SEED="$SANDBOX/app"
POD_DIR_APP="${SANDBOX_VIEW:-$SANDBOX/app}"

args=("$@")
mode=other
pod=""
cmd=""
cmd_flat=""
n=${#args[@]}
i=0
while [ "$i" -lt "$n" ]; do
  a="${args[$i]}"
  case "$a" in
    exec)
      mode=exec
      i=$((i+1)); pod="${args[$i]:-}"
      i=$((i+1))
      if [ "${args[$i]:-}" = "--" ]; then i=$((i+1)); fi
      cmd_flat="${args[*]:$i}"
      cmd=""
      j=$i
      while [ "$j" -lt "$n" ]; do cmd="$cmd $(printf '%q' "${args[$j]}")"; j=$((j+1)); done
      break
      ;;
    -n) i=$((i+2)) ;;
    *) i=$((i+1)) ;;
  esac
done

if [ "$mode" != "exec" ]; then
  # get/apply/wait/rollout/delete 等：沙箱里一律成功
  exit 0
fi

case "$pod" in
  kb-seed) base="$POD_DIR_KB_SEED" ;;
  deploy/kubuddy-service) base="$POD_DIR_APP" ;;
  *) base="$POD_DIR_KB_SEED" ;;
esac

# 路径映射：/app → 对应 Pod 视图；/tmp → 沙箱 tmp
# ⚠️ 必须用占位符替换：base 自身含 "/app" 与 "/tmp"，直接替换会二次命中导致路径翻倍
mapped="$cmd"
mapped="${mapped//\/app/@APPDIR@}"
mapped="${mapped//\/tmp/@TMPDIR@}"
mapped="${mapped//@APPDIR@/$base}"
mapped="${mapped//@TMPDIR@/$SANDBOX/tmp}"

# /ping 自检：沙箱里「有进程在应答」就算 pong（模拟旧 Pod 仍在服务的情形）
if printf '%s' "$cmd_flat" | grep -q '9090/ping'; then
  printf '{"message":"pong"}\n'
  exit 0
fi

# 跳板机下载：wget -q -T 60 -O <path> http://host:port/<file>
if printf '%s' "$cmd_flat" | grep -q 'wget .*-O ' && printf '%s' "$cmd_flat" | grep -q 'http://'; then
  out=$(printf '%s' "$cmd_flat" | sed -n 's/.*-O \([^ ]*\).*/\1/p')
  src=$(printf '%s' "$cmd_flat" | sed -n 's#.*http://[^/]*/\([^ ]*\).*#\1#p')
  case "$out" in
    /tmp/*) out="$SANDBOX/tmp/${out#/tmp/}" ;;
    /app/*) out="$base/${out#/app/}" ;;
  esac
  if [ -f "$SANDBOX/incoming/$src" ]; then
    mkdir -p "$(dirname "$out")"
    cp "$SANDBOX/incoming/$src" "$out"
    exit 0
  fi
  echo "wget: 404 $src" >&2
  exit 1
fi

exec bash -c "$mapped"
