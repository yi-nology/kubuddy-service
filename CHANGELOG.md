# Changelog

> 本文件由 `scripts/gen-changelog.sh` 从 git tag + 提交信息自动生成，请勿手工编辑。
> 发布流程：`git tag vX.Y.Z && git push origin vX.Y.Z && ./scripts/gen-changelog.sh`。

## [v0.5.4] - 2026-12-26

### 修复

- Bash 3.2 下变量紧跟全角标点改用花括号（#141） (85812db)

### 其他

- Merge pull request #142 from yi-nology/fix/kubuddy-service-141 (4c6865b)
- Merge pull request #140 from yi-nology/chore/release-v0.5.3 (f815f0b)

## [v0.5.3] - 2026-12-25

### 新增

- 资源树按选择器归属 Service (4424d2b)
- 观察凭据按 targets 放行资源树查询（#135） (aa396da)

### 修复

- Name 过滤下沉到服务层，先收敛再套 1000 条上限 (4569363)
- 资源树按请求页窗口分页，保持 ListK8sObjects 契约 (d86f1f4)
- Pod 资源树按每 Deployment 100 个封顶（#135） (66137b3)

### 杂项

- oekit 升级到站点 latest，kitexotel 弃用接口迁移 (b0690dc)
- bump docker/build-push-action from 6 to 7 (3d5d6bb)
- bump docker/setup-buildx-action from 3 to 4 (18c2209)
- bump actions/setup-go from 5 to 7 (ab91cdf)

### 其他

- Merge pull request #139 from yi-nology/feat/observer-services (e8985f7)
- Merge pull request #137 from yi-nology/fix/observer-pod-cap (3eaa555)
- Merge pull request #136 from yi-nology/feat/oekit-latest-observer-tree (6f065ed)
- Merge pull request #81 from yi-nology/dependabot/github_actions/docker/build-push-action-7 (75f905d)
- Merge pull request #80 from yi-nology/dependabot/github_actions/docker/setup-buildx-action-4 (065dd7a)
- Merge pull request #79 from yi-nology/dependabot/github_actions/actions/setup-go-7 (c991020)
- Merge pull request #134 from yi-nology/chore/release-v0.5.2 (abf19ff)

## [v0.5.2] - 2026-12-25

### 修复

- 修复审计 P2 批（同步时间/退避/归档/广播/重启取消/健康关停）（#89 #90 #91 #92 #93 #94 #96） (7a44727)
- 修复 PG DSN 转义/Redact/sslmode、DB 隔离级别与 Nacos 方言重算（#88 #95 #98） (bd6b640)
- 备份导入导出记账与字段补全、OIDC 登出存量行回退、回滚错误局部化 (7f99374)
- /k8s-api watch/follow 走流式加 600s 上限，Helm 集群读绑 ctx (b93dc56)
- 19095 关停优雅关闭在飞长流/WS，补 WS 帧上限与日志流写超时 (f676ab8)
- 配置注释与文档纠偏（死配置/布尔口径/swagger 行为/路由数） (30458a9)
- 修复部署/CI 审计 P2 批（镜像发布、非 root 模板、沙箱密封、脚本修正） (ac5459b)

### 其他

- Merge pull request #133 from yi-nology/fix/audit-p2-b-0711 (50c3761)
- Merge pull request #132 from yi-nology/fix/audit-p2-c-0711 (3dc4999)
- Merge pull request #131 from yi-nology/fix/audit-p2-a-0711 (6736a3a)
- Merge pull request #130 from yi-nology/chore/release-v0.5.1 (35cc46d)

## [v0.5.1] - 2026-12-25

### 修复

- 同步 main.go 模板，补齐出站响应头超时与 Helm 刷新 worker 装配 (22ac308)
- 清理两处 lint（未使用 jdbcOnlyParams / 测试响应体关闭） (94b33fb)
- 修复审计 P1 批二（同步超时/审计/Helm 刷新/RPC 鉴权/19095 会话闸/备份导入） (9c9c8db)
- 修复审计 P1 批一（openGauss/DSN/熔断/plan 工具/自动续跑闸） (63214dc)

### 文档

- 记录 ISSUE-198 审计会话视图用户 ID 双下拉 (01e912e)
- 记录 ISSUE-197 审计事件页视觉规格对齐 (3a38a3c)
- 记录 ISSUE-196 个人中心视觉规格对齐 (ac6d5e8)

## [v0.5.0] - 2026-12-24

### 新增

- 支持多服务独立的 Deployment 观察授权与凭据轮换 (7939bcf)

### 修复

- strPtr 改用 new(v)，消除 modernize lint（main CI 红） (f23d689)
- 多受众 azp 校验、背通道登出按 subject 查询、访问日志开关按请求读取（R9） (9fc7571)
- 对齐 Zeus 对接标准——续期/登出撤销/发现校验/身份绑定加固 (3de4da6)

### 重构

- 删除剩余兼容逻辑（补列迁移替代缺列兜底/旧列回退/回填/改名） (8159663)
- 删除零引用死函数（R8） (a8779af)
- 用 oekit/pkg 替换手写辅助（stringx.FirstN / ptrx.Of / slices.Contains）（R7） (e8f727b)
- 删除审计 cluster 点分兼容、webhook ISO 时间兼容与 uksec 数字强转（R6） (9a5ec2b)
- 删除 OIDC v1 回退密钥 / MCP evict name 兜底 / SSE lastSeq 兜底（R5） (9620f39)
- 删除旧库列缺失回退与旧 MCP 键 TTL 迁移等兼容逻辑（R4） (7d6cc74)
- 清理 OIDC 兼容逻辑并落库 idp_sid（R3） (333ad8c)
- 删除 Spring 松散绑定兼容，YAML 标量改用原生严格类型（R2） (9b97ae7)
- 删除配置层旧键/旧环境变量与旧路径兼容（R1） (e4a81f1)

### 文档

