#!/usr/bin/env bash
# release-smoke.sh —— 发布链路冒烟/回归脚本（把 2026-12-12 这次审计的手工步骤固化成可重复跑）。
#
# 覆盖链路分段：
#   1) 触发/版本门禁：发布 tag 必须存在、必须与构建提交一致、不得覆盖既有 Release
#   2) 构建/制品：产物必须带 commit/buildTime（链接器保命）、必须有逐产物 sha256 清单
#   3) 部署/交付：解包失败必须非零退出、不得把半截产物推上线、必须比对实际生效指纹
#   4) 验收：只 pong 不算成功；旧 Pod 仍在服务必须判失败
#   5) 现网只读对账（--live）：PVC 指纹、发布清单、残留堆积、Harbor 制品可追溯性
#
# 用法:
#   bash scripts/release-smoke.sh            # 静态契约 + 沙箱回归（不碰现网、不需要网络）
#   bash scripts/release-smoke.sh --live     # 追加现网只读对账（kubectl，需 prod-home context）
#   HARBOR_AUTH=$(base64 user:pass) bash scripts/release-smoke.sh --live --harbor
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

LIVE=0
HARBOR=0
for a in "$@"; do
  case "$a" in
    --live) LIVE=1 ;;
    --harbor) HARBOR=1 ;;
    *) echo "未知参数: $a" >&2; exit 2 ;;
  esac
done

PASS=0
FAIL=0
ok()   { PASS=$((PASS+1)); printf '  ✓ %s\n' "$*"; }
bad()  { FAIL=$((FAIL+1)); printf '  ✗ %s\n' "$*"; }
sec()  { printf '\n== %s\n' "$*"; }

# 断言某个文件包含某个字符串
has() { # has <file> <pattern> <说明>
  if grep -qE -- "$2" "$1" 2>/dev/null; then ok "$3"; else bad "$3"; fi
}
hasnt() { # hasnt <file> <pattern> <说明>（只看真正的命令行，注释里的示例不算）
  if grep -vE '^[[:space:]]*#' "$1" 2>/dev/null | grep -qE -- "$2"; then bad "$3"; else ok "$3"; fi
}

sec "1) 版本门禁（触发段：发布版本不能凭空造）"
if EXPECT_VERSION=v99.0.0 ./scripts/check-version-consistency.sh >/dev/null 2>&1; then
  bad "EXPECT_VERSION=v99.0.0 竟然通过了（门禁形同虚设）"
else
  ok "错误的 EXPECT_VERSION 被拦下"
fi
if ./scripts/check-version-consistency.sh >/dev/null 2>&1; then
  ok "本地开发态（无 EXPECT_VERSION）通过"
else
  bad "本地开发态门禁误报"
fi
LATEST_TAG=$(git tag --list 'v[0-9]*' --sort=-v:refname | head -1)
if [ -n "$LATEST_TAG" ]; then
  if EXPECT_VERSION="$LATEST_TAG" ./scripts/check-version-consistency.sh >/dev/null 2>&1; then
    ok "真实 tag（${LATEST_TAG}）通过"
  else
    bad "真实 tag（${LATEST_TAG}）被误拦"
  fi
fi
if ./scripts/gen-changelog.sh --check >/dev/null 2>&1; then
  ok "CHANGELOG 与 git 历史一致"
else
  bad "CHANGELOG 与 git 历史不一致（跑 ./scripts/gen-changelog.sh）"
fi

sec "1b) Bash 3.2 变量语法（变量后紧跟全角标点必须加花括号）"
# Bash 3.2 按字节解析变量名：未加花括号的变量紧跟全角括号/逗号时会把多字节字符当变量名一部分，
# set -u 下报 unbound variable（#141）。全仓 .sh 静态扫描防回潮。
BADVARS=$(python3 - <<'PY'
import os, re
pat = re.compile(r'\$([A-Za-z_][A-Za-z0-9_]*)(?=[^\x00-\x7f])')
hits = []
for dp, _, fs in os.walk('.'):
    if dp.startswith('./.git') or '/.git' in dp:
        continue
    for f in fs:
        if not f.endswith('.sh'):
            continue
        p = os.path.join(dp, f)
        for i, line in enumerate(open(p, encoding='utf-8', errors='replace'), 1):
            for m in pat.finditer(line):
                hits.append(f"{p}:{i} -> {m.group(0)}")
if hits:
    print('\n'.join(sorted(hits)))
PY
)
if [ -z "$BADVARS" ]; then
  ok '未发现「$VAR 紧跟全角标点」的写法'
