.PHONY: help check build test test-db vet fmt lint print-golangci-version version version-check changelog docker clean run diff-gate gates deps-check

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
# oekit/metrics 的 app_build_info 标签取自 oekit/core/version 的包变量（未注入时
# 恒为 unknown）⇒ 与 pkg/version 同一套构建元信息一起注入（ISSUE-156）。
OEX_VER_PKG := github.com/oekit/core/version
BINARY      ?= kubuddy

LDFLAGS := -s -w \
	-X $(PKG_VERSION).version=$(VERSION) \
	-X $(PKG_VERSION).commit=$(GIT_COMMIT) \
	-X $(PKG_VERSION).buildTime=$(BUILD_TIME) \
	-X $(OEX_VER_PKG).Version=$(VERSION) \
	-X $(OEX_VER_PKG).BuildCommit=$(GIT_COMMIT) \
	-X $(OEX_VER_PKG).BuildBranch=$(GIT_BRANCH) \
	-X $(OEX_VER_PKG).BuildTime=$(BUILD_TIME)

help:
	@echo "make build         构建二进制（注入版本号）"
	@echo "make test          单元测试"
	@echo "make test-db       真库 e2e（DDL↔实体对账；未配库自动跳过）"
	@echo "make check         全量门禁（vet + test + fmt + lint + version-check + diff-gate + deps-check + gates）"
	@echo "make deps-check    oekit 依赖版本矩阵门禁（go.mod ⇄ tools/oekit-versions.lock 必须逐条一致）"
	@echo "make gates         生成物一致性门禁（main/router 模板 ⇄ 提交态、routes.meta 内嵌副本）"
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
# ./rpcx/... 是对内 RPC 客户端包（issue #14/#29；平台侧消费方引它）——随仓自带用例
test:
	go test ./pkg/... ./biz/... ./router/... ./rpcx/... -count=1 -timeout 300s

# 真库 e2e：唯一在真实 MySQL/PostgreSQL 上跑 ddl.Run 并用 db.AllTables() 对账
# 「DDL 脚本 ⇄ 实体」一致性的用例。默认**不进** make test（CI 无数据库），
# 单独一个目标便于本地与带库的流水线显式跑。
# 未设 KB_TEST_DSN / KB_TEST_MYSQL_* 时用例自己 t.Skip，不会假红。
test-db:
	@echo "tip: 需要真实库；未配置时用例会自行跳过"
	go test ./test/... -count=1 -timeout 600s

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

# ── oekit 依赖版本矩阵门禁（issue #21 判据 3）──────────────────────────
#
# go.mod 钉的 oekit 版本必须与采用组合 tools/oekit-versions.lock **逐条一致**：
#   · 只改 go.mod 不改 lock ⇒ 上游修复进来了、采用组合没跟上（下游按 lock 消费会落后）
#   · 只改 lock 不改 go.mod ⇒ 组合说已升、实际还跑在旧版
# 两者任一方向的分叉都判红。判定只看本仓两个文件、不联网 ⇒ CI 可离线复现。
#
# 连带效应（设计如此）：dependabot 提的 oekit 升级 PR 会因 lock 未同步而红 ⇒
# 跨 BREAKING 版本必须人工过对拍回归并同步 lock 才能合入（不自动采纳）。
deps-check:
	@./scripts/check-dep-versions.sh

# ── 生成物一致性门禁 ────────────────────────────────────────────────────
#
# 这三对「副本 ⇄ 真相源」此前**没有任何门禁**（2026-12-07 审计）：
#
#   · main.go ⇄ tools/templates/main.go.tmpl
#     main.go 里写着「必须与模板逐字一致（gen.sh 门禁）」，但 gen.sh 只有
#     `cp 模板 main.go`（单向覆盖），全仓无任何比较 ⇒ 直接改 main.go 会在
#     `make check`/CI 全绿的情况下被下次 gen.sh **静默回退**。
#     （main.go 不在 gen.sh 的 goimports 路径里 ⇒ 严格逐字节比较成立。）
#
#   · router.go ⇄ tools/templates/router.go.tmpl
#     同上；模板已按 goimports -local 的分组形态对齐（gen.sh 在 cp 之后还会跑
#     goimports -local ⇒ 模板若不留空行，严格 cmp 会恒假红）。
#
#   · idl/routes.meta.json ⇄ pkg/routemeta/routes.meta.json
#     后者是 go:embed 的运行时副本（契约闸 routemeta.Match 的依据）。漂移 ⇒
#     契约闸认不出路由 ⇒ 真路由落 SPA/静态兜底 ⇒ **返 404**
#     （gen.sh 注释记着实测：副本 168 条 vs 真相源 185 条 ⇒ 15 条真路由全 404）。
#     此前唯一做这个 cmp 的 tools/gates_static.sh 既不在 make check 也不在 CI。
gates:
	@cmp -s main.go tools/templates/main.go.tmpl || { 		echo "main.go 与 tools/templates/main.go.tmpl 不一致（gen.sh 会用模板覆盖 main.go）"; 		echo "修法：把改动同步进模板，或从模板重生成 main.go"; exit 1; }
	@cmp -s router.go tools/templates/router.go.tmpl || { 		echo "router.go 与 tools/templates/router.go.tmpl 不一致（gen.sh 会用模板覆盖 router.go）"; 		echo "修法：把改动同步进模板，或从模板重生成 router.go"; exit 1; }
	@cmp -s idl/routes.meta.json pkg/routemeta/routes.meta.json || { 		echo "idl/routes.meta.json 与 pkg/routemeta/routes.meta.json 不一致"; 		echo "后果：契约闸 routemeta.Match 认不出路由 ⇒ 真路由落 SPA 兜底返 404"; 		echo "修法：cp idl/routes.meta.json pkg/routemeta/routes.meta.json（或跑 ./tools/gen.sh）"; exit 1; }
	@echo "gates: 生成物一致性 OK"

# ── MCP 机器可读工具清单（issue #26）─────────────────────────────────────
#
# docs/mcp-tools.json 是**入库产物**：由 pkg/mcp 的运行时注册表现算，
# 与 tools/list 逐字段一致（name / description / inputSchema）。
#
# ⚠ **这是生成动作，不是检查动作** ⇒ 不进 make check 的前置链。
#   门禁在 pkg/mcp 的 TestManifestMatchesCommittedFile（跑在 make test ⇒ CI 门禁）：
#   入库文件与现算结果按**字节**比对 ⇒ 改了工具没重生成即判红。
#
# GOWORK=off：多仓工作区根有 go.work，否则 go 报
# "directory prefix . does not contain modules" 假失败（CI 单仓检出时无此影响）。
mcp-manifest:
	@GOWORK=off go run ./tools/mcpmanifest -out docs/mcp-tools.json

check: vet test fmt lint version-check diff-gate deps-check gates

changelog:
	@./scripts/gen-changelog.sh

docker:
	CGO_ENABLED=0 docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg GIT_COMMIT=$(GIT_COMMIT) \
		--build-arg GIT_BRANCH=$(GIT_BRANCH) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t kubuddy:$(VERSION) .

clean:
	rm -rf bin
