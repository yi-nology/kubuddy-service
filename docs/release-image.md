# 容器镜像发布面（issue #20）

平台按「镜像 + 版本 tag」钉部署 ⇒ 本仓需要一条**可校验的镜像发布面**。

## 口径

| 判据 | 落地 |
|---|---|
| release 产出容器镜像，平台可按版本 tag 直接钉 | `.github/workflows/release-image.yml`：tag push（`v*.*.*`）或 dispatch 触发 ⇒ 推 `ghcr.io/yi-nology/kubuddy-service:<tag>` |
| 镜像 tag 与 git tag 一一对应且可校验 | 镜像 tag **只取版本 tag**（不打 `latest` —— latest 是可变引用，会破坏一一对应）；镜像带 OCI label `revision`/`version`/`source`；`image-manifest.json` 记录 tag/digest/revision/labels，由 `scripts/check-image-manifest.py` 校验自洽（不一致即红） |
| 部署清单的镜像 tag 不再手写 | 仓内只有**模板** `deploy/k8s-home/10-kuboard-image.yaml.tmpl`（占位 `__KUBOARD_IMAGE__`）；发布时由 `scripts/render-deploy-manifest.sh` 渲染成 `dist/deploy/kuboard-<tag>.yaml`，锚点为 `<仓库>:<tag>@<sha256:digest>`（tag + digest **双锚定**） |

## 为什么镜像面单独一个 workflow（不并进 release.yml）

- `release.yml` 的发版链已经红过三次（`env:` 不做 shell 展开、dispatch 检出默认分支、tag/HEAD 守卫），
  再往里塞新职责 ⇒ 一次改坏就把二进制发布也带下水；
- 镜像面的失败不该阻断二进制 Release（反过来也不该）⇒ 各自触发、各自成败。

## 平台侧怎么消费

```bash
# 1) 按版本 tag 钉（平台常规用法）
image: ghcr.io/yi-nology/kubuddy-service:v0.3.3

# 2) 按 digest 钉（不可变锚点，推荐用于生产）
image: ghcr.io/yi-nology/kubuddy-service:v0.3.3@sha256:<digest>
```

digest 与渲染好的部署清单在 workflow `Release Image` 的 artifact `kubuddy-image` 里：

- `image-manifest.json` —— tag / digest / revision / platforms / OCI labels；
- `deploy/kuboard-<tag>.yaml` —— 已渲染锚点的部署清单（可直接 apply）。

⚠️ GHCR 包默认私有 ⇒ 平台侧拉取需要凭据（或把包可见性放开），这是平台侧配置项，本仓不代管。

## 架构覆盖

- `linux/amd64`（ubuntu-latest 原生构建）、`linux/arm64`（ubuntu-24.04-arm 原生构建）；
- 各自推 `<tag>-<arch>` 临时 tag ⇒ `docker buildx imagetools create` 合并成**单一** `<tag>`
  （平台侧不需要挑架构）；
- 为什么不用 QEMU 交叉构建：Go 在 QEMU 模拟下编译极慢，原生 runner 更快更稳
  （现网节点是 rpi5 ⇒ arm64 是刚需）。

## 与现网部署形态的关系

现网**仍走静态二进制形态**（`deploy/k8s-home/10-kuboard.yaml`：镜像用 `alpine:3.20` +
`kubectl cp` 进 PVC，节点 SSH 不通 ⇒ 不走镜像）。

镜像形态是**新增的并行消费路径**（`10-kuboard-image.yaml.tmpl`），不替换现网清单。

## workflow_dispatch 重建历史 tag（issue #100）

`build` 与 `merge` 两个 job 的 `actions/checkout` 都带 `ref: ${{ inputs.tag || github.ref }}`：
dispatch 时检出的是 `inputs.tag` 指向的提交而不是默认分支 HEAD ⇒ 「Verify tag exists and matches HEAD」
守卫不再对历史 tag 必红；tag push 时 `inputs.tag` 为空，回落 `github.ref`（`refs/tags/vX.Y.Z`）。

手工验收（需仓库 Actions 权限 + GHCR 写权限；本地/PR 无法代跑，待有权限者执行后把 run 链接回填到 issue #100）：

```bash
gh workflow run release-image.yml -f tag=v0.4.0
gh run watch
```

期望：Guard 步骤 `TAG_SHA == HEAD_SHA` 通过；两架构镜像与 `image-manifest.json` 生成成功。

## 已知限制（如实记录）

- 本机已实跑镜像构建（`docker build` 成功：builder 阶段 `go build` 21.1s，镜像导出完成），
  并核对镜像内 `/app/etc/config.yaml` 存在、`ENTRYPOINT`/`CMD`/`USER` 正确 ⇒ 容器可起；
  未验证：GHCR 推送与多架构 manifest list 合并（需 CI 首次实跑）；
- `etc/config.yaml` 随镜像走（完整 YAML 配置 schema，含本地开发默认值）；生产口令经 env 注入或挂载配置覆盖；
- 镜像不含前端 dist（前端是独立仓 `kubuddy-frontend` 的发布面），
  ⇒ 部署时前端 dist 仍需经 PVC 挂载（与现网形态一致）。
