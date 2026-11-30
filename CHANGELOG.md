# Changelog

> 本文件由 `scripts/gen-changelog.sh` 从 git tag + 提交信息自动生成，请勿手工编辑。
> 发布流程：`git tag vX.Y.Z && git push origin vX.Y.Z && ./scripts/gen-changelog.sh`。

## [v0.1.0] - 2026-12-01

### 新增

- 版本号体系重构 + module 迁到 yi-nology/kubuddy-service (b1197dd)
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

