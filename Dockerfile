# KuBuddy 服务端镜像
#
# 用法：make docker（产物镜像名 kubuddy:<version>）
#
# 两种消费形态并存（issue #20）：
#   · **静态二进制形态（现网默认）**：「静态二进制 + 前端 dist 打包 → 放进 PVC」，
#     见 deploy/k8s-home/10-kuboard.yaml（alpine:3.20 + exec /app/bin/kubuddy-service）。
#     2026-12-22 起 prod-home 现网实际运行的是这一形态；deploy.sh / deploy_vben.sh /
#     deliver_vben.sh 三个交付脚本也都按「二进制进 PVC」工作 ⇒ 不要以为 PVC 里只有
#     etc/certs/public 就删掉投递二进制的步骤（会让现网 exec: not found 下线）。
#   · **镜像形态（并行可选项，非现网）**：发布流水线（.github/workflows/release-image.yml）
#     按 git tag 推 ghcr.io/yi-nology/kubuddy-service:<tag>，平台按版本 tag 钉镜像；
#     部署清单由发布时渲染生成（deploy/k8s-home/10-kuboard-image.yaml.tmpl），
#     镜像内二进制在 /usr/local/bin/kubuddy，PVC 只提供 etc/certs/public。
#     （与 docs/release-image.md「现网仍走静态二进制形态」一致，issue #127。）
#
# ⚠️ builder 阶段用 `golang:1.27-alpine`（浮动到最新 1.27.x）：
#   go.mod 钉了 `toolchain go1.27.5`，Go 要求工具链 ≥ 该版本 ⇒ 浮动镜像自动满足；
#   若把 FROM 钉死在 1.27.4 及以下，构建会触发**容器内工具链下载**（慢且易失败）。

FROM golang:1.27-alpine AS builder

WORKDIR /src

# 先只拷依赖描述文件 ⇒ 依赖层可缓存
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG GIT_COMMIT=unknown
ARG GIT_BRANCH=unknown
ARG BUILD_TIME=unknown

# 两套版本变量一起注入：pkg/version（对外版本/诊断）与 oekit/core/version
# （metrics 的 app_build_info{commit,branch,build_time}，未注入时恒为 unknown）。
RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata \
      -ldflags "-s -w \
        -X github.com/yi-nology/kubuddy-service/pkg/version.version=${VERSION} \
        -X github.com/yi-nology/kubuddy-service/pkg/version.commit=${GIT_COMMIT} \
        -X github.com/yi-nology/kubuddy-service/pkg/version.buildTime=${BUILD_TIME} \
        -X github.com/oekit/core/version.Version=${VERSION} \
        -X github.com/oekit/core/version.BuildCommit=${GIT_COMMIT} \
        -X github.com/oekit/core/version.BuildBranch=${GIT_BRANCH} \
        -X github.com/oekit/core/version.BuildTime=${BUILD_TIME}" \
      -o /out/kubuddy .

FROM alpine:3.25

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 kubuddy

ENV TZ=Asia/Shanghai

COPY --from=builder /out/kubuddy /usr/local/bin/kubuddy

# 默认配置随镜像走（统一位置 /app/etc/config.yaml，完整 YAML schema；口令等
# 敏感值部署时经 Secret 挂载配置或 env 注入覆盖，镜像内仅本地开发默认值）。
# 缺了它 ⇒ ENTRYPOINT 的 `-config /app/etc/config.yaml` 找不到文件 ⇒ 容器起不来；
# PVC 挂载 /app 时需由交付包在 /app/etc/config.yaml 提供配置。
COPY --from=builder /src/etc /app/etc

USER kubuddy
WORKDIR /app

EXPOSE 9090 19095

ENTRYPOINT ["/usr/local/bin/kubuddy"]
CMD ["-config", "/app/etc/config.yaml"]
