# Changelog

> 本文件由 `scripts/gen-changelog.sh` 从 git tag + 提交信息自动生成，请勿手工编辑。
> 发布流程：`git tag vX.Y.Z && git push origin vX.Y.Z && ./scripts/gen-changelog.sh`。

## [v0.3.1] - 2026-12-06

### 修复

- embedlit 建议在跨包嵌入字段上不合法——改为写提升后的字段名 (e118c9d)
- 修 golangci-lint 门禁红——11 条（ineffassign / modernize / perfsprint / staticcheck / errorlint） (a0c65a6)
- 修 gofmt 门禁红——三个文件补新版 gofmt 注释排版 (2b3f7a0)

### 重构

- kuboard-go → kubuddy-service（仓名/二进制路径口径统一） (1360ec4)

### 文档

- 生成 v0.3.0 段 (44879ff)

### 杂项

- admin 口令不再写字面量，新增轮换脚本 (80c77cd)

### 其他

- Merge pull request #4 from yi-nology/fix/kubuddy-service-gofmt (e1c4e07)

## [v0.3.0] - 2026-12-06

### 文档

- 列内次序对齐 + 原版关系图不确定性统计（§5.25） (699997b)
- Service 锚点整列历史 RS + 撤回瞬态结论（§5.24） (46c7ac1)
- 关系图默认深度口径复刻（§5.23，默认 3 / 这五类 4 + 提示条） (9bef578)
- 关系图取数与深度语义复刻（§5.22，同 Pod 深度 2 由 19 收敛到 7） (707c688)
- 关系图布局与原版逐点比对（§5.21，更正 ELK 认知） (302708b)
- 更正 ELK 根因——布局可用，丢节点的是 flatten()（§5.20） (3c0217e)
- 关系图与 YAML 编辑器落地（§5.19） (5e3cd13)
- 详情页重构与三态视图落地、删除入口、资源图 URL 键名（§5.18） (522ab5a)
- 深测第二轮——交互面一致、详情页差异清单、资源图 URL 修复（§5.17） (ccddf20)
- 差异 D/E 根因复采与修复（§5.16，含线上验证） (89b2dee)
- 分支合并、发版部署、Java 路由对账与修复回归（§5.15） (f3063f0)
- 生成 v0.2.1 段 (924219c)

## [v0.2.1] - 2026-12-05

### 文档

- 生成 v0.2.0 段 (a13bfb3)

## [v0.2.0] - 2026-12-05

### 新增

- 补 container-transfer-probe 动作，对齐上游容器传输自检 (7b83b60)
- ConfigBranding 补 paletteId，对齐上游品牌响应键序 (0a5069c)
- 补 /k8s-ws/probe 探测端点 + ⑦ 台账 (2439e1d)
- 逐组收口 ISSUE-122 缺口（①②③④⑥）并修审计写入三处缺陷 (29e0fac)

### 修复

- 修 ISSUE-121 三类缺陷并补齐 helm values 判据 (937eb24)
- 容器文件上传改用 client-go remotecommand，并修审计按月落表 (24d9d60)
- oidc 密文容量取上界 —— 去掉可能为负的减法 (c00dba9)
- 路由清单探针改按域扫描 —— 原指向已删的单体路由文件，恒假红 (2c33e68)

### 重构

- 上游派生类型统一重命名为 Kubuddy (65f6c32)
- 内部命名从 kuboard 收敛到 kubuddy（取值与上游事实不动） (a055251)
- 域名别名注册的 HTTP 方法字面量换成 net/http 常量 (08c0590)

### 文档

