#!/usr/bin/env bash
# gen-changelog.sh —— 从 git tag + 提交信息生成 CHANGELOG.md。
#
# 范围：按 tag 切分提交区间，每个 tag 一段，段内按 conventional commit 分类
# （feat / fix / perf / refactor / docs / test / chore）。
#
# 用法：
#   ./scripts/gen-changelog.sh            # 生成 CHANGELOG.md（覆盖）
#   ./scripts/gen-changelog.sh --check    # 只校验是否最新（CI 门禁用）
#
# 幂等：同样的 git 历史生成同样的文件 ⇒ --check 可作 CI 门禁。
set -euo pipefail
cd "$(dirname "$0")/.."

CHECK_ONLY=0
[ "${1:-}" = "--check" ] && CHECK_ONLY=1

OUT="$(mktemp)"
trap 'rm -f "$OUT"' EXIT

python3 - > "$OUT" << 'PY'
import subprocess, datetime, re, os

def run(*args):
    return subprocess.run(args, capture_output=True, text=True).stdout.strip()

tags = run('git', 'tag', '--list', 'v[0-9]*', '--sort=-v:refname').splitlines()

print('# Changelog')
print()
print('> 本文件由 `scripts/gen-changelog.sh` 从 git tag + 提交信息自动生成，请勿手工编辑。')
print('> 发布流程：`git tag vX.Y.Z && git push origin vX.Y.Z && ./scripts/gen-changelog.sh`。')
print()

if not tags:
    print('## [未发布]')
    print()
    # 未打 tag 时，把当前分支的提交全部列在「未发布」段
    cur = run('git', 'rev-parse', 'HEAD')
    lines = run('git', 'log', '--pretty=format:%h%x09%s', f'{cur}').splitlines()
    for ln in lines:
        h, _, s = ln.partition('\t')
        print(f'- {s} ({h})')
    raise SystemExit(0)

# 段边界：tag[i]..tag[i+1]（不含 tag[i+1]，含 tag[i]）
for i, tag in enumerate(tags):
    if i + 1 < len(tags):
        rng = f'{tags[i+1]}..{tags[i]}'
    else:
        rng = tag
    raw = run('git', 'log', '--pretty=format:%H%x09%ad%x09%s', '--date=short', rng)
    if not raw:
        continue
    date = ''
    for ln in raw.splitlines():
        _, _, rest = ln.partition('\t')
        d, _, s = rest.partition('\t')
        date = d
        break
    print(f'## [{tag}] - {date}')
    print()
    buckets = {}
    for ln in raw.splitlines():
        h, _, rest = ln.partition('\t')
        d, _, s = rest.partition('\t')
        m = re.match(r'^(\w+)(?:\([^)]*\))?!?:\s*(.*)$', s)
        kind = m.group(1).lower() if m else 'other'
        text = m.group(2) if m else s
        buckets.setdefault(kind, []).append((text, h[:7]))
    labels = [('feat','新增'), ('fix','修复'), ('perf','性能'),
              ('refactor','重构'), ('docs','文档'), ('test','测试'),
              ('build','构建'), ('ci','CI'), ('chore','杂项')]
    for kind, label in labels:
        items = buckets.pop(kind, [])
        if not items:
            continue
        print(f'### {label}')
        print()
        for text, h in items:
            print(f'- {text} ({h})')
        print()
    for kind, items in buckets.items():
        if not items:
            continue
        print(f'### 其他')
        print()
        for text, h in items:
            print(f'- {text} ({h})')
        print()
PY

if [ "$CHECK_ONLY" -eq 1 ]; then
  if [ -f CHANGELOG.md ] && diff -q CHANGELOG.md "$OUT" >/dev/null 2>&1; then
    echo "✓ CHANGELOG.md 与 git 历史一致"
    exit 0
  fi
  echo "✗ CHANGELOG.md 与 git 历史不一致（跑 ./scripts/gen-changelog.sh 更新）"
  exit 1
fi

cp "$OUT" CHANGELOG.md
echo "✓ 已生成 CHANGELOG.md（$(wc -l < CHANGELOG.md | tr -d ' ') 行）"
