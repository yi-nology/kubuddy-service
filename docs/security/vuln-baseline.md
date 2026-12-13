# 依赖漏洞基线与处置记录

扫描口径：`govulncheck`（**源码级 / 符号可达**判定），工具版本钉在 `go.mod` 的 tool 指令
`golang.org/x/vuln/cmd/govulncheck`（v1.10.0）⇒ 扫描器版本单一真相源在 go.mod。

- 门禁位置：`.github/workflows/ci.yml` 的 `Vuln Scan` job（`go tool govulncheck ./...`）
- 判定口径：**符号级可达**的漏洞判红；`import 了但调不到` 的只报不红
- 基线扫描时间：2026-12-13

## 存量漏洞清单

| CVE / GO 编号 | 模块 | 修复版本 | 本仓是否可达 | 处置 | 结论 |
|---|---|---|---|---|---|
| GO-2026-7051 | golang.org/x/net | v0.64.0 | **是** | 升级 x/net v0.63.0 → v0.64.0 | 已修复 |
| GO-2026-7052 | golang.org/x/net | v0.64.0 | **是** | 同上（同一模块同一升级） | 已修复 |

### 可达路径取证（为什么判定为「可达」而不是「import 了但用不到」）

两个漏洞的可达符号都是 `net/http` 的 IDNA 处理（`idna.Profile.ToASCII`），
本仓命中路径：

```
biz/service/helm.go:416  service.ToRESTConfig
  → http2.transportConfig.RoundTrip
    → idna.Profile.ToASCII
```

即：**出站访问 K8s apiserver / Helm registry 的那条链上会走到 IDNA 解析**，
对含非 ASCII 主机名的目标存在 CPU 消耗放大的面 ⇒ 判「可达」，不豁免。

## 豁免记录

**0 条。** 本仓不对任何可达漏洞做豁免 —— 豁免只允许加在「确认不可达」或
「上游未修且无 workaround」的条目上，且必须写明 CVE 号与处置结论。

## 复扫结果

- 升级后本地复扫：`go tool govulncheck ./...` ⇒ **No vulnerabilities found**（0 可达漏洞）
- CI 侧同名 job 每次 PR / push 复扫 ⇒ 上游新披露的可达漏洞会直接判红

## 与依赖版本门禁的关系

- `scripts/check-dep-versions.sh`（**判红**）：`go.mod` ⇄ `tools/oekit-versions.lock` 必须逐条一致
  ⇒ 上游修复进了 go.mod 却没有进「采用组合」时会被抓住。
- `scripts/check-dep-latest.sh`（**只报不红**）：与站点 `versions.json` 的 latest 对比，
  报「落后几拍」—— 采纳哪一版是人工决策（跨 BREAKING 版本要过对拍回归）。

## 已知未覆盖项（如实记录，不当已验）

- **819 例黄金对拍未在本仓闭环**：本仓无对拍执行器（对拍在外部环境跑），
  依赖升级后的对拍回归由外部批次负责 ⇒ 本仓只能证明编译、单测、路由 golden 门禁全绿。
- `govulncheck` 只覆盖 Go 依赖；容器基础镜像、Actions 第三方 action 的漏洞面
  不在此工具范围内（依赖扫描面见 issue #22 的后续项）。
