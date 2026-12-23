# 升级到 KuBuddy v0.5.0

建议先备份数据库、配置和认证密钥，在测试环境确认能正常登录、续期、登出和读取集群。服务端与控制台均使用 `v0.5.0`。容器部署请核对发布流水线的 `image-manifest.json`，按镜像摘要部署。前端静态文件需单独更新。

## 升级检查

| 检查项 | 需要做的调整 |
| --- | --- |
| 启动参数与挂载 | 默认读取 `etc/config.yaml`，容器使用 `-config /app/etc/config.yaml`。迁移旧的 `-conf` 和 `conf/config.yaml`。检查 PVC 是否遮住了镜像中的配置文件。 |
| 配置格式 | 对照 [完整示例](../etc/config.yaml) 使用原生 YAML 布尔和数字。端口写 `9090`，开关写 `true`。未知键会导致启动失败。环境变量仍优先于本地 YAML，日志级别使用 `LOG_LEVEL`。 |
| 旧配置键 | 将 `server.max-http-request-header-size`、`kuboard.docs.enable-swagger` 和 `kuboard.sync.deleted-data-ttl-days` 改为 `server.max_http_request_header_size`、`kuboard.docs.enable_swagger` 和 `kuboard.sync.deleted_data_ttl_days`。 |
| 数据库 | 检查 `kb_u_role.role_rules`、`kb_u_oidc_session.idp_sub` 和 `idp_sid`。历史库仍用 `rules` 时先完成迁移。本版移除了自动改名和系统配置缺键回填。审计月表检查会补齐缺列，请在升级前确认数据库权限。 |
| OIDC | 确认当前的 `ConfigOidc.cipherKey` 可用，已有客户端密钥使用当前密钥加密并带 `ENC:` 前缀。旧密钥回退和明文读取已移除。多受众令牌需正确提供 `azp`。使用已登录用户的 `POST /api/auth.kuboard.cn/v4/oidc/logout`，匿名登出路径已移除。 |
| Webhook 登录 | 配置共享密钥时，响应须提供有效的 `X-Kuboard-Webhook-Response-Signature`。请将 `createTime` 作为 Unix 毫秒数发送。 |
| 其他客户端 | 续传参数为 `last_seq`。MCP 驱逐 Pod 时传 `podName`。审计请求中的集群路径段直接使用集群 ID。 |

## 服务间只读核对

已有的单条观察授权可继续使用。新增调用方时先升级所有服务端副本，再切换到[多服务授权](deployment-observer.md)。旧版服务端无法解析授权数组。Kitex 的五个只读方法、发现名 `kubuddy-rpc` 和观察响应的 `rollout.schema=1` 保持不变。

## 验收与回退

1. 在独立运维端口 19095 确认 `/readyz` 和 `/healthz`，核对 `/metrics` 中的构建版本和集群同步状态。
2. 用现有登录方式验证控制台。启用观察时，分别检查每个调用方的授权目标、缺失目标、同步时间与 Pod 采样时间。
3. 如需回退，先恢复旧版能识别的单条观察授权与配置，再恢复配套的服务端、控制台和密钥。涉及数据库恢复时使用升级前经过验证的备份，并核对升级后新写入的数据。
