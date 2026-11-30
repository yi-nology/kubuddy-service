# 真原版 Java Kuboard 对拍（2026-11-23）

首次把**原版 Java Kuboard v4.3.3.0 以容器形态**跑起来，与 Go 复刻版（kuboard-go）做真·对拍。
不是 mock、不是黄金基线快照，是两个真实进程 + 两套真实数据库 + 同一个真实集群。

## 差分台拓扑

| | 原版 | 复刻 |
|---|---|---|
| 地址 | http://127.0.0.1:19080 | http://127.0.0.1:19090 |
| 运行形态 | 容器 `kb-orig`（镜像 `kuboard-orig:v4.3.3.0`） | 进程 `/tmp/kuboard-go`（二进制 `/tmp/kuboard-go-darwin`） |
| 数据库 | MySQL `kuboard_orig`（容器 `kb-ddl-test-mysql`，root 口令 `kuboard`，端口 13306） | MySQL `kuboard` |
| 前端产物 | 官方 `app-extracted/public` 挂载到容器 `/app/public:ro` | `kuboard-go/public`（复刻真产物，备份 `public.bak-*`） |
| 集群 | prod-home（k3s 1.37，7 节点，`https://10.10.10.20:6443`），kubeconfig 形态导入 | 同一集群、同一凭据 |

### 原版镜像为什么是自建的

官方镜像 `docker.io/kuboard/kuboard:v4.3.3.0` 拉不到（docker.io 直连 000；daocloud 白名单拦截；1ms.run 回源失败），
改为用**官方产物等价重建**：官方 fat jar `app-extracted/kuboard-server.jar`（Java 25 编译，class file 69.0）
+ 官方 `entry-point.sh` + 官方 `/app/public` 静态布局 + Temurin JRE 25.0.5.1（aarch64）。
与官方镜像的已知差异：**profile=dev**（官方默认 production）、**未装 helm 二进制**、SERVER_PORT=9090（对外 19080）。
部署脚本：`kuboard-web/tools/deploy_orig_docker.sh`。

## 三套对打

```bash
# 1) SPA 契约 819（29 路径 × 方法 × 认证态）
python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19080 /tmp/spa-orig.json
python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19090 /tmp/spa-mine.json
python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19080 /tmp/spa-orig.json http://127.0.0.1:19090 /tmp/spa-mine.json --compare

# 2) API 路由 168（原版 Swagger 全量）
./tools/diff.sh

# 3) 页面 DOM 66 页（playwright-core + 系统 Chrome，UI 登录 + 归一化 DOM 文本）
cd ../kuboard-web && node tools/page_diff.mjs --orig http://127.0.0.1:19080 --mine http://127.0.0.1:19090 \
     --routes src/router/routes.gen.ts --out /tmp/page_diff.json
python3 tools/page_summary.py /tmp/page_diff.json
```

## 结果

| 维度 | 结果 |
|---|---|
| SPA 契约 819 | **817 一致 / 2 差**（集群列表因两侧导入形态不同；favicon.ico 原版瞬时超时） |
| API 路由 168 | **134 一致 / 4 状态码不同 / 29 内容差异 / 1 信封不同 / 0 错误**（内容差异 16 条同源＝ISSUE-053） |
| 页面 DOM 66 页 | **67%**（43 集群轮，无 CRD）／**51%**（prod-home 轮，原版 CRD 同步超时致菜单缺 73 项） |
| 登录菜单树 | 两侧路径集合**逐条一致**（无 CRD 的集群上 389 = 389；有 CRD 时原版 257 / 复刻 330，差在原版 CRD 同步失败） |

## 产物

- `api-168-run1-43cluster.log` / `api-168-run2-prodhome.log`：两轮 168 路差分明细
- `spa-819-contract.log`：819 契约比对输出
- `page-66-run1-43cluster.log` / `page-66-run2-prodhome.log`：66 页逐页相似度
- `page-66-run*.json.gz`：逐页 DOM 文本差异明细（gzip）
- `kb_body_shape.py`：请求体形态矩阵（空对象/类型不符/未知字段/合法体/数组/标量）
- `kb_env_cmp.py`：16 个写端点的原始错误信封逐条对比
- `kb_menu_cmp2.py`：两侧 login-menu 路径集合逐条比对
- `kb_reimport.py`：删除后同名再导入（软删 vs 物理删除）对照

## 差异结论

见 `kuboard-go/docs/ISSUES.md` 的 **ISSUE-053 … ISSUE-059**（本轮新增 7 条）。
