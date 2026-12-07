# 43 部署 + 全量逐页对拍 Runbook（kubeconfig 到位后按序执行）

> 触发条件：`~/.kube/config` 落地且含 context **`k3s43`**（= 10.60.226.43）。
> 参照物：43 上的原版 **kb-orig**（NodePort 30895，v4.3.7.1，2026-12-05 重建后的构建）。
> 被验侧：复刻 **KuBuddy**（NodePort 30893，本仓 Go 后端 + vben 前端）。

## 已就绪的前置（不依赖集群，已完成）

| 项 | 产物 / 状态 |
| --- | --- |
| arm64 后端二进制（含 D-1/D-2/D-7/D-8/D-9） | `/tmp/kubuddy-service-linux-arm64`（76MB，static aarch64） |
| 前端 dist | `kubuddy-frontend/apps/web-ele/dist`（与当前源码一致） |
| 应用包 | `/tmp/kuboard-bundle.tgz`（25MB）
 sha256 `ff0bb5eb4025d9d16e7389416db59e0152973eb37e7f48a6e80da961e5d6b2d3` |
| 组包脚本修复 | `kubuddy/deploy/k3s43/deploy.sh`：`$FE_DIST）` 这类「变量后紧跟全角字符」的写法在 bash 3.2 + UTF-8 locale 下会把全角括号吃进变量名 ⇒ `set -u` 直接致命。已改成 `${VAR}`（4 处），`bash -n` 通过、组包通过 |
| 口令重置工具 | `kubuddy-service/tools/reset_admin_password_db.py`：新增 `--keep-password`（只解锁 + 续期，**不改口令哈希**，用于原版）+ `--verify-password`（配合 `--base` 登录复验） |
| 本机验证台 | Docker MySQL `kbmysql`（127.0.0.1:13306）+ 本机后端 `127.0.0.1:19090`（admin 口令已重置并复验 200） |

## Step 0 — 集群现状核查（先看再动）

```bash
kubectl --context k3s43 get deploy,pod,svc -n kuboard
kubectl --context k3s43 get deploy -A | grep -E 'kuboard|kubuddy'   # 旧名守卫范围
kubectl --context k3s43 get svc -A -o jsonpath='{range .items[*]}{.metadata.namespace}{"/"}{.metadata.name}{" "}{range .spec.ports[*]}{.nodePort}{" "}{end}{"\n"}{end}'
kubectl --context k3s43 get pods -A | grep -i mysql                    # 原版 MySQL 在哪
```

⚠️ `deploy.sh` 内置两道守卫，命中即 **exit 3**（不猜、只打印处置顺序）：

1. **旧 Deployment 名**（`kuboard-go` / `kubuddy`）：与新清单共用 RWO PVC `kuboard-app` 与
   NodePort 30893 ⇒ 必须先删旧、确认 Pod 消失。
2. **NodePort 归属**：30893/30894 若被**别的** Service 占着 ⇒ 先删旧 Service（不要碰
   原版的 30895！）。

```bash
kubectl --context k3s43 -n kuboard delete deploy <旧名>
kubectl --context k3s43 -n kuboard delete svc <旧名>
```

## Step 1 — 打通两侧 admin 登录态

### 1a 复刻侧（NodePort 30893）

复刻的 admin 口令已轮换且**账号被锁** ⇒ 直接重置口令 + 解锁：

```bash
cd kubuddy-service
python3 tools/reset_admin_password_db.py \
  --kubectl 'kubectl --context k3s43' --ns kuboard \
  --mysql-pod <mysql pod 名> --db kuboard \
  --username admin --new-password '<新口令>' \
  --credentials ~/.kb-local/admin.env --base http://10.60.226.43:30893
```

⚠️ 脚本打印的「受影响行」恒为空（那是 `fetchall()` 的结果）⇒ **以「登录复验：通过」为准**。

### 1b 原版侧（NodePort 30895）

原版 admin 口令**已知**（原版默认值，**不入仓**，此处用 `<原版口令>` 占位）但**已过期**（登录返回
`{"message":"密码已过期","code":401,"data":{"accessState":"passwordExpired"}}`）
⇒ 只需解锁 + 延长有效期，**不改口令** ⇒ 用 `--keep-password`：