else
  bad '发现 Bash 3.2 不安全的变量写法（请改为 ${VAR} 形态）：'
  printf '%s\n' "$BADVARS" | sed 's/^/      /'
fi

sec "2) Release 工作流契约（制品段：tag 唯一性 / 不可覆盖 / 可回溯）"
WF=.github/workflows/release.yml
has "$WF" 'Verify release tag exists and matches HEAD' "存在「发布 tag 必须存在且指向本次提交」校验"
has "$WF" 'gh release view' "存在「Release 已存在则拒绝覆盖」校验"
has "$WF" 'pkg/version.commit=' "ldflags 注入 commit"
has "$WF" 'pkg/version.buildTime=' "ldflags 注入 buildTime"
has "$WF" 'build-manifest.json' "产出逐产物 sha256 清单（build-manifest.json）"
has "$WF" 'attest-build-provenance' "产出 SLSA provenance 溯源"
has "$WF" 'pkg/version.version=' "ldflags 注入 version"
has "$WF" 'mktemp -d .*RUNNER_TEMP' "多平台构建使用工作区外的临时目录"
hasnt "$WF" '-o[[:space:]]+"?(\./)?dist/' "构建期间不向 dist 写入二进制"
has "$WF" 'go version -m .*vcs\.modified=false' "逐个检查二进制的 Git 工作区标记"

sec "2b) 镜像流水线契约（release-image.yml）"
WFF=.github/workflows/release-image.yml
has "$WFF" 'inputs\.tag \|\| github\.ref' "镜像流水线按 inputs.tag 检出（dispatch 历史 tag 不再在 tag/HEAD 守卫处必红）"
has "$WFF" 'build-args:' "镜像构建传 build-args（VERSION/GIT_COMMIT/BUILD_TIME）"
has "$WFF" 'VERSION=.*steps\.version\.outputs\.tag' "镜像 build-args 的 VERSION 取已校验的版本 tag"
hasnt "$WFF" 'created = os\.environ\.get\("BUILD_TIME"' "不再保留未注入的 BUILD_TIME 死读取"

sec "3) 产物元数据保命（链接器会删掉没被引用的包级变量）"
has main.go 'version\.Commit\(\)' "main.go 引用 version.Commit()（否则 -X commit 静默失效）"
has main.go 'version\.BuildTime\(\)' "main.go 引用 version.BuildTime()"
has tools/templates/main.go.tmpl 'version\.Commit\(\)' "main.go 模板同步（避免重新生成后回退）"

sec "4) 交付脚本契约（部署段：失败必须停、半截产物不得上线）"
for f in deploy/k8s-home/deliver_vben.sh deploy/k8s-home/deploy_vben.sh; do
  has "$f" 'set -euo pipefail' "$f 打开 errexit"
  hasnt "$f" "grep -q '\(\^\|/\)bin/'" "$f 不再用 BRE 写法的 bin 判据（永不命中的死代码）"
  has "$f" 'stage-' "$f 先解到 staging 再换装"
  has "$f" '落地自证' "$f 有落地自证（解包后校验内容）"
  has "$f" 'index.html 指纹' "$f 验收比对实际生效的前端指纹"
  has "$f" 'rollout status' "$f 检查 rollout 结果"
done
has deploy/k8s-home/deliver_vben.sh 'SKIP_EXTERNAL_CHECK' "外部自检可判定（不再无条件打印成功标记）"
has deploy/k8s-home/deliver_vben.sh 'release-manifest.json' "投递后写发布清单（版本↔内容凭据）"

sec "5) 沙箱行为回归（不碰现网）"
SMOKE=tools/release-smoke
if [ -x "$SMOKE/sandbox-case.sh" ]; then
  TMPROOT=$(mktemp -d)
  trap 'rm -rf "$TMPROOT"' EXIT
  for c in corrupt-tar good-bundle stale-view no-tunnel; do
    if SANDBOX_ROOT="$TMPROOT/$c" bash "$SMOKE/sandbox-case.sh" deploy/k8s-home/deliver_vben.sh "$c" >/dev/null 2>&1; then
      ok "沙箱用例 $c 符合预期"
    else
      bad "沙箱用例 $c 不符合预期（跑：SANDBOX_ROOT=$TMPROOT/$c bash $SMOKE/sandbox-case.sh deploy/k8s-home/deliver_vben.sh ${c}）"
    fi
  done
