# CodeQL 告警基线（服务端）

## 为什么有这份基线

本仓的 CodeQL 结果**进不了 code scanning 告警**：私有仓 + 组织 `yi-nology` 是
free 计划 ⇒ 没有 GHAS 许可，上传 SARIF 必被拒（`Advanced Security must be enabled
for this repository to use code scanning.`）。所以 `.github/workflows/codeql.yml` 用
`upload: never`，把 SARIF 存成 **workflow artifact**（每周 + 每次 PR）。

⇒ 人工复核 artifact 时，下面这份清单就是「已知、且已判定」的项。
**判定依据是代码与上游契约，不是告警条数。**

## 清单

| 规则 | 落点 | 判定 | 依据 |
|---|---|---|---|
| `go/disabled-certificate-check` | `pkg/cluster/client.go`（token 导入分支） | **刻意保留** | 对齐上游 Java 的 `withUnsafeTrustMaterial()` + `withUnsafeHostnameVerifier()`（ClientBuilderUtils.java:90-96）⇒ 改成校验证书会偏离对打契约（自签 CA 集群导入会失败） |
| `go/unsafe-quoting` | 6 个文件 12 处：`pkg/response/render.go`、`pkg/middleware/contract.go`、`pkg/middleware/ratelimit.go`、`pkg/static/static.go`、`biz/service/cd.go`、`biz/service/cluster_cache2.go` | **假阳性** | 拼进 JSON 字面量的每个值都先过 `json.Marshal` 转义（`jsonString` / `mustJSON` / `jsonStr` / `nodeShellJSONString`）⇒ 无法 breakout；`cluster_cache2.go` 那两处是纯错误文案，不进 JSON 字面量 |
| `go/index-out-of-bounds` | `pkg/authz/k8sruntime.go`（2 处） | **假阳性** | 两处索引前都有段数守卫（`len(parts) <= 7` / `len(parts) < 9`）⇒ 越界读不可达；注释里记了守卫的来历（原版此处会抛 ArrayIndexOutOfBounds，2026-11-21 补的守卫） |
| `go/allocation-size-overflow` | `pkg/sysconf/oidc_cipher.go` | **已修** | 容量表达式改为上界 `len(data)+len(buf)`，不再依赖「`end-start ≤ len(data)`」这个前提 |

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