```bash
cd kubuddy-service
python3 tools/reset_admin_password_db.py \
  --kubectl 'kubectl --context k3s43' --ns <原版 MySQL 所在 ns> \
  --mysql-pod <原版 mysql pod 名> --db <原版库名> \
  --username admin --keep-password --verify-password '<原版口令>' \
  --base http://10.60.226.43:30895
```

（库名/账号待 Step 0 确认；原版库名**不是** `kuboard` 时用 `--db` 指定。凭据未知时
用 `--user root` + 其口令，或直接在 Pod 里 `mysql -u<user> -p<pw>` 手工执行同一条 UPDATE。
原版那条 UPDATE 只改 `kb_u_user` 的 `password_expiry_date` / `password_try_count` /
`password_lock_count` / `password_try_time` 四列，**不碰 password 列**。）

## Step 2 — 部署本轮修复到 43

```bash
cd kubuddy-service && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags timetzdata \
  -ldflags='-s -w' -o /tmp/kubuddy-service-linux-arm64 .
cd ../kubuddy && bash deploy/k3s43/deploy.sh apply
bash deploy/k3s43/deploy.sh status
```

- 断链重试：`KUBUDDY_SKIP_BUNDLE=1 bash deploy/k3s43/deploy.sh apply`（复用已传好的 tgz，分块续传）。
- `apply` 自带双侧自检（节点内 `/ping` + 本机 `http://10.60.226.43:30893/ping`）。

## Step 3 — 部署后验证（三层，缺一不可）

### 3.1 响应头 / 交付形态（本轮 D-8/D-9 的落点）

```bash
cd kubuddy-service && python3 tools/probe/framing_cmp.py \
  --a http://10.60.226.43:30893 --b http://10.60.226.43:30895
```

期望：**0 例差异**（HEAD 的 `content-length` 口径除外 ⇒ D-10，已记档）。
403 权限提示应与原版**逐字节一致**（品牌归一后），`content-length` 同为 384/396/364。

### 3.2 819 例框架层契约门禁（对**活体原版**跑）

```bash
cd kubuddy-service && python3 tools/probe/diff_contract.py \
  http://10.60.226.43:30895 --golden tools/probe/golden/spa-golden-orig.json
```

（打通原版 admin 后即可采 [token] 用例 ⇒ 这是**最硬**的一层：819 例对活体原版。）
再用同一命令对复刻侧 30893 跑一次，期望同样 0 实质差异。

### 3.3 逐页全量结构对拍（前端层）

```bash
cd kubuddy-frontend
node tools/kb_ab_capture.mjs --base http://10.60.226.43:30895 --side orig \
  --user admin --pass '<原版口令>' --out /tmp/ab_orig_full.json
node tools/kb_ab_capture.mjs --base http://10.60.226.43:30893 --side mine \
  --user admin --pass '<复刻新口令>' --out /tmp/ab_mine_full.json
node tools/kb_ab_diff.mjs --orig /tmp/ab_orig_full.json --mine /tmp/ab_mine_full.json
```

口径：运行时 vue-router 全量路由、表头逐字（品牌归一）、首行操作单元格、行数、按钮、
页签、空态、分页；**单边 0 行必须定点复核**（原版对若干集群级资源默认不渲染行）。
⚠️ 采集器必须带 `locale=zh-CN`（原版 i18n 读 `Accept-Language`，不读 localStorage）。

## 风险与回滚

- 卷上保留旧二进制 `/app/bin/kuboard-go` 与 `public/index.html.bak-*` ⇒ 可回滚。
- 部署只替换 `/app` 卷内容 + 滚动重启 Deployment，**不动** PVC、**不动** MySQL、
  **不动** NodePort ⇒ 原版（30895）全程不受影响。
- 本轮修复全部是**响应形态**级改动（D-1/D-2/D-7/D-8/D-9），不改数据面 ⇒ 部署后
  集群/账号数据不迁移。
