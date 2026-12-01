.PHONY: help check build test vet fmt lint print-golangci-version version version-check changelog docker clean run diff-gate

# ── 版本号单一真相源 ─────────────────────────────────────────────────────
#
# VERSION 由 git tag 派生（git describe），无 tag 时回退到 dev。
# 发布流程：**只改一处** —— 打 tag：
#     git tag v0.1.1 && git push origin v0.1.1
# 构建期用 -X 注入到 pkg/version（见 pkg/version/version.go）。
#
# ⚠️ pkg/version.DefaultVersion 是**兜底常量**（go run / 无 tag 构建时用），
#    两者一致由 make version-check 门禁保证（scripts/check-version-consistency.sh）。
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
GIT_BRANCH ?= $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

PKG_VERSION := github.com/yi-nology/kubuddy-service/pkg/version
BINARY      ?= kubuddy

LDFLAGS := -s -w \
	-X $(PKG_VERSION).version=$(VERSION) \
	-X $(PKG_VERSION).commit=$(GIT_COMMIT) \
	-X $(PKG_VERSION).buildTime=$(BUILD_TIME)

help:
	@echo "make build         构建二进制（注入版本号）"
	@echo "make test          单元测试"
	@echo "make check         全量门禁（vet + test + fmt + lint + version-check + diff-gate）"
	@echo "make lint          golangci-lint（判定面 = .golangci.yml，与 CI 同一套）"
	@echo "make version       打印当前版本"
	@echo "make version-check 版本一致性门禁（tag vs 兜底常量）"
	@echo "make changelog     生成 CHANGELOG.md（按 tag 汇总提交）"

version:
	@echo "version    = $(VERSION)"
	@echo "commit     = $(GIT_COMMIT)"
	@echo "branch     = $(GIT_BRANCH)"
	@echo "buildTime  = $(BUILD_TIME)"

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) .

run:
	go run .

vet:
	go vet ./...

# ./router/... 是路由表 golden 门禁（拆分 IDL 后对外路由面必须逐条不变）
test:
	go test ./pkg/... ./biz/... ./router/... -count=1 -timeout 300s

fmt:
	@out=$$(git ls-files '*.go' | grep -v '^vendor/' | xargs gofmt -l 2>/dev/null); \
	if [ -n "$$out" ]; then echo "gofmt 未通过:"; echo "$$out"; exit 1; fi

# ── lint 门禁 ────────────────────────────────────────────────────────────
#
# 与 CI 用**同一套判定**：同一份 .golangci.yml + 同一个 golangci-lint 版本
# （版本钉在 GOLANGCI_VERSION；CI 从 print-golangci-version 读，不重复写死）。
# 版本必须钉死：不同版本的 linter 判定会漂 ⇒ 本地绿、CI 红（或反过来）就查不出原因。
GOLANGCI_VERSION ?= v2.14.0

print-golangci-version:
	@echo $(GOLANGCI_VERSION)

lint:
	@command -v golangci-lint >/dev/null 2>&1 || { \
		echo "缺少 golangci-lint（需 $(GOLANGCI_VERSION)）"; \
		echo "安装：curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_VERSION)/install.sh | sh -s -- -b $$(go env GOPATH)/bin $(GOLANGCI_VERSION)"; \
		exit 1; }
	@v=$$(golangci-lint version 2>/dev/null | sed -n 's/.*version \([0-9][0-9.]*\).*/\1/p'); \
	if [ "$$v" != "$(GOLANGCI_VERSION:v%=%)" ]; then \
		echo "golangci-lint 版本不符：需 $(GOLANGCI_VERSION)，实到 $${v:-未知}"; \
		exit 1; \
	fi
	@golangci-lint run --timeout 10m

version-check:
	@./scripts/check-version-consistency.sh

# 差分台豁免规则的判据测试：豁免写宽了 ⇒ 真实差异被吞（假绿），
# 写窄了 ⇒ 必然差异被报（假红）。两者只有靠变异验证才能发现 ——
# 测试里每条「豁免生效」都配一条「撤掉豁免必须报出」的断言。
diff-gate:
	@PYTHONDONTWRITEBYTECODE=1 python3 tools/test_diff_probe.py

check: vet test fmt lint version-check diff-gate

changelog:
	@./scripts/gen-changelog.sh

docker:
	CGO_ENABLED=0 docker build -t kubuddy:$(VERSION) .

clean:
	rm -rf bin