- 152 页双端重采的逐页比对与分族差异清单（§5.14） (8a3de1b)
- 记录取数族对齐的实测与仍存差异（§5.13） (e89bdfa)
- 查清原版集群级资源默认 0 行的成因 (f0cfd8f)
- 记录线上已与 aab9aaa 逐字节对齐 (1224628)
- 范围（scope）交互逐条判定与本轮修复记录 (6d0b8be)
- --kb-* 度量子集已移植（表格三档/控件高度/空态），记明不移植配色与 .el-main 的理由 (7ed78d0)
- 门禁标签扫描只取 SFC 的 template 块 (0520ff1)
- 补三档行距实测与门禁误报修正 (58d1243)
- 更正视觉度量根因 —— EP 按需样式缺 form-item.css（已修）并记录基座对齐与待办 (51f080b)
- 记容器文件传输自检的取证、真机对拍与两处未对齐 (a90ca6f)
- 记资源全景图分组折叠的落点与判据 (8047c91)
- 记点选中触发整页重建的根因与三处修复 (cf3d63b)
- 取证接线依赖 HEAD 缺失符号，拆分提交不成立 (7c928bf)
- 43 换装后复测通过并记录实测口径 (414124c)
- 记 43 换装后 A 方案仍在线上及未复测项 (33ed0f6)
- elkjs lockfile 欠债清偿与前端提交范围落定 (8d95e55)
- 记资源全景图对齐上游 ELK 复合布局 (697b2c2)
- 43 admin 口令按指示重置为默认值并解锁 (9d1802b)
- 43 备份残留清理记录 (0413f89)
- 第三十一轮 43 部署与浏览器实测 (1c1b3fe)
- ISSUE-129 记为「先保持关闭」的用户决策 (b1bbcdc)
- 第二十九轮 —— ISSUE-127 两处入口落地（作用域绑定 / 节点选择） (5ae3966)
- 第二十八轮 —— ⑨ 密钥与账号入口落地与实测的 5 处缺陷 (9a1481a)
- ISSUE-125 记为「保持同构、不动后端」的用户决策 (fb96b90)
- 第二十七轮 —— ⑤ 通用资源页 7 条 cluster-cache 端点实现与 43 浏览器实测 (4def408)
- 43 部署记录补一行「登录口令」 (35100a5)
- 追记第二十六轮 —— OIDC 三条子链复勘 + 配置面收口 (36b78c9)
- 43 环境工作负载改名 kubuddy 后的口径同步 (b2261e1)
- 自称改 KuBuddy，并写清命名规则的第三条 (5b00a4c)
- 更正 CodeQL 基线里 allocation-size-overflow 的判定 (6f547fb)
- 补 CodeQL 告警基线 (8ab7f4f)
- 路径口径对齐 IDL 按域拆分 (8a4aa26)

### CI

- 把 golangci-lint 门禁真正立起来 (3831973)
- CodeQL 的 SARIF 输出目录钉进 workspace —— 否则 artifact 抓不到 (761c14a)
- CodeQL 改走 artifact —— code scanning 上传在本仓已不可用 (f68c2cb)

### 杂项

- 入库 10.44.56.106 纳管身份清单 (23e7b74)
- 把 15 个 .pyc 编译产物移出版本控制 (f552d85)

## [v0.1.2] - 2026-12-01

### 重构

- IDL 按域拆分 —— 删 namespace go kubuddy.model，拆成 14 个域级 IDL (af64dd5)

## [v0.1.1] - 2026-12-01

### 重构

- 对外版本面归 KuBuddy 产品版本，备份版本键改名 (6a387b9)

### 文档

- 站点地址随仓库改名切到 yi-nology.github.io/kubuddy/ (8e27e74)
- README 补三仓链接与官网入口 (9e9005a)

### CI

- 补 CI/Release/CodeQL 工作流 + Dockerfile + release-notes 脚本 (7db6741)

### 杂项

- public/ 移出版本控制（前端派生产物） (d3d162f)

## [v0.1.0] - 2026-12-01

### 新增

- 品牌文案改 KuBuddy + 存量库 branding 升级脚本 (082d836)
- Go 复刻版后端入库 + 修复 logstream 漏带集群凭据 (aefaa00)

### 修复

- 心跳/资源监控间隔改为调用方线程取样，消除 data race (2e02241)

### 重构

- 项目改名 KuBuddy，API 域名段双轨并存 (7d5086f)

### 文档

- README 改 KuBuddy 标题，说明命名与契约保留边界 (711125a)

### 测试

- E2E 连接配置统一走 helper，支持按库覆盖账号 (640eeca)
- E2E 套件入口预置 schema，修复全新库上的假红 (f763b21)
- 补 SSE handler 鉴权与鲁棒性单测 (c459b36)
- E2E 数据库端口改为环境变量可配，避免端口被占导致假红 (0d97ff6)