- [升级前检查配置、数据库与认证变更](https://github.com/yi-nology/kubuddy-service/blob/v0.5.0/docs/upgrade-v0.5.0.md) (ebc102b)
- 记录 ISSUE-195 平台健康诊断页视觉规格对齐 (fb16237)

### 测试

- 会话行夹具同步落库 idp_sub/idp_sid（R4 补） (88ba6f6)
- 修正严格标量用例——yaml.v3 原生接受整值浮点（R2 补） (2f499b6)

### 其他

- Merge pull request #82 from yi-nology/fix/ci-lint-menu-strptr (05eea69)

## [v0.3.19] - 2026-12-23

### 新增

- 新增 headless Service kubuddy-metrics（Prometheus 每 Pod 直抓 19095/metrics） (5e94b4a)
- 提供限定集群与目标的 Deployment 缓存和运行镜像核对 (23e4484)

### 修复

- 避免 ARM64 发布产物带上 +dirty (5ae11fd)

### 重构

- 统一配置到 etc/config.yaml，env 解析收敛到 pkg/config (79c264f)

### 测试

- 修 TestFullYAMLSchemaMapsAllSections 在 CI TZ=Asia/Shanghai 下的假失败 (0efc67b)

## [v0.3.18] - 2026-12-23

### 修复

- 防止集群同步误归档并修复多副本租约与会话共享 (42e6e73)
- 修 HPA 1↔2 抖动（scaleUp 稳定窗 120s）+ 镜像版部署模板对齐现网运维面 (07b8deb)
- 二进制发布构建补充 oekit/core/version 注入（对齐 Dockerfile） (1a4c00e)

## [v0.3.17] - 2026-12-22

### 新增

- 接入平台 Nacos/NNS（HTTP+RPC 分名注册）+ fuxi 侧最小放行 NetworkPolicy (0c887e5)
- 滚动更新探针/策略 + HPA/PDB + Redis 多副本（SSE 通道 + MCP 会话共享） (e5a375d)
- 封装服务间对接 Go SDK（REST / MCP / RPC + 19095 运维查询面） (1043328)
- 按原版 AdminDefaultPasswordInitializer 实现 KUBOARD_ADMIN_DEFAULT_PASSWORD 启动初始密码（ISSUE-183） (ca52f4f)

### 修复

- Kitex 监听端口接入 cfg.RPCPort（此前漏传，实际监听默认 8888 而非 9091） (f3665c9)
- 升级 jsonparser v1.1.1 → v1.1.2（修复 GHSA-6g7g-w4f8-9c9x 高危 DoS） (7c3c28e)
- 模板同步 StartAdminDefaultPasswordHook 调用 (f86ad61)
- admin_default_password_test 消除 intrange/perfsprint lint (7808000)
- #741 healthValue=2 滚动进行中 + 异常分组排序（ISSUE-179） (fda1f8d)
- search 元数据/排序/resources 规范键对齐原版（ISSUE-177）+ 台账第十轮 (b8d8835)
- ISSUE-095/097 复验收口——修 user-group/group-role null 体与 reset-mfa 空体边界；台账结单 (d4dd37b)
- ISSUE-131 补齐 cluster/namespace 作用域 403 新文案 + 重采 token/garbage 531 例并刷新 819 金本 (cee9c28)
- ISSUE-170 收敛为「全量=List 形态、增量=watch 形态」；撤回同 rv 沿用/有行即 watch 的两次过度修正（实测 260 里 8 处错序 → 3 处瞬态） (292bd62)
- ISSUE-170 拆开 watchStyle 与 keepOnSameRV 两个开关：首次 List 形态，之后变更对象 watch 形态，同 rv 沿用已存内容 (6553bbe)
- ISSUE-170 全量同步同 rv 沿用已存内容；首次之后的新增/变更对象按 watch 形态写 (5148818)
- ISSUE-170 全量同步不再用 List 序覆盖增量同步写入的 watch 键序（同 rv 且已存内容==watch 形态则沿用） (9640740)
- 主干 CI modernize 两处 slices.Contains 收敛 (7167245)
- ISSUE-170 增量同步走 watch 形态键序（apiVersion/kind 在前） (1173fda)
- ISSUE-170 键序改为真实 Java HashMap 迭代序（桶内插入序）; metadata 无 managedFields 保原序 (7e67665)
- 缓存对象保序 + 去 managedFields/null（ISSUE-166） (58768f3)
- 集群缓存对象落库保 apiserver 嵌套字段序、去 managedFields 与 null（ISSUE-166） (dc0c0d1)
- 授权目录 cluster/namespace 作用域按集群 discovery 动态生成 (59ea49b)
- 详情响应不输出 chart 三键对齐原版 (a57fb75)
- 列表 updated 采用 helm list CLI 时间格式对齐原版 (904952f)
- 权限缓存驱逐列名映射修复 + 后端 N+1 批量化（ISSUE-159） (62b33ac)
- 集群同步对象按 (k8s_uid, cluster_id) 隔离 (7bd1391)
- 集群同步最近成功时间指标落值 + app_build_info 构建元信息注入（ISSUE-153/156） (f21a033)
- 受限集群 401/403 同步日志降级并按轮汇总（ISSUE-155） (f00af32)
- DDL 咨询锁键加入目标库维度（ISSUE-101） (61e8fe0)
- updateUser 校验分组改回 Default 单组（ISSUE-121 第 3 项） (5190932)

### 性能

- 全量同步页内并行、保序 JSON 直接解析与静态配置表 (95e7931)
- 路由匹配前缀树、待办短路与行数快照缓存 (063f928)
- 序列化共享写出器、增量轻量解码与探活并发 (d2442c7)
- 增量同步去大字段回读、发现/Helm 并行与搜索额度跳过 (01fa0e1)
- 同步批量 upsert、搜索聚合合一与热路径查询收敛 (adab4f6)
- 授权目录 discovery 按 group 保序有界并发（ISSUE-162） (efb5d2f)
- 存量月表缺列兜底按表缓存 omission，避免每次写入双重往返与刷 WARN（ISSUE-154） (39b8760)

### 重构

- SDK 迁至独立仓库 yi-nology/kubuddy-sdk (08a311d)

### 文档

- 指向多语言布局与 go/v0.2.0 模块路径 (eb19c16)
- ISSUE-194 主题设置抽屉暗色对齐（第二十五轮） (4b83dec)
- ISSUE-193 全局搜索弹窗暗色主题对齐（第二十四轮） (60287dd)
- ISSUE-192 列表页链接按钮配色与字重对齐（第二十三轮） (19338b7)
- ISSUE-191 顶栏按钮图标/悬停/暗色配色对齐（第二十二轮） (93bb633)
- ISSUE-190 暗色侧栏/折叠态对齐（第二十一轮） (cee973c)
- ISSUE-189 侧栏悬停与子列表间距对齐（第二十轮） (9fb5608)
- ISSUE-188 侧栏子菜单展开箭头与标题省略对齐（第十九轮） (b4ff91b)
- ISSUE-187 CRD 分组行去掉默认列表图标（第十八轮） (d05635c)
- ISSUE-186 侧栏菜单 Element Plus 图标形状对齐（第十七轮） (5205906)
- ISSUE-185 残留——StatefulSet 版本详情抽屉（420px）+ 右栏版本过滤提示条已补（第十六轮） (cc2f547)
- ISSUE-185 发布版本面板三态分栏已修（第十五轮）+ 3 条残留 open (3a3f97b)
- ISSUE-185 发布版本面板三态分栏规格（open）+ × 删事件原版为空壳 (4f09939)
- ISSUE-184 全局 HTTP 错误提示层已修（第十四轮） (8649e0e)
- 第十三轮补记 全局 HTTP 错误提示层原版规格（uv/ra/DB/zxe 逐字）+ 500 对拍 + 收尾状态 (37df04e)
- ISSUE-183 admin 初始口令接原版环境变量 + #746 查清（调整镜像版本页已对齐）+ 订正第十一轮两处误记 (639f26e)
- ISSUE-182 发布版本内嵌事件区接真数据 + popper 复测与线上产物不一致记档 (ef35966)
- ISSUE-181 全局 popper 圆角/边框/box-sizing 对齐 (0131626)
- ISSUE-179 线上复验结果与全局弹层主题差异记档 (6eada6a)
- ISSUE-180 侧栏视觉对齐（菜单项/子项/品牌区/动态主色） (5f58796)
- ISSUE-178 顶栏收尾（菜单顺序/资源全景图分组/搜索引导浮层） (a23faae)
- 第十轮 补线上双侧复验证据（登录内联逐字段一致 / 403 required 逐字一致 / 受限集群 K8s Status 403 分支已对齐）+ 干净 HEAD 部署说明 (7416ed6)
- 第十轮 以 v4.3.7.3 为基线双侧 A/B（403 required 提示 + 登录失败分级内联）+ 其余变更巡检 (c3d5430)
- 第九轮 列表页筛选/分页写地址栏对齐 + 其余列表页巡检 (81dfbca)
- 第八轮 抽屉/确认框安全对拍 + 列表页交互往返 + 遗留三项重新取证 (033232e)
- 第七轮 权限三页表格对齐 + 列表/设置/深色/视口对拍（两库不同结论、非缺陷项、未做项） (0370e6c)
- 登录页外壳（架构全景/工具条/深色/断点）A/B 对齐记录 + 资源全景图组框标题对齐 (b1cefbc)
- 资源全景图节点文字前缀修复 + ISSUE-109 复核结单 + 剩余 open 项逐条核实 (0883d8a)
- ISSUE-175 第四轮收口（折线图 canvas 重绘 + 节点清空节点排空流程） (269028f)
- ISSUE-175 第三轮收口（Node 五块/STS 版本视图卡/DS pods-root/Job·CronJob·Ingress 详情） (1b596f4)
- ISSUE-175 收口（页签栏移位/Pod 容器卡片/发布版本事件区/ConfigMap-Secret 条目区 + 8 类资源双侧抽样） (d674e0a)
- ISSUE-175 资源详情页剩余差异（发布版本/状态条件/自造按钮块）部分收口 (4bb58bf)
- ISSUE-174 Service 详情页三块（概览/端口/后端地址）已修 (a05f895)
- 多视口与响应式布局基线对齐记录（ISSUE-173） (a6fd384)
- 深色主题对齐记录（ISSUE-172） (9982c6a)
- 顶部主题设置抽屉对齐记录（ISSUE-171） (4264cca)
- 详情页 objectYaml 与节点悬停提示对齐记录 (bc33eac)
- ISSUE-102 记档不改（原版 23 vs 复刻 32 CRD 子项）+ ISSUE-142 环境侧复核仍 401 (e1a576b)
- ISSUE-096 首页双侧复验通过并结单 (5195c46)
- ISSUE-170 复验记录（260 对象键序 0 差异 + 4 组复制文本逐字节相同）并结单 (0b2f42c)
- ISSUE-169 结单——命名空间筛选已下推 cluster-cache，43 双侧节点数/kinds 一致 (d65df06)
- ISSUE-170 键序=真实 Java HashMap 迭代序（含 List/watch 两形态）；ISSUE-168 复核通过改 ✅；ISSUE-166 注明被 170 修正 (79a289c)
- ISSUE-168/169 日期订正为 2026-12-16 (5eba6ac)
- ISSUE-168 复制 YAML 剩余类型抽样（Deployment/Ingress/Secret 逐字节一致）+ ISSUE-169 命名空间筛选未下推（集群级对象被画进图） (2c1dec8)
- ISSUE-167 结单——抽屉「复制」YAML 文本对齐原版（js-yaml 默认 dump，双侧逐字节一致） (0baeb96)
- ISSUE-165 订正——原版 writeText 被拒时弹「复制失败，请手动选择文本」（已实测 /tmp/copy6b_orig.json） (4d02e8b)
- ISSUE-163/164 结单、新增 ISSUE-165（复制按钮）/ ISSUE-166（嵌套字段序） (d88eb30)
- 资源全景图两条记档让位改号（YAML 键序 162→163、适应屏幕缩放 163→164） (14c68f3)
- ISSUE-163 资源全景图自动适应屏幕缩放比原版小约 2%（43 双侧实测记档） (6aa2d3b)
- ISSUE-162 资源全景图抽屉 YAML 页签键序差异（43 双侧实拍记档） (892ee51)
- 登记 ISSUE-162 discovery 并发优化与 43 部署记录 (ed876e3)
- 补 ISSUE-099 部署后契约与变体验证记录 (c39d925)
- ISSUE-069 时区选择器对齐修复与 43 实测记录 (0e793ca)
- ISSUE-099 授权目录动态 discovery 修复与 43 实测记录 (a69f6af)
- 补采集器节点页工具栏指标口径修复与归零复测记录 (3434588)
- 补 13 页语义对拍复测（ISSUE-160/161 修复后无回归） (c628cc8)
- 补齐 ISSUE-161 详情 chart 三键差异与复测记录 (4c253e4)
- 登记 ISSUE-161 与 Helm 列表非空态对拍记录 (c7a3eb9)
- ISSUE-159 缓存驱逐 43 活体实测 + 新增权威缓存驱逐探针 (88926da)
- 登记 ISSUE-160 与第三轮部署复测报告 (8305ca9)
- 补三页复跑复核（分组路由 404 与等价页对拍） (c78ab28)
- 补齐第二轮最终部署指纹与复测记录 (f01c495)
- 登记 ISSUE-157/158 与第二轮 43 部署对拍修复报告 (8cf253f)
- 登记 ISSUE-153~156、关闭 ISSUE-101，补 2026-12-15 43 部署与迭代报告 (e235fbd)

### 测试

- 合并两处完全相同的 seed 授权辅助 (57cb8e4)
- 失败路径驱逐断言 + 测试 lint 修正（intrange/errcheck） (15f0857)

### 杂项

- 去掉 k8s/kustomize 兼容 hold，强制升级 k8s v0.38.0（接入 helm fork 补丁） (7fda5ce)
- 升级 oekit 矩阵与 k8s v0.37.4 补丁线并同步版本锁 (227b162)
- 三方依赖全量升级到最新（2026-12-20） (cba4fd0)
- HEAL-TEMP 全量同步统一重写为 List 形态键序（修复 106d6ef 造成的批量错序，下一步换成精确规则） (783201e)

### 其他

- Merge pull request #78 from yi-nology/chore/deps-force-latest-20261220 (9fbc550)
- Merge pull request #76 from yi-nology/chore/deps-latest-20261220 (990798a)
- Merge pull request #75 from yi-nology/fix/kubuddy-service-jsonparser-1219 (296aae9)
- Merge pull request #74 from yi-nology/fix/kubuddy-service-ci-lint-1219 (f9c8daf)
- Merge pull request #73 from yi-nology/fix/kubuddy-service-ci-lint (13608c6)
- Merge pull request #72 from yi-nology/release/v0.3.16 (dfaf377)

### 其他

- 修正 obs 指标测试 modernize 告警 (bf14d07)

## [v0.3.16] - 2026-12-15

### 新增

- 指标与链路面接入平台可观测口径（#17） (98e1d72)

### 其他

- Merge pull request #71 from yi-nology/feat/kubuddy-service-17-observability (47532d3)
- Merge pull request #70 from yi-nology/release/v0.3.15 (6896b48)

## [v0.3.15] - 2026-12-15

### 新增

- 基础设施配置接入 Nacos 配置中心（#16） (c525120)

### 其他

- Merge pull request #69 from yi-nology/feat/kubuddy-service-16-nacos-config (ec0417f)
- Merge pull request #68 from yi-nology/release/v0.3.14 (fbe1699)

## [v0.3.14] - 2026-12-15

### 新增

- 出站 apiserver 熔断 + 安全重试 + trace 透传 + 连接池可配（#30） (d56c6ed)

### 其他

- Merge pull request #67 from yi-nology/feat/kubuddy-service-30-outbound-resilience (3186221)
- Merge pull request #66 from yi-nology/release/v0.3.13 (0f33314)

## [v0.3.13] - 2026-12-15

### 新增

- Kitex 对内 RPC 面 + NNS 分名注册 + rpcx 客户端包（#14 / #29） (0dcaeaa)

### 其他

- Merge pull request #65 from yi-nology/feat/kubuddy-service-14-rpc-face (648e9a2)
- Merge pull request #64 from yi-nology/release/v0.3.12 (d665998)

## [v0.3.12] - 2026-12-15

### 新增

- 接入 oekit bootstrap/nacos 服务注册与发现（issue #15） (d9fea02)

### 其他

- Merge pull request #63 from yi-nology/feat/kubuddy-service-15-nacos-registration (40444df)
- Merge pull request #62 from yi-nology/release/v0.3.11 (e3470a0)

## [v0.3.11] - 2026-12-15

### 新增

- 机器可读工具清单 —— 与 tools/list 逐字段同源 + CI 门禁（issue #26） (6691054)

### 其他

- Merge pull request #61 from yi-nology/feat/kubuddy-service-26-mcp-manifest (ffa46e7)
- Merge pull request #60 from yi-nology/release/v0.3.10 (d82d439)

## [v0.3.10] - 2026-12-15

### 新增

- 审计对外查询接口 + 分表生命周期声明 + 跨月唯一事件 ID —— issue #27 (086ddcc)

### 其他

- Merge pull request #59 from yi-nology/feat/kubuddy-service-27-audit-query (c0890e1)
- Merge pull request #58 from yi-nology/release/v0.3.9 (5383f53)

## [v0.3.9] - 2026-12-15

### 新增

- 变更计划事件补单调序号与断点续传，断连窗口不再静默丢事件 (16bf903)
- 集群载荷面补齐 degradedInfo / failureInfo / importFailureInfo / progress* (6131800)

### 修复

- 修复部署脚本失效——重建 05-seed.yaml、CTX 改直连、换装判据统一到 swap-lib (d349248)

### 文档

- ISSUE-144/145 转已修 —— 根因定位 + 实测证据 (cbaa8ba)
- 提 ISSUE-142..145（43 环境验证遗留）+ 补登 ISSUE-135..138 索引行 (967773a)
- 订正 7.2 的复测口径 —— 受限集群 403 取决于其健康状态 (13073e5)

### 其他

- Merge pull request #57 from yi-nology/feat/kubuddy-service-28-sse-resume (7d436d7)

## [v0.3.8] - 2026-12-14

### 修复

- 部署清单对齐 kuboard-app-v3 实况 + 修 tmpl accessMode 字段 bug (9900b50)
- 现网部署清单对齐实况——删 seed 探针、PVC 名对齐现役卷、镜像形态标注 (#51) (af4b4a9)

### 性能

- node-summary 死缓存复活 + export 候选内容分批取（内存有界） (d296d3b)

### 文档

- 补 43 环境全量页面功能回归报告（2026-12-14） (0ed672d)
- 补 §9 —— r16 批四处真差异闭环 + 冻结口径定向复采证据 (#54) (73e67e9)
- §5 计数统一到 r15 一套 —— 作废 r14 旧构建计数 + 记录 rpi5-022 宕机致复刻侧不可达 (5c1b85c)
- 补 §3.19 导出 CSV 实际内容验证 —— 抓到真缺陷（非专属资源导出 400） (e255723)
- 补 §9 —— r16 批四处真差异闭环 + 冻结口径定向复采证据 (8b106dc)
- §8.2 按冻结口径重跑全量复采（r15）—— 本批 6 项在口径下逐页收口 (#52) (a2e1955)
- §8.2 按冻结口径重跑全量复采（r15）—— 本批 6 项在口径下逐页收口 (c7a0cf6)
- 补 §3.18 非专属资源导出列按原版口径推导（现网双侧逐项一致） (7d1eb8c)

### 杂项

- bump github.com/glebarez/go-sqlite from 1.22.0 to 1.23.0 (7313d25)
- bump github.com/redis/go-redis/v9 from 9.23.0 to 9.24.1 (bc38d57)
- bump actions/checkout from 6 to 7 (99ea57c)
- bump the golang-x group across 1 directory with 2 updates (bebe448)
- bump k8s.io/client-go from 0.37.2 to 0.37.4 (633407f)
- bump actions/upload-artifact from 4 to 7 (943db21)
- bump alpine from 3.20 to 3.25 (42a24e1)
- bump docker/login-action from 3 to 4 (c444377)
- bump actions/attest-build-provenance from 2 to 4 (11c5b8d)
- bump github/codeql-action from 3 to 4 (b331752)

### 其他

- Merge pull request #56 from yi-nology/fix/deploy-v3-align-2026-12-14 (9f61bca)
- Merge pull request #55 from yi-nology/perf/oekit-round2-2026-12-14 (88343ea)
- Merge remote-tracking branch 'origin/main' (1acdc8e)
- Merge remote-tracking branch 'origin/docs/kb-caliber-r15-2026-12-14' into docs/kb-caliber-unify-2026-12-14 (2b6bfff)
- Merge pull request #50 from yi-nology/dependabot/github_actions/actions/checkout-7 (f7854f6)
- Merge branch 'main' of github.com:yi-nology/kubuddy-service (f229b61)
- Merge pull request #47 from yi-nology/dependabot/go_modules/github.com/redis/go-redis/v9-9.24.1 (c0f3727)
- Merge pull request #40 from yi-nology/dependabot/go_modules/github.com/glebarez/go-sqlite-1.23.0 (e62027f)
- Merge branch 'main' into dependabot/github_actions/actions/checkout-7 (e151016)
- Merge pull request #38 from yi-nology/dependabot/go_modules/k8s.io/client-go-0.37.4 (5b857e6)
- Merge pull request #37 from yi-nology/dependabot/go_modules/golang-x-267ce51a03 (6137ce4)
- Merge pull request #36 from yi-nology/dependabot/github_actions/actions/upload-artifact-7 (81075dd)
- Merge pull request #35 from yi-nology/dependabot/docker/alpine-3.25 (96911c7)
- Merge pull request #34 from yi-nology/dependabot/github_actions/docker/login-action-4 (c60bf23)
- Merge pull request #33 from yi-nology/dependabot/github_actions/actions/attest-build-provenance-4 (56f067c)
- Merge pull request #32 from yi-nology/dependabot/github_actions/github/codeql-action-4 (74c00e5)

## [v0.3.7] - 2026-12-14

### 性能

- 用 oekit 缓存原语收口热路径 + 修 kindMap 清扫误删正命中的缺陷 (#41) (0955a0f)

### 其他

- Merge pull request #49 from yi-nology/release/v0.3.6 (ad81a7e)

## [v0.3.6] - 2026-12-14

### 修复

- 分表存在性探测按方言分流 —— PG/openGauss 上审计面不再恒空 (67b7bce)
- 发版产物的 commit 取实际检出 HEAD，不再用 github.sha（provenance 记错提交） (14db65c)
- 发布资产清单去重 + 交付验收 fail-closed（v0.3.5 发版踩坑） (94a2b59)

### 其他

- Merge pull request #48 from yi-nology/fix/kubuddy-service-44-audit-pg-exists (a1f0a7f)
- Merge pull request #46 from yi-nology/fix/release-build-commit (b553d63)
- Merge pull request #45 from yi-nology/fix/release-asset-duplicate (a86bd98)

## [v0.3.5] - 2026-12-14

### 修复

- 列表排序追加唯一 tiebreaker + 声明平台侧增量拉取语义（kubuddy#25） (a969fc2)

### 文档

- 补 §3.17 现网全量 86 页对拍 + CSV 导出入口对齐；并更正 §3.14 的错误结论 (99d74e3)

### 其他

- Merge pull request #43 from yi-nology/fix/paging-tiebreaker (e5d0eaa)

## [v0.3.4] - 2026-12-14

### 修复

- 导入/更新集群的构造阶段失败透传真实根因并回 400（原版 KuboardException.BAD_REQUEST）—— kubuddy#10 (#31) (7b04970)

## [v0.3.3] - 2026-12-14

### 新增

- 容器镜像发布面 —— tag↔image 一一对应 + 清单按发布渲染 (36e49b7)

### 修复

- dispatch 发版按输入的 tag 检出——tag/HEAD 守卫才能成立 (c78c8cc)
- 修 release.yml 的 env 展开缺陷——发版构建不再红 (f0c74cb)

### 文档

- 镜像构建已本机实跑验证，更新已知限制口径 (04e1a88)
- 补 §3.16 分支合并 + 部署 + 自适应列现网复验（9/9 一致） (b54c337)

### 其他

- Merge pull request #24 from yi-nology/feat/deps-oekit-align (ea34c3b)
- Merge pull request #23 from yi-nology/fix/release-dispatch-checkout-tag (def60fb)
- Merge branch 'main' of github.com:yi-nology/kubuddy-service (8da7f3e)
- Merge pull request #19 from yi-nology/fix/release-workflow-env-expansion (f14630a)

### 其他

- oekit 依赖对齐团队采用组合 + 版本矩阵门禁 + 依赖漏洞扫描门禁 (f6823e1)

## [v0.3.2] - 2026-12-13

### 新增

- 19095 /readyz 依赖就绪判定 + 部署清单接线两个探针 (459a84d)
- REST 只读面接入 <AK>.<SK> 机器凭据（显式开关，默认关闭） (e50d499)
- 用户列表支持 accessState 参数（对齐原版「仅看不可用」） (7f048e2)
- 导出 CSV 支持「已选 N 项 / 当前页 N 行」两档（服务端切片） (1613008)
- 用户可见品牌统一为 KuBuddy + 6.5.15 对齐报告 (447ca1d)
- 系统配置默认值幂等回填 —— 存量行补齐 32 个缺失键 (aa4fe4a)
- 文档内 tag 改为原版 Controller 名 —— 34 个 tag 集合/描述/顺序全一致 (bf2e7b0)
- 操作与组件元信息对齐 —— operationId/summary/deprecated/500/securitySchemes (a322548)
- 文案与校验约束对齐 —— description/example/enum/参数说明全部一致 (bfc3061)
- extra-dtos 兜底数据源 —— 补回反编译缺失的 3 个 DTO (cacc56f)
- Swagger 接上 DTO 模型 —— components.schemas 261 个、路径与原版 138/138 (988c352)
- OpenAPI 补齐参数类型、必填性、请求体与响应信封 (7bf8a0a)
- Swagger/OpenAPI 端点 —— 对齐原版 springdoc（/swagger-ui + /v3/api-docs） (4efaa93)
- 列表服务端排序（cluster-cache / users / group / cluster / license / audit） (fcb0634)
- /users 补发 accessState / accessStateDetail，对齐原版状态列 (b75e346)
- 访问日志 + MCP 审计脱敏 + webhook 禁用判定等（整合工作区遗留改动） (b20e75c)
- ConfigCache.systemConfig 接到 sysconf 读缓存 (fbe25dc)
- 读缓存加写后过期/容量（对齐 @Cacheable("SystemConfig")） (df9697b)
- ConfigCache 接成运行期参数——权威缓存与菜单缓存按库值重建 (c00aa81)

### 修复

- readiness 的 DB 分支改 tagged switch（staticcheck QF1002） (13c8242)
- 导入路径构造阶段错误透传真实根因——不再吞成 /version I/O 错误（#10） (8da969b)
- CSV 尾部字节对齐原版 —— 前端拼的两档不帶尾部 CRLF (be9c216)
- 修 golangci-lint 门禁 —— modernize 与 unused (9ed2e1d)
- 诊断 syncTasks 补 degraded / k8sResourceVersion 等上游字段 (bf8eae0)
- k8s-home 工具链补部署期口令注入 + 记录口令轮换步骤 (4105692)
- 发布链路硬化 —— tag 不可伪造/不可覆盖、产物带 commit、交付失败即停、验收比指纹 (eba83ed)
- 更正 minLength 来源 —— 按值对齐 21/21，并修描述转义 (74818a4)
- MCP 能力对齐 v4.3.7.1 —— 组版本发现 / list_k8s 选择器 / core 组 RBAC / prometheus 与 diagnose 契约 (2e1ad48)
- @Operation/@ApiResponses 提取修复 —— 操作元信息 100% 对齐 (25e42a4)
- 深度对齐 —— 操作/字段/schema 三层与原版零差异 (81f873c)
- 全限定注解 + @Schema(anyOf) 解析 —— schemas 与原版 284/284 (85af78e)
- 生成器剥 ResponseEntity 包装 —— 补回 helm/node-shell 的 10 个 DTO (b0b942f)
- MCP 写路径对齐 v4.3.7.1，apply/patch/scale/evict/批量删除实跑通过 (a48aded)
- OpenAPI 只收 /api/ 标准方法路由（SPA 兜底 /*path 与 any 方法会让 Swagger UI 解析失败） (d3c1c46)
- 日志流透传 container 参数，修多容器 Pod 日志页只会 400 (e16568c)
- 直连列表的 apiserver 403 不再被改写成 410「列表已过期」 (99bbac6)
- 仓库清单与索引缓存改到 HELM_STATE_DIR（默认仍 /tmp） (3dd4598)
- 登录端点 body 绑定口径对齐原版 v4.3.7.1（43 集群对拍批次） (7a8dcf1)
- 修掉 golangci-lint 5 条 —— intrange 2 + modernize/waitgroupgo 3 (92c9943)

### 性能

- 配置对象级缓存——Load* 不再每请求重解码 (20f34bc)

### 重构

- 读缓存改由 oekit/pkg/cache 承接（删掉手写世代闸） (00a4d55)
- 应用配置装载迁到 oekit/core/config（LoadFile + env 标签 + ApplyEnvOverlay） (33fa468)
- 系统配置装载收敛到 oekit/core/config 管线，逐条对拍原版语义 (c61de9b)
- 会话 ID 生成改走 oekit/authx/uidgen，google/uuid 退出直接依赖 (f14c8eb)
- 权威缓存/kind 映射落 oekit 原语，模块口径对齐 authx (2a3c4e0)
- IDL 按域拆分 —— 删 namespace go kubuddy.model，拆成 14 个域级 IDL (86385ce)

### 文档

- 补机器凭据开关与健康探针口径（新增第 7 节） (e4c253e)
- 补 §3.15 范围卡树结构修复（台账差异 6）—— 单集群时不渲染集群父节点，现网 20→19 节点与原版逐字一致 (bb6db53)
- 固定差报口径并重跑全量复采（r14）—— 口径/规则/可比性写清 (76ba367)
- 补 §3.14 CSV 导出资源覆盖范围取证 —— 服务端白名单仅3种、原版非白名单资源靠前端拼档导出、复刻缺该能力（依赖差异6先修） (0c2128e)
- 补现网双侧验证结果 —— helm 批与冒号回归均在现网闭环 (722b372)
- 补族6 helm 批与族0 冒号回归纠正记录 (93d147a)
- 补族2 修复记录 —— 账号族入口条进表格卡片 + 补「仅看不可用」开关（accessState=unavailable），现网三页双侧逐项一致 (c423bee)
- 补族7 修复记录 —— 审计事件页列设置弹窗对齐原版，现网双侧逐项验证 9/9 一致 (63a58b1)
- 补导出 CSV 第二批 —— 四档范围/列名逐字对齐/尾部字节口径 + 现网两侧 CSV 逐字节一致 (e3048c8)
- 核销族1 三类系统性假阳性，并列出族1 剩余真差异清单（导出 CSV 形态与列名 / audit 列设置 / 入口位置 / 范围卡结构） (8251e88)
- 补范围默认语义 —— 两边后端语义一致，差异在前端派生；已对齐请求形态，余结构性差异记档 (8e0ded4)
- 补族1 首个修复 —— 范围卡分段控件样式失效根因与现网复验；并核销族1 两类假阳性 (a1fd62f)
- 补全量 86 页交互对拍台账 —— 602 个交互点，按族定量差异（族1 资源列表为主战场） (6cbf011)
- 补族2 产物投递记录 —— 线上 index.html 指纹与本机 dist 逐字节一致 (cce0781)
- 补族2 修复记录 —— 账号权限族 5 处交互差异已修（编辑改抽屉 / 补只读行 / 时间口径） (33fbdc6)
- 补现网复验 —— 标签冒号与按钮空格两类差异在 20 环境真实入口确认收口 (d32ca68)
- 补族0 修复记录 —— 标签冒号 / 按钮空格与用词 / ID 标签三类全站差异已修并上线 (82d48a7)
- 交互级台账补 v4.3.7.1 产物级复核 —— 按钮空格与标签冒号两类全站差异在真基线上成立 (f03ad38)
- 交互级台账核销 2 条假阳性 —— 备份 13 区块与节点资源占用条经源码核验已实现（采集口径问题） (e045d11)
- 补交互级 A/B 对拍首轮台账 —— 6 页 42 交互点实测，9 类真差异 + 现网故障根因与修复 (8082e84)
- 按 r11/r12 实测重写 REPORT §6 差异台账 —— 替换 r10 旧账，标注已修/非缺陷/待定时机 (38d1968)
- 补 §8.3.1 —— 链路/部署口径与最后探针未能补拍的原因（官方入口不可达 + 同套服务另 IP） (11bb39c)
- 补 §8 —— 剩余 6 项页面差异闭环（逐项取证 + r13 全量复采） (53edc3e)
- 补 §22.7 —— 第二批复采 + YAML 导入断环修复 + 现网排序/YAML 上传实测 (3aea4bf)
- 补 §22.6 —— .vue cspell 门禁与 cspell.json ASCII 排序踩坑 (eab7aca)
- 补 §22 —— r12 复采修 2 页（差异清零）+ 证伪 3 处库数据时点伪差异 + 探针 push 超时修复 (cd37e59)
- 订正 §4.3 的时序一致性数据 —— 复采样后如实记录 1 条竞态 (58e0130)
- 补 §4.3 —— 诊断 syncTasks 字段补齐已上线复验 (3082e6f)
- 补 §21.9 —— RC=0 投递、catalog 修复与三仓终态 (a5df8ad)
- 补 §21.8②④ —— 首链/未知 kind 实测 + 重构后 deliver_vben 真实前端-only 投递闭环 (0dec821)
- 订正 §21.8③ —— 补集群 Pod 内 swap-lib 实测证据 (b333a87)
- 补 §21.8 —— 三页双侧截图目检、关联对象跳转实测、swap-lib 行为测试 (354ec45)
- 补 §21.7 —— 与并行会话的部署期口令注入链路对齐并端到端自检 (167714c)
- 补 §21 —— r11 现网复采对齐 4 处确凿差异 + 交付脚本 bin 换装判据 bug 的事故与修法 (374e541)
- 补 §20.6/§20.7 —— mysql 部署 env 同步、临时凭据清理、报告旧口令清零、k3s43 范围限定 (0fd4e2e)
- 补 §20 —— 现网 MySQL 凭据已在公开历史中，已轮换并实测（历史重写待用户定时机） (7cbba3c)
- 补 §19.8 —— 把三处不可证伪的验证补成可证伪（Releases 响应记录 / 路径排除实测 / 可见性直证） (de6c4b0)
- 补 §19.7 —— 新增工具脚本未 oxfmt 导致 CI Lint 红的根因与处置 (2884a07)
- 补 §19.6 —— 新版本提示的截图目检证据 (cc18332)
- 补 §19.5 —— 拆分修复后的重建/重部署与线上复验终态 (9a41474)
- 补 §19.4 —— CI 里 element-plus CSS 外部化导致的测试加载失败与拆法 (82e9ac8)
- 86 页全量复采落实测差异计数 —— identical 63 / pagesWithDiff 23 (505f9eb)
- 补「检测到新版本」提示 —— 原版口径、实现与现网验证 (2254436)
- 私有仓转公开 —— CI 与 CodeQL 恢复执行（含公开前凭据体检记录） (2647a77)
- 多页语义对拍（现网 6 页）+ 订正两条被证伪的假差异 (6504081)
- 带宽恢复后现网 DOM 对拍 —— 抓出并修复 graphSize 口径与工具条两段结构 (19aa1cf)
- 6.5.15 报告补线上复验结果 —— sha256 逐字节一致 + /404 跳登录单次编码 (04ec740)
- 空态对齐原版五分支 + 跨实现语义探针（修复对拍口径）+ 部署链路两处处置 (9412a62)
- 拉到最新 → 重编译 → 部署 20 环境（DEPLOY_VBEN_OK 23:15:54）+ 部署后 API 对拍 (b9be0d8)
- 资源全景图 —— 新构建上线 + 离线复算 DOM 差异清单（4/82 例精确化） (121f486)
- 续修三轮 —— 新构建上线 + 资源全景图 API 层对拍（DOM 级因链路塌陷待补） (9d2707f)
- 资源全景图画布结构全量对齐 + ISSUE-017 结案 (57be1ae)
- 深测第三轮 —— 行内操作/a11y/分页维度复扫，并订正两处探针假差异 (b0a643a)
- 续修二轮 —— 14 页结构指纹对拍 + 节点页占用条 + 现网故障恢复 (74954f0)
- 续修收口 —— 集群页默认态 + 主色 #395A8F + 现网部署并复验 (beff010)
- 补 Linux 干净 clone 复现证据（CI 四步全绿 rc=0） (845224c)
- CI 红灯根因定位 —— 账号账单/额度，非代码；Linux 侧复现门禁全绿 (553f479)
- 续修 —— events 页补「失效时间 / 类型」两项 + 折叠规则改按累计 span (22d0415)
- 第十二轮 —— namespaces 补「创建时间」筛选 + 筛选区按原版 ProTable 折叠口径收口（6.5.14） (01fa081)
- 资源列表筛选区 A/B 对拍 —— 原版 ProTable 口径反查 + 8 格实测 (64d8c85)
- 第十一轮 —— audit 筛选区补齐原版 15 项结构（顺序/类型/占位/选项 + first-N 收起） (e0f195a)
- 收口两项 P2 —— 前端弹窗已补、种子行缺键判定无需修改 (11d631d)
- 补记本轮提交号 (2060ea0)
- 第十轮 —— auth/audit 筛选区默认响应式收起 + 断点口径纠正为窗口宽 xl=1920 (a6bc2e3)
- 补记 cacc56f 提交号 (0276cff)
- 第十轮 —— Swagger DTO 模型与路径逐项对拍（138/138、信封 82/82） (fdc3731)
- 第九轮 —— 直连族 24 页移除「创建时间」排序控件 (92924e1)
- 第八轮 —— 全量 A/B 重采集（86 页）+ 集群列表两项收口 (25becb9)
- 第七轮 —— 高级筛选默认收起 / Pod 就绪口径 / 移除节点页批量打标签 (ddd213c)
- 第六轮 —— 集群列表页三个圆钮/列设置/自适应可选列 (2eee427)
- 资源全景图 P1/P2 取证收口（抽屉/右键/缩放 + chips 落地） (c0b5ea9)
- 资源全景图交互取证 + P0 未缓存口径落地 (c0566d1)
- 修正 ISSUE-139 已过时的「未做」记档（副本数步进器/更多徽标/YAML 对比确认已由前端 b0f0593 补齐） (e5e6c64)
- 第五轮 —— 删除节点页原版没有的汇总面板并复验 (eb21bea)
- 第四轮 —— 批量打标签权限化、存活对象移除、HPA 悬浮提示、计数次级色 (ce01c58)
- 补第三轮节点页 DOM 证据 (c535288)
- 第三轮 —— 节点页「添加筛选」与紧凑资源占用的对齐记录 (0ce117c)
- 补记 PVC 容量两段布局与原版排版类的对齐 (80ec9ae)
- 补齐对拍 DOM 证据（*.log 被 .gitignore 忽略，改存 .txt） (3228de5)
- 第二轮 —— 单元格标签形态与 HPA 判定口径的对齐记录 (1e780ef)
- 20 环境「最新版本 ↔ 原版」逐页对拍报告与对齐改造证据 (a212eb2)
- 登记 ISSUE-139（资源详情页差量）并附同对象复验证据 (8e2158e)
- 记录 pods 紧凑态按原版 1920 断点触发，三条残差全部消除 (76396d7)
- 记录 C 类最后 3 条残差的收口结果与实测数字 (2a97fac)
- 记录 C 类残差二轮收口（原版侧新取证 + 复验数字） (4519e45)
- 补记 C1/C2 点击级终验与排序箭头残差 (ca8e348)
- 记录 C/D/E 类修复与 20 环境复验结果（含已知残差） (96d1a16)
- 20 环境交互/UI 差距清单（Java 原版 ↔ Go+Vue 复刻） (9b3bdbb)
- 集群页排序改服务端口径 + 三态机换列边界的复验记录 (8cec8df)
- 43 环境逐页逐按钮对拍报告 + ISSUE-135~138 收口 (5008110)
- 修正缺口扫描记录的零引用计数与 185 口径 (bfe5307)
- 资源全景图 §2 缺口全部翻面（五项「仍在缺」实为已落地） (bb5ffd6)
- 归档展开块日期口径对齐与复跑结果 (d833aed)
- ISSUE-129 记干净 HEAD 重新投递与复验（避开并行工作树） (6f74bb1)
- ISSUE-129 补记 12:56 的线上并发覆盖（线上以重新投递含本提交的 HEAD 为准） (03336fa)
- ISSUE-129 的验收计数改为终版 15/15（补品牌块度量与选择器修正后） (50ad539)
- ISSUE-129 收口 —— 品牌图标落地、43 品牌配置换 K 标、侧栏品牌块打开 (6896342)
- 归档展开列补齐（列数 11/9/10 对齐） (971e101)
- F2 三态实拍（锁定 / 密码过期）与清理后复核 (b4e376a)
- 合并 2026-12-08 归档，统一 4ter/4quater 章节编号与层级 (22ab5fb)
- 归档终态产物（BoB2qtNZ） (3747e51)
- 归档 F2 口径收敛与报告标题修正 (0b25e05)
- 归档 F1–F5 整改与复核（只剩数据面差异） (7f2e4ef)
- 对拍改用同口径产物，并注明表头按标签比的边界 (296360f)
- 归档 auth 三页原版↔复刻语义对拍（home-k8s 20） (7474c0c)
- 补 auth 筛选的行级断言 (59a57c4)
- 补 home-k8s 实测（auth 三页 13 项全过） (a744772)
- 记 auth 三页服务端分页与假筛选整改 (77bd7d0)
- 归档 resource-map 对拍与整改证据，登记 ISSUE-132/133 收口 (0c4e5ce)
- 归档 2026-12-05 逐页对拍报告与采集脚本 (092836f)
- 记录 kindMap 为何不接 ConfigCache 的 500 条/30 分钟 (c07dd07)
- 生成 v0.3.1 段 (74b2cf0)

### 测试

- 修临时增量同步用例的计数断言竞态，修主干 CI 偶发红 (c8995f0)
- 补 LoadConfigAudit / LoadConfigLogin 基准，确认对象缓存零分配 (8e5ffe4)

### CI

- CodeQL 触发面收回「跑得通」的范围（默认分支 + 定时） (94d3545)
- CodeQL 触发面改走 push —— 私有仓 free 计划下 PR 期分析不可用 (fbe52d5)
- CodeQL 补 actions: read —— PR 场景下 analyze 要 get-a-workflow-run (e829fa8)

### 杂项

- 4 处 minmax modernize——解除 main 门禁既有红（auth 分页/导出分页） (abedfb7)
- 合并 feat/rename-kubuddy —— 内容已被主干取代，保留合并记录 (b7b7e0f)
- 公开前脱敏 —— 部署清单与文档里的 MySQL 口令改为占位符 (3d0e2bb)
- k8s-home 部署工具链入库（含现网事故的三条坑记录） (450fd10)
- 删除零引用的 pkg/errs 死代码包 (a83dfa5)

### 其他

- Merge pull request #18 from yi-nology/feat/kubuddy-service-12-13 (9d3ca8e)
- Merge branch 'main' of github.com:yi-nology/kubuddy-service (1e64d4e)
- Merge pull request #11 from yi-nology/fix/import-kubeconfig-error-10 (e0d035e)
- Merge branch 'feat/kubuddy-diffcal-2026-12-13' (64c7a7a)
- Merge branch 'feat/kubuddy-diff6-2026-12-12' (f212724)
- Merge remote-tracking branch 'origin/main' (1dc5da6)
- Merge remote-tracking branch 'origin/main' (225e06a)
- Merge branch 'feat/kubuddy-brand-2026-12-11' — 本批品牌统一 + 6.5.15 对齐报告 (d8780de)
- Merge remote-tracking branch 'origin/main' (986b1b6)
- Merge remote-tracking branch 'origin/main' (dc50c8a)
- Merge remote-tracking branch 'origin/main' (dce2791)
- Merge remote-tracking branch 'origin/main' (10f1617)
- Merge pull request #8 from yi-nology/fix/kubuddy-service-ci-sync-cycle-test (0b733f5)
- Merge pull request #7 from yi-nology/fix/lint-intrange-waitgroupgo (a4fb3f7)
- Merge pull request #5 from yi-nology/chore/release-v0.3.1 (be1bf79)

### 其他

- 合并 fix/release-chain-audit-2026-12-12 —— 发布链路硬化（tag 不可伪造/不可覆盖、产物带 commit、交付失败即停、验收比指纹） (6e410fa)

### 其他

- 修 CI 门禁 —— lint 18 项清零 + router.go 模板同步 (681654f)
- gofmt 对齐 swagger 两文件（CI fmt 门恢复） (5eb0785)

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

