# CodeQL 告警基线（服务端）

## 为什么有这份基线

本仓的 CodeQL 结果**进不了 code scanning 告警**：私有仓 + 组织 `yi-nology` 是
free 计划 ⇒ 没有 GHAS 许可，上传 SARIF 必被拒（`Advanced security has not been
purchased.`）。所以 `.github/workflows/codeql.yml` 用 `upload: never`，把 SARIF
存成 **workflow artifact**（push 到 main / 每次 PR / 每周一 03:30）。

⇒ 人工复核 artifact 时，下面这份清单就是「已知、且已判定」的项。
**判定依据是代码与上游契约，不是告警条数。**

## 清单

行号是最近一次核对时的快照；代码改动后以 SARIF 的实际落点为准。

| 规则 | 落点 | 判定 | 依据 |
|---|---|---|---|
| `go/disabled-certificate-check` | `pkg/cluster/client.go:135`（token 导入分支） | **刻意保留** | 对齐上游 Java 的 `withUnsafeTrustMaterial()` + `withUnsafeHostnameVerifier()`（ClientBuilderUtils.java:90-96）⇒ 改成校验证书会偏离对打契约（自签 CA 集群导入会失败）。该行已有 `//nolint:gosec` 与同源注释 |
| `go/unsafe-quoting` | 6 个文件 12 处：`pkg/response/render.go:178,199,200`、`pkg/middleware/contract.go:802,930`、`pkg/middleware/ratelimit.go:119`、`pkg/static/static.go:291`、`biz/service/cd.go:63,65,80`、`biz/service/cluster_cache2.go:170,172` | **假阳性** | 拼进 JSON 字面量的每个值都先过 `json.Marshal` 转义（`jsonString` / `mustJSON` / `jsonStr` / `nodeShellJSONString`）⇒ 无法 breakout；`cluster_cache2.go` 那两处是纯错误文案，不进 JSON 字面量 |
| `go/index-out-of-bounds` | `pkg/authz/k8sruntime.go:70,126` | **假阳性** | 两处索引前都有段数守卫（`len(parts) <= 7` / `len(parts) < 9`）⇒ 越界读不可达；注释里记了守卫的来历（原版此处会抛 ArrayIndexOutOfBounds，2026-11-21 补的守卫） |
| `go/allocation-size-overflow` | `pkg/sysconf/oidc_cipher.go:256` | **假阳性** | 容量表达式是 `len(data)+len(buf)`，规则命中的是「两个 len 相加」这一形态。两个加数都来自真实内存分配（`data` 是系统配置 JSON 体，`buf` 是 GCM 密文的 JSON 编码）⇒ 要溢出 int64 需要两者都逼近 9.2×10¹⁸ 字节，不可达 |

### `allocation-size-overflow` 的历史（别再判成「已修」）

原式是 `len(data)-(end-start)+len(buf)`：带减法，理论上可能算出负容量 ⇒
`make` 负容量 panic。**2026-12-01 已改成上界 `len(data)+len(buf)`** —— 这是
真实的健壮性改进（原式不再依赖「`end-start ≤ len(data)`」这个前提）。

但**这条规则不会因此消失**：改前改后都命中同一处，改后落点从 252 行移到
256 行（表达式变长了 4 个字符）。所以它的判定是**假阳性**，不是「已修」——
按「已修」记账会得出「已清零」的假结论。

## 最近一次核对

2026-12-01 / commit `f552d85` / CodeQL run `46578003117`：artifact `codeql-sarif`
⇒ SARIF 17 条，与上表逐条对上（落点与行号也都对上了）：unsafe-quoting 12、
allocation-size-overflow 2、index-out-of-bounds 2、disabled-certificate-check 1。

## 复核方式

```bash
# 1. 跑一次 CodeQL —— artifact 名：codeql-sarif
# 2. 下载并统计本次命中
gh run download <run-id> --repo yi-nology/kubuddy-service --name codeql-sarif
python3 - <<'PY'
import json, collections
d = json.load(open('go.sarif'))
c = collections.Counter()
for r in d.get('runs', []):
    for res in r.get('results', []):
        c[res.get('ruleId')] += 1
print(dict(c))
PY
```

**上表之外的规则**才是要处理的；表内的项已判定，别重复讨论。
**命中条数不是判据** —— 条数对不上，先看落点是不是表里那些。