else
  bad "缺少 $SMOKE/sandbox-case.sh"
fi

if [ "$LIVE" = "1" ]; then
  sec "6) 现网只读对账（--live，kube context=prod-home）"
  CTX="${CTX:-prod-home}"
  NS=kuboard
  if command -v kubectl >/dev/null 2>&1 && kubectl --context "$CTX" get ns >/dev/null 2>&1; then
    ok "kubectl context $CTX 可用"
    POD=$(kubectl --context "$CTX" -n "$NS" get pod -l app=kubuddy-service -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
    if [ -n "$POD" ]; then
      ok "kubuddy-service Pod：$POD"
      if kubectl --context "$CTX" -n "$NS" exec "$POD" -- wget -qO- http://127.0.0.1:9090/ping 2>/dev/null | grep -q pong; then
        ok "/ping → pong（注意：pong 只证明有进程在应答，不证明版本对）"
      else
        bad "/ping 未返回 pong"
      fi
      if kubectl --context "$CTX" -n "$NS" exec "$POD" -- test -f /app/.release-manifest.json >/dev/null 2>&1; then
        ok "现网存在发布清单 /app/.release-manifest.json"
        kubectl --context "$CTX" -n "$NS" exec "$POD" -- cat /app/.release-manifest.json 2>/dev/null | sed 's/^/      /'
      else
        bad "现网没有发布清单（版本↔内容凭据缺失；本轮修复后新交付才有）"
      fi
      LEG=$(kubectl --context "$CTX" -n "$NS" exec "$POD" -- sh -c 'ls -d /app/public.legacy.bak-* 2>/dev/null | wc -l' 2>/dev/null | tr -d ' \r')
      USE=$(kubectl --context "$CTX" -n "$NS" exec "$POD" -- sh -c 'du -sm /app 2>/dev/null | cut -f1' 2>/dev/null | tr -d ' \r')
      echo "      残留 legacy 备份目录数=${LEG}，/app 用量=${USE:-?}MB"
      if [ -n "$LEG" ] && [ "$LEG" -gt 2 ]; then
        bad "残留备份目录 $LEG 个（PVC 容量有限，需要人工确认后清理）"
      else
        ok "残留备份目录在可接受范围"
      fi
    else
      bad "找不到 kubuddy-service Pod"
    fi
  else
    bad "kubectl context $CTX 不可用（跳过现网对账）"
  fi

  if [ "$HARBOR" = "1" ]; then
    sec "7) Harbor 制品可追溯性（--harbor，需要 HARBOR_AUTH）"
    if [ -z "${HARBOR_AUTH:-}" ]; then
      bad "未提供 HARBOR_AUTH（base64 后的 user:pass）"
    else
      REG=${HARBOR_REGISTRY:-http://10.10.10.253:50080}
      for repo in "$@"; do :; done
      for repo in fuxi/engine enjoydream-dev/user enjoydream-dev/sso; do
        TAGS=$(curl -s -m 20 -u "${HARBOR_AUTH}" "$REG/v2/${repo}/tags/list" | python3 -c "import sys,json;print(' '.join((json.load(sys.stdin) or {}).get('tags') or []))" 2>/dev/null)
        n=$(printf '%s' "$TAGS" | wc -w | tr -d ' ')
        tmp=$(printf '%s' "$TAGS" | tr ' ' '\n' | grep -c '^fuxi-deploy_' || true)
        echo "      ${repo}: tag 数=${n}，其中 fuxi-deploy_* 残留=${tmp}"
        if [ "${tmp:-0}" -gt 0 ]; then
          bad "${repo} 仍有 ${tmp} 个 fuxi-deploy_* 临时 tag 残留（清理需用户确认）"
        fi
      done
    fi
  fi
fi

printf '\n========================================\n'
printf "release-smoke: 通过 ${PASS} / 失败 ${FAIL}\n"
[ "$FAIL" -eq 0 ] || exit 1
