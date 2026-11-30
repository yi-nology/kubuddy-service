# KuBuddy 服务端镜像
#
# 用法：make docker（产物镜像名 kubuddy:<version>）
#
# 部署时**不走镜像**（见 kubuddy-site 的 deploy/ 清单：镜像仓库需认证、
# 节点 SSH 不通 ⇒ 改为「静态二进制 + 前端 dist 打包 → kubectl cp 进 PVC」）。
# 本文件用于本地验证与自建镜像仓库场景。

FROM golang:1.27-alpine AS builder

WORKDIR /src

# 先只拷依赖描述文件 ⇒ 依赖层可缓存
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG GIT_COMMIT=unknown
ARG BUILD_TIME=unknown

RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata \
      -ldflags "-s -w \
        -X github.com/yi-nology/kubuddy-service/pkg/version.version=${VERSION} \
        -X github.com/yi-nology/kubuddy-service/pkg/version.commit=${GIT_COMMIT} \
        -X github.com/yi-nology/kubuddy-service/pkg/version.buildTime=${BUILD_TIME}" \
      -o /out/kubuddy .

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 kubuddy

ENV TZ=Asia/Shanghai

COPY --from=builder /out/kubuddy /usr/local/bin/kubuddy

USER kubuddy
WORKDIR /app

EXPOSE 9090 19095

ENTRYPOINT ["/usr/local/bin/kubuddy"]
CMD ["-conf", "/app/conf/config.yaml"]
