# 复刻（KuBuddy）vs 原版 Kuboard v4.3.7.1 · 功能差距实测

日期：2026-12-03 ｜ 数据源：后端路由真相源 + 两侧前端调用面 + 两侧 `login-menu` + 43 环境双实例

## 一、结论（可复算）

| 维度 | 实测 | 差距 |
|---|---|---|
| 后端 API 路由 | 185 条（`kuboard-go/idl/routes.meta.json`） | — |
| 原版前端调用面 | 109 个 `/api/*.kuboard.cn/v4/**` 字面量 | **复刻后端缺 0 条** |
| 复刻前端调用面 | 105 个字面量 | 28 条后端路由无字面量入口；逐条核实后 **17 条真缺口**（下节） |
| 登录菜单树 | 两侧同源（`login-menu`） | 结构一致；仅因复刻多一个 ready 集群而多 72 条 CR 菜单 |
| 关系边语义 | 同快照 901 对象 | 唯一边各 1129 条，only-mine / only-orig = 0 |
| 对象级相关对端数 | 同快照 671 个有对端对象 | 去重口径 0 不一致；边实例口径差 34 个（=17 条 storage 重复边的两端） |

## 二、真缺口：后端有、复刻前端零入口（17 条路由 / 7 个功能块）

| # | 功能块 | 路由 | 原版前端证据 | 复刻前端 |
|---|---|---|---|---|
| ① | Pod 文件上传/下载 | `GET/HEAD k8s-download/{clusterId}/.../pods/{pod}/files`、`POST/HEAD k8s-upload/...` | `Download-C1mfkNNi.js`、`Upload-C_CKXgW7.js` | 无（命中的 "upload/download" 均为导入集群 / YAML 上传） |
| ② | K8s 能力探测 | `GET api/cluster.../k8s-capability` | `k8sCapability-BhsBjZI1.js` | 无 |
| ③ | 端口代理 / Addon 快捷链接 | `k8s-proxy/...proxy-discover/{port}`、`k8s-proxy/.../proxy/{*path}`（GET/POST/PUT/PATCH/DELETE） | `KuboardProxy-4sR22e5z.js`、`AddonQuickLinks-Q9_g_NEv.js`、`AddonConfig-Dm-XfMrg.js` | 无 |
| ④ | 系统设置·禁用 K8s 资源 | `GET system-config.../k8s-resources/disableable`、`menu-tree`、`PUT disabled` | `index-BKoGh5c-.js` | 无（"禁用资源"零命中） |
| ⑤ | MCP 订阅详情 | `GET /mcp-subscriptions/{subscriptionId}` | 后端内部/无前端字面量 | 无 |
| ⑥ | OIDC 收尾 | `POST api/anonymous.../oidc/finish` | 由后端重定向驱动 | 无前端调用点 |
| ⑦ | 诊断·请求体大小探测 | `GET /k8s-ws/request-size` | `RequestSizePanel-D0Dl24gv.js` | 无（只有 `k8s-ws/reachability`） |

> 另有 11 条路由是动态拼接、**已核实有入口**：`k8s-api/**`（27 处调用）、`k8s-ws/reachability`、`audit/event`、`helm/**`、`auth/**`、`k8s/**`。

## 三、已对齐的部分（本轮与往轮实测）

- **菜单**：两侧 `login-menu` 同结构；复刻多出的 87 行全部是 CR 菜单，其中 72 行对应 k3s43 独有的 CRD（数据差异，非代码差异）。
- **关系边**：owner / selector / reference / rbac / gateway / storage / config / webhook 八类，同快照逐条 diff 两侧唯一对完全一致；storage 原版多推 17 条重复边（复刻已去重）。
- **状态口径**：37/911 对象判定不同，其中 5 类为复刻有意偏离（Ingress 无 LB、Event Warning 等），已在 `status.ts` 固化。
- **数据源目录**：8 分组 / 48 静态源 + CRD 动态组，逐项与 `resourceMapSources` 对齐。

## 四、43 环境部署（2026-12-03）

| 实例 | 地址 | 镜像/产物 | 数据 |
|---|---|---|---|
| 复刻 KuBuddy | http://10.60.226.43:30893 | alpine:3.20 + PVC `kuboard-app`（后端 `kuboard-go` arm64 12-03 构建，前端 dist `resourceMap-BH_60K3j.js`） | 库 `kuboard`；已导入 43 集群 `a1nexfdjki68` ready |
| 原版 Kuboard | http://10.60.226.43:30895 | `swr.cn-east-2.myhuaweicloud.com/kuboard/kuboard:v4`（离线 `docker save` → `k3s ctr images import`，263MB / 5s 传输 / 15s 导入） | 独立库 `kuboard_orig`；已导入 43 集群 `a2mrz71m66f4` success+ready，nodes=3 |

复刻侧 admin 口令未知且按既定约束未重置 ⇒ 登录链路未验证；原版侧 admin/Kuboard123 登录已验证（token 520 字符）。

## 五、复现

```bash
# 1) 路由/调用面三方对账
python3 /private/tmp/feat_gap3.py
# 2) 菜单对比（两侧实例需在跑）
python3 /private/tmp/menu_cmp.py && python3 /private/tmp/menu_diff.py
# 3) 复刻部署
cd /Users/zhangyi/kuboard && FE=vben bash deploy/k3s43/deploy.sh bundle   # 再手工 seed 进 PVC 并 rollout restart
# 4) 原版部署（镜像导入 + 独立库）
bash deploy/k3s43/import_image.sh swr.cn-east-2.myhuaweicloud.com/kuboard/kuboard:v4
kubectl --context k3s43 apply -f deploy/k3s43/30-orig.yaml
```
