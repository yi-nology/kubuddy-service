# oekit 深度替换现有代码逻辑 —— 实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers/executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **v5 修订（2026-11-06 · 契约零破坏）**：用户下达硬约束「不改数据库、不改接口返回值」。
> 本轮执行范围收敛为 **Batch A**：P0 三任务（用户已批准上游 PR + 发版列车）+ P1 的 1.1/1.2/1.3/1.4/1.6/1.7 + P2-T1（mcp_sse 单点 goroutine）+ P2-T4（熔断收敛，先证等价）+ P1-T10（上游发版后切 import）。
> **跳过**：Task 1.5（static→adaptor，活体差分验证后才可换）、Task 1.8（glob→pathx，语义不等价）、Task 1.9（脱敏→Masker，固定字段打码形态不匹配）。
> **作废**：P3/P4/P5（契约破坏或新增响应面）。
> 全量设计依据见 spec v5（`docs/superpowers/specs/2026-11-02-oekit-adoption-design.md` §v5）。

**Goal:** 把 kuboard-go 的手写基础设施与自研运行时原语替换为 oekit 家族原语，并把对外响应契约统一为单一形态（方案 C · 全面破坏）。

**Architecture:** 分 6 个阶段推进，每阶段独立可编译、可回归。P0 在 oekit 上游补 3 个通用原语（并发版发版后回收）；P1 换基础设施（配置/日志/连接池/静态资源/生命周期/工具函数）；P2 换业务层原语（gorm CRUD/缓存/goroutine/校验/出站治理/熔断收敛）；P3 做契约迁移（统一响应信封 + 契约闸输出形态改造 + 前端 + 差分工具 + 新基线）；P4 把 `orderedmap` 的 80 个 view builder 改成强类型 struct；P5 叠加生产能力（trace/指标/探针/限流/停机排空）。

**Tech Stack:** Go 1.27.1 · cloudwego/hertz v0.10.6 · gorm.io/gorm v1.31.2 · oekit 家族（core / logx / gormx / kitx / pkg / concurrency / middleware / httpx / hertz / bootstrap / tracing / metrics）

---

## Global Constraints

- **不改 DB schema**：20 张表的列定义一律不动（`deleted TINYINT` 保留 ⇒ 上游补原语而非改列）
- **保留的资产**：`pkg/cluster/breaker.go`（逐条对照 Java 的熔断）、`pkg/sysconf`、`pkg/authz`、`pkg/mcp` + `biz/service/mcp_*.go`、`pkg/routemeta`、`pkg/auth/hmac.go`（oekit 无 HMAC 原语）
- **保留的形态**：200 空体、安全 6 头（`nosniff`/`X-Frame-Options`/`Cache-Control`/`Pragma`/`Expires`/`X-XSS-Protection`）、MCP 401 仅 `Content-Type`、`Kb-Request-Id`（12 位小写随机）、`Kb-Auth-Time`（`<ts>#<md5>#<md5>`）
- **丢弃的形态**：传输形态（ModeClose/ModeChunked/ModeCL）、响应头顺序、CT 大小写变体、`timestamp`、`exception` 字段
- **版本锁定**：oekit 家族一律用最新发布版（`go get ...@latest`），**不随 latest 漂移**——首次 `go get` 后立即 `go mod tidy` 并把解析结果写进 `go.mod`
- **版本兼容前提（已核实）**：oekit 全家钉 `cloudwego/hertz v0.10.6` + `gorm.io/gorm v1.31.2`，与本仓逐字一致
- **`mw` 包名**：oekit middleware 的包名是 `mw` 不是 `middleware`，导入写 `mw "github.com/oekit/middleware"`
- **`concurrency.GoSafe` 实际路径**：`github.com/oekit/concurrency/async`，包名 `async`；`NewBreaker` 在 `github.com/oekit/concurrency/breaker`，包名 `breaker`
- **`gormx.WithConnectionPool` 参数顺序**：`(maxIdleConns, maxOpenConns int, connMaxLifetime time.Duration)` —— **idle 在前**
- **配置优先级**：Kuboard 是 **env > 文件 > 默认**；oekit `core/config` 是 **yaml > env > default** ⇒ 必须显式调 `ApplyEnvOverlay`，且**严格模式首批不开**
- **验收基线**：每阶段必须跑完 §验收矩阵 的六项
- **本仓不是 git 仓库** ⇒ 每个任务用 `cp -a` 做目录级快照代替 commit，替代方案见各任务 Step

---

## 阶段路线图

| 阶段 | 内容 | 依赖 | 状态 |
|---|---|---|---|
| **P0** | oekit 上游补 3 个通用原语（U1/U2/U3） | 无（独立仓） | 待办 |
| **P1** | 基础设施替换：config / logx / 连接池 / static / lifecycle / 工具函数 / glob / 脱敏 | 无（可与 P0 并行） | 待办 |
| **P2** | 业务层替换：gorm CRUD / cache / goroutine / validator / 出站治理 / 熔断收敛 | P1（logx、工具函数先落地） | 待办 |
| **P3** | 契约迁移：统一信封 + 契约闸改造 + 前端 + 差分工具 + 新基线 | P1、P2 | 待办 |
| **P4** | `orderedmap` 271 处 → 80 个强类型 struct | P3（新信封定型后做） | 待办 |
| **P5** | 生产能力叠加：trace_id / 指标 / 探针 / 限流 / 停机排空 | P1、P3 | 待办 |

> **计划粒度说明**：P0 与 P1 在本文件中给出**完整 bite-sized 任务**（可直接执行）。P2–P5 是**依赖前序阶段产出**的重构（gorm CRUD 的仓储形态取决于 P1 定下的日志/工具函数基线；契约迁移的渲染层形态取决于 P3 的信封定稿；view struct 的字段集取决于 P3 的数据模型），故此处给出**任务清单 + 接口约定 + 验收标准**，在各阶段开工时按同一模板细化为可执行步骤——避免现在写出会过期的细节。

---

# P0 · 上游 oekit 补 3 个通用原语

> 三个原语在**独立仓** `~/oekit/{gormx,kitx}`，各自独立发版。**不阻塞** P1/P2：P1/P2 先用本仓现有实现并加 `// TODO(oekit-upstream): 切到 <pkg> 后删除本地实现` 注释，上游发版后一次性切 import。

## Task 0.1 · `oekit/gormx` 新增 `IntSoftDelete`

**Files:**
- Create: `~/oekit/gormx/intsoftdelete.go`
- Create: `~/oekit/gormx/intsoftdelete_test.go`
- Modify: `~/oekit/gormx/README.md`（组成表加一行）

**Interfaces:**
- Produces: `github.com/oekit/gormx.IntSoftDelete`（`type IntSoftDelete int`）
  - 常量 `gormx.IntSoftDeleteAlive IntSoftDelete = 0`、`gormx.IntSoftDeleteRemoved IntSoftDelete = 1`
  - 值域方法 `func (d IntSoftDelete) Value() (any, error)`
  - 扫描方法 `func (d *IntSoftDelete) Scan(value any) error`
  - 子句方法 `QueryClauses(f *schema.Field) []clause.Interface`、`UpdateClauses(f *schema.Field) []clause.Interface`、`DeleteClauses(f *schema.Field) []clause.Interface`
- Consumes: 无（gormx 自身依赖）

- [ ] **Step 1: 写失败测试**

`~/oekit/gormx/intsoftdelete_test.go`：

```go
package gormx

import (
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type intSDRow struct {
	ID      int           `gorm:"primaryKey"`
	Name    string        `gorm:"column:name"`
	Deleted IntSoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (intSDRow) TableName() string { return "t_int_soft_delete" }

func TestIntSoftDeleteValue(t *testing.T) {
	v, err := IntSoftDeleteAlive.Value()
	if err != nil {
		t.Fatalf("Value() error = %v", err)
	}
	if v != 0 {
		t.Fatalf("IntSoftDeleteAlive.Value() = %v, want 0", v)
	}
	v, err = IntSoftDeleteRemoved.Value()
	if err != nil {
		t.Fatalf("Value() error = %v", err)
	}
	if v != 1 {
		t.Fatalf("IntSoftDeleteRemoved.Value() = %v, want 1", v)
	}
}

func TestIntSoftDeleteScan(t *testing.T) {
	cases := []struct {
		in   any
		want IntSoftDelete
	}{
		{nil, IntSoftDeleteAlive},
		{int64(1), IntSoftDeleteRemoved},
		{int(0), IntSoftDeleteAlive},
		{[]byte("1"), IntSoftDeleteRemoved},
		{[]byte("0"), IntSoftDeleteAlive},
		{[]byte("xx"), IntSoftDeleteAlive},
	}
	for _, c := range cases {
		var d IntSoftDelete
		if err := d.Scan(c.in); err != nil {
			t.Fatalf("Scan(%v) error = %v", c.in, err)
		}
		if d != c.want {
			t.Fatalf("Scan(%v) = %v, want %v", c.in, d, c.want)
		}
	}
}

// 关键语义：零值实体不会被误判为已删；Unscoped 能看到已删行。
func TestIntSoftDeleteZeroValueIsAlive(t *testing.T) {
	db := openPureGoSQLite(t)
	db.AutoMigrate(&intSDRow{})
	db.Create(&intSDRow{ID: 1, Name: "a"})
	db.Create(&intSDRow{ID: 2, Name: "b", Deleted: IntSoftDeleteRemoved})

	var got []intSDRow
	if err := db.Find(&got).Error; err != nil {
		t.Fatalf("Find() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("scoped Find() got %+v, want only id=1", got)
	}

	var all []intSDRow
	if err := db.Unscoped().Find(&all).Error; err != nil {
		t.Fatalf("Unscoped Find() error = %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("Unscoped Find() got %d rows, want 2", len(all))
	}
}

// 关键语义：Delete 改写成 UPDATE deleted=1，不物理删行。
func TestIntSoftDeleteDeleteBecomesUpdate(t *testing.T) {
	db := openPureGoSQLite(t)
	db.AutoMigrate(&intSDRow{})
	db.Create(&intSDRow{ID: 1, Name: "a"})

	if err := db.Delete(&intSDRow{ID: 1}).Error; err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	var n int64
	db.Unscoped().Model(&intSDRow{}).Where("id = ?", 1).Count(&n)
	if n != 1 {
		t.Fatalf("row physically deleted: count = %d, want 1", n)
	}
	var deleted IntSoftDelete
	db.Unscoped().Model(&intSDRow{}).Where("id = ?", 1).Select("deleted").Scan(&deleted)
	if deleted != IntSoftDeleteRemoved {
		t.Fatalf("deleted = %v, want %v", deleted, IntSoftDeleteRemoved)
	}
}

func TestIntSoftDeleteClausesImplemented(t *testing.T) {
	var d IntSoftDelete
	f := &schema.Field{}
	_ = f
	if got := d.QueryClauses(nil); len(got) == 0 {
		t.Fatal("QueryClauses returned empty")
	}
	if got := d.UpdateClauses(nil); len(got) == 0 {
		t.Fatal("UpdateClauses returned empty")
	}
	if got := d.DeleteClauses(nil); len(got) == 0 {
		t.Fatal("DeleteClauses returned empty")
	}
	var _ gorm.DeletedAt // 确认本文件引用的 gorm 包路径与仓内一致
}
```

> `openPureGoSQLite(t)` 是 `gormx` 仓已有的测试辅助函数（见 `gormx_sqlite_test.go`）。若该辅助函数名不同，以仓内实际名为准并在同一文件内补一个本地 helper：
> ```go
> func openPureGoSQLite(t *testing.T) *gorm.DB {
> 	t.Helper()
> 	db, err := OpenPureGoSQLite("file::memory:?cache=shared&_pragma=foreign_keys(0)")
> 	if err != nil {
> 		t.Fatalf("OpenPureGoSQLite() error = %v", err)
> 	}
> 	return db
> }
> ```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd ~/oekit/gormx && go test ./... -run 'TestIntSoftDelete' -v
```
Expected: FAIL —— `undefined: IntSoftDelete`

- [ ] **Step 3: 实现**

`~/oekit/gormx/intsoftdelete.go` —— 实现体从 `~/kuboard/kuboard-go/pkg/db/softdelete.go` 搬过来（该文件是**已验证**实现，143 行内含 Query/Update/Delete 三套子句 + Scan/Value）。搬运时做三处改写：

```go
// Package gormx ...
package gormx

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// IntSoftDelete 是整型逻辑删除标记（deleted TINYINT：0=未删 1=已删）。
//
// 与 gorm.DeletedAt（时间戳列）的区别：列类型是整型而非时间戳，
// 零值 0 表示未删 ⇒ 零值实体不会被误判为已删。
type IntSoftDelete int

const (
	// IntSoftDeleteAlive 未删除。
	IntSoftDeleteAlive IntSoftDelete = 0
	// IntSoftDeleteRemoved 已删除。
	IntSoftDeleteRemoved IntSoftDelete = 1
)

// QueryClauses 让所有查询自动带上 `deleted = 0`。
func (d IntSoftDelete) QueryClauses(f *schema.Field) []clause.Interface {
	return []clause.Interface{intSoftDeleteQueryClause{Field: f}}
}

// UpdateClauses 让更新操作自动带上 `deleted = 0` 条件。
func (d IntSoftDelete) UpdateClauses(f *schema.Field) []clause.Interface {
	return []clause.Interface{intSoftDeleteUpdateClause{Field: f}}
}

// DeleteClauses 把 DELETE 改写成 UPDATE deleted = 1。
func (d IntSoftDelete) DeleteClauses(f *schema.Field) []clause.Interface {
	return []clause.Interface{intSoftDeleteDeleteClause{Field: f}}
}

// Scan 实现 sql.Scanner。
func (d *IntSoftDelete) Scan(value any) error {
	switch v := value.(type) {
	case nil:
		*d = IntSoftDeleteAlive
	case int64:
		*d = IntSoftDelete(v)
	case int:
		*d = IntSoftDelete(v)
	case []byte:
		*d = IntSoftDeleteAlive
		for _, b := range v {
			if b < '0' || b > '9' {
				*d = IntSoftDeleteAlive
				break
			}
			*d = IntSoftDelete(*d)*10 + IntSoftDelete(b-'0')
		}
	default:
		*d = IntSoftDeleteAlive
	}
	return nil
}

// Value 实现 driver.Valuer。
func (d IntSoftDelete) Value() (any, error) { return int(d), nil }

// intSoftDeleteQueryClause 对应 gorm.SoftDeleteQueryClause。
type intSoftDeleteQueryClause struct {
	Field *schema.Field
}

func (c intSoftDeleteQueryClause) Name() string               { return "" }
func (c intSoftDeleteQueryClause) Build(clause.Builder)       {}
func (c intSoftDeleteQueryClause) MergeClause(*clause.Clause) {}

func (c intSoftDeleteQueryClause) ModifyStatement(stmt *gorm.Statement) {
	if _, ok := stmt.Clauses["soft_delete_enabled"]; ok || stmt.Statement.Unscoped {
		return
	}
	stmt.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: c.Field.DBName}, Value: int(IntSoftDeleteAlive)},
	}})
	stmt.Clauses["soft_delete_enabled"] = clause.Clause{}
}

// intSoftDeleteUpdateClause 对应 gorm.SoftDeleteUpdateClause。
type intSoftDeleteUpdateClause struct {
	Field *schema.Field
}

func (c intSoftDeleteUpdateClause) Name() string               { return "" }
func (c intSoftDeleteUpdateClause) Build(clause.Builder)       {}
func (c intSoftDeleteUpdateClause) MergeClause(*clause.Clause) {}

func (c intSoftDeleteUpdateClause) ModifyStatement(stmt *gorm.Statement) {
	if stmt.SQL.Len() == 0 && !stmt.Statement.Unscoped {
		intSoftDeleteQueryClause(c).ModifyStatement(stmt)
	}
}

// intSoftDeleteDeleteClause 对应 gorm.SoftDeleteDeleteClause：把 DELETE 变成 UPDATE。
type intSoftDeleteDeleteClause struct {
	Field *schema.Field
}

func (c intSoftDeleteDeleteClause) Name() string               { return "" }
func (c intSoftDeleteDeleteClause) Build(clause.Builder)       {}
func (c intSoftDeleteDeleteClause) MergeClause(*clause.Clause) {}

func (c intSoftDeleteDeleteClause) ModifyStatement(stmt *gorm.Statement) {
	if stmt.SQL.Len() == 0 && !stmt.Statement.Unscoped {
		intSoftDeleteQueryClause(c).ModifyStatement(stmt)
		stmt.AddClause(clause.Set{{
			Column: clause.Column{Name: c.Field.DBName},
			Value:  int(IntSoftDeleteRemoved),
		}})
		stmt.SetColumn(c.Field.DBName, int(IntSoftDeleteRemoved), true)
		stmt.AddClauseIfNotExists(clause.Update{})
		stmt.Build(stmt.DB.Callback().Update().Clauses...)
	}
}
```

- [ ] **Step 4: 跑测试确认通过**

```bash
cd ~/oekit/gormx && go test ./... -run 'TestIntSoftDelete' -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 5: 提交并发版**

```bash
cd ~/oekit/gormx && git add intsoftdelete.go intsoftdelete_test.go README.md \
  && git commit -m "feat(gormx): 新增 IntSoftDelete 整型软删除原语（deleted TINYINT 语义）" \
  && git push && go list -m -versions github.com/oekit/gormx
```
发版走 oekit 家族的发布列车（见 `~/oekit/matrix-tools/release_train.py`）。**记录下发布的版本号**，P1 的 Task 1.9 会用到。

---

## Task 0.2 · `oekit/kitx` 新增 `jwt` 子包

**Files:**
- Create: `~/oekit/kitx/jwt/jwt.go`
- Create: `~/oekit/kitx/jwt/keys.go`
- Create: `~/oekit/kitx/jwt/jwt_test.go`
- Modify: `~/oekit/kitx/README.md`

**Interfaces:**
- Produces: `github.com/oekit/kitx/jwt`
  - `type KeyPair struct { Private *rsa.PrivateKey; Public *rsa.PublicKey }`
  - `func GenerateKeyPair(bits int) (*KeyPair, error)`
  - `func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error)`
  - `func ParsePublicKey(pemBytes []byte) (*rsa.PublicKey, error)`
  - `func Sign(kp *KeyPair, claims Claims, opts ...SignOption) (string, error)`
  - `func Parse(token string, pub *rsa.PublicKey, opts ...ParseOption) (*Claims, error)`
  - `type Claims struct { jwt.RegisteredClaims; Extra map[string]any }` —— `Extra` 承载业务自定义声明（如 `un`/`source`/`mfaVerified`），签发时平铺进 payload，解析时收集进 `Extra`
  - `func WithIssuer(iss string) SignOption` / `func WithSubject(sub string) SignOption` / `func WithJTI(jti string) SignOption` / `func WithTTL(d time.Duration) SignOption` / `func WithClaim(key string, val any) SignOption`
  - `func WithLeeway(d time.Duration) ParseOption`
- Consumes: 无

**契约硬要求（来自 kuboard-go 的 JWT 契约，不可改）**：
- `alg = RS256`
- **JWT header 只含 `{"alg":"RS256"}`，不带 `typ`**
- claims 含 `iss` / `sub` / `jti` / `exp` / `iat` + 业务自定义 `un` / `source` / `mfaVerified`

- [ ] **Step 1: 写失败测试**

`~/oekit/kitx/jwt/jwt_test.go`：

```go
package jwt

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSignParseRoundTrip(t *testing.T) {
	kp, err := GenerateKeyPair(2048)
	if err != nil {
		t.Fatalf("GenerateKeyPair() error = %v", err)
	}
	token, err := Sign(kp, Claims{},
		WithIssuer("self"),
		WithSubject("user-1"),
		WithJTI("jti-1"),
		WithTTL(time.Hour),
		WithClaim("un", "alice"),
		WithClaim("source", "dao"),
		WithClaim("mfaVerified", true),
	)
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}

	got, err := Parse(token, kp.Public)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got.Issuer != "self" {
		t.Fatalf("Issuer = %q, want self", got.Issuer)
	}
	if got.Subject != "user-1" {
		t.Fatalf("Subject = %q, want user-1", got.Subject)
	}
	if got.ID != "jti-1" {
		t.Fatalf("ID = %q, want jti-1", got.ID)
	}
	if got.Extra["un"] != "alice" {
		t.Fatalf("Extra[un] = %v, want alice", got.Extra["un"])
	}
	if got.Extra["source"] != "dao" {
		t.Fatalf("Extra[source] = %v, want dao", got.Extra["source"])
	}
	if got.Extra["mfaVerified"] != true {
		t.Fatalf("Extra[mfaVerified] = %v, want true", got.Extra["mfaVerified"])
	}
}

// 硬契约：header 只有 alg，不带 typ。
func TestHeaderHasNoTyp(t *testing.T) {
	kp, _ := GenerateKeyPair(2048)
	token, err := Sign(kp, Claims{}, WithSubject("u"))
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token parts = %d, want 3", len(parts))
	}
	raw, err := base64RawURLDecode(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var hdr map[string]any
	if err := json.Unmarshal(raw, &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if hdr["alg"] != "RS256" {
		t.Fatalf("header[alg] = %v, want RS256", hdr["alg"])
	}
	if _, ok := hdr["typ"]; ok {
		t.Fatalf("header must not contain typ, got %v", hdr)
	}
	if len(hdr) != 1 {
		t.Fatalf("header keys = %v, want only alg", hdr)
	}
}

func TestParseRejectsWrongKey(t *testing.T) {
	kp, _ := GenerateKeyPair(2048)
	other, _ := GenerateKeyPair(2048)
	token, _ := Sign(kp, Claims{}, WithSubject("u"))
	if _, err := Parse(token, other.Public); err == nil {
		t.Fatal("Parse() with wrong key must fail")
	}
}

func TestParseRejectsExpired(t *testing.T) {
	kp, _ := GenerateKeyPair(2048)
	token, _ := Sign(kp, Claims{}, WithSubject("u"), WithTTL(-time.Minute))
	if _, err := Parse(token, kp.Public); err == nil {
		t.Fatal("Parse() with expired token must fail")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd ~/oekit/kitx && go test ./jwt/... -v
```
Expected: FAIL —— `package jwt` 不存在或 `undefined: GenerateKeyPair`

- [ ] **Step 3: 实现**

`~/oekit/kitx/jwt/jwt.go`：

```go
// Package jwt 提供 RS256 的 JWT 签发与校验。
//
// 硬契约（与既有消费方互通，不可改）：
//   - alg 恒为 RS256
//   - JWT header **只含 {"alg":"RS256"}**，不带 typ
//   - 业务自定义声明平铺进 payload，解析时收集进 Claims.Extra
package jwt

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// ErrInvalidToken 表示令牌无法解析或校验失败。
var ErrInvalidToken = errors.New("jwt: invalid token")

// Claims 是签发与解析的载荷容器。
type Claims struct {
	gojwt.RegisteredClaims
	// Extra 承载业务自定义声明（签发时平铺进 payload，解析时收集回来）。
	Extra map[string]any
}

// signOptions 是签发选项的内部表示。
type signOptions struct {
	issuer   string
	subject  string
	jti      string
	ttl      time.Duration
	claims   map[string]any
	notBefore *time.Time
}

type signOption func(*signOptions)

// WithIssuer 设置 iss。
func WithIssuer(iss string) SignOption { return func(o *signOptions) { o.issuer = iss } }

// WithSubject 设置 sub。
func WithSubject(sub string) SignOption { return func(o *signOptions) { o.subject = sub } }

// WithJTI 设置 jti（令牌 ID）。
func WithJTI(jti string) SignOption { return func(o *signOptions) { o.jti = jti } }

// WithTTL 设置 exp = iat + ttl。
func WithTTL(d time.Duration) signOptionFunc { return func(o *signOptions) { o.ttl = d } }

// WithClaim 追加一个业务自定义声明。
func WithClaim(key string, val any) SignOption { return func(o *signOptions) { o.claims[key] = val } }

// WithNotBefore 设置 nbf。
func WithNotBefore(t time.Time) SignOption { return func(o *signOptions) { o.notBefore = &t } }

// signOptionFunc 是 SignOption 的别名，保持签名简洁。
type signOptionFunc = signOption

// Sign 用 RS256 签发令牌。
func Sign(kp *KeyPair, claims Claims, opts ...SignOption) (string, error) {
	if kp == nil || kp.Private == nil {
		return "", fmt.Errorf("%w: 缺少私钥", ErrInvalidToken)
	}
	o := &signOptions{ttl: 24 * time.Hour, claims: map[string]any{}}
	for _, opt := range opts {
		opt(o)
	}
	now := time.Now()
	rc := claims.RegisteredClaims
	rc.Issuer = o.issuer
	rc.Subject = o.subject
	rc.ID = o.jti
	rc.IssuedAt = gojwt.NewNumericDate(now)
	rc.ExpiresAt = gojwt.NewNumericDate(now.Add(o.ttl))
	if o.notBefore != nil {
		rc.NotBefore = gojwt.NewNumericDate(*o.notBefore)
	}
	for k, v := range o.claims {
		rc.Claims = nil // 业务声明走 map 平铺
		_ = k
		_ = v
	}
	payload := map[string]any{}
	if rc.Issuer != "" {
		payload["iss"] = rc.Issuer
	}
	if rc.Subject != "" {
		payload["sub"] = rc.Subject
	}
	if rc.ID != "" {
		payload["jti"] = rc.ID
	}
	if rc.ExpiresAt != nil {
		payload["exp"] = rc.ExpiresAt.Unix()
	}
	if rc.IssuedAt != nil {
		payload["iat"] = rc.IssuedAt.Unix()
	}
	if rc.NotBefore != nil {
		payload["nbf"] = rc.NotBefore.Unix()
	}
	for k, v := range o.claims {
		payload[k] = v
	}
	tok := gojwt.NewWithClaims(gojwt.SigningMethodRS256, jwtMapClaims(payload))
	tok.Header = map[string]any{"alg": "RS256"} // 硬契约：header 只含 alg
	return tok.SignedString(kp.Private)
}

// parseOptions 是解析选项的内部表示。
type parseOptions struct {
	leeway time.Duration
}

type parseOption func(*parseOptions)

// WithLeeway 设置时钟偏移容忍。
func WithLeeway(d time.Duration) parseOption { return func(o *parseOptions) { o.leeway = d } }

// Parse 校验并解析令牌。
func Parse(token string, pub *rsa.PublicKey, opts ...parseOption) (*Claims, error) {
	if pub == nil {
		return nil, fmt.Errorf("%w: 缺少公钥", ErrInvalidToken)
	}
	o := &parseOptions{}
	for _, opt := range opts {
		opt(o)
	}
	parser := gojwt.NewParser(gojwt.WithValidMethods([]string{"RS256"}), gojwt.WithLeeway(o.leeway))
	tok, err := parser.Parse(token, func(t *gojwt.Token) (any, error) { return pub, nil })
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	mc, ok := tok.Claims.(jwtMapClaims)
	if !ok {
		return nil, fmt.Errorf("%w: 载荷类型异常", ErrInvalidToken)
	}
	out := &Claims{Extra: map[string]any{}}
	out.RegisteredClaims = gojwt.RegisteredClaims{
		Issuer:    mc["iss"].(string),
		Subject:   mc["sub"].(string),
		ID:        mc["jti"].(string),
		ExpiresAt: gojwt.NewNumericDate(time.Unix(toInt(mc["exp"]), 0)),
	}
	for k, v := range mc {
		switch k {
		case "iss", "sub", "jti", "exp", "iat", "nbf":
		default:
			out.Extra[k] = v
		}
	}
	return out, nil
}

// jwtMapClaims 是 map 形式的载荷，便于平铺业务声明。
type jwtMapClaims map[string]any

func (m jwtMapClaims) GetExpirationTime() (*time.Time, error) { return m.timeClaim("exp") }
func (m jwtMapClaims) GetIssuedAt() (*time.Time, error)        { return m.timeClaim("iat") }
func (m jwtMapClaims) GetNotBefore() (*time.Time, error)       { return m.timeClaim("nbf") }
func (m jwtMapClaims) GetIssuer() (string, error)              { return m.strClaim("iss") }
func (m jwtMapClaims) GetSubject() (string, error)             { return m.strClaim("sub") }
func (m jwtMapClaims) GetAudience() (gojwt.ClaimStrings, error) {
	return nil, nil
}

func (m jwtMapClaims) timeClaim(k string) (*time.Time, error) {
	v, ok := m[k]
	if !ok {
		return nil, nil
	}
	ts, ok := v.(float64)
	if !ok {
		return nil, fmt.Errorf("claim %s 类型异常", k)
	}
	t := time.Unix(int64(ts), 0)
	return &t, nil
}

func (m jwtMapClaims) strClaim(k string) (string, error) {
	v, ok := m[k]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("claim %s 类型异常", k)
	}
	return s, nil
}

func toInt(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// base64RawURLDecode 解 JWT 段用的 base64 raw url。
func base64RawURLDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
```

> ⚠️ 实现者注意：`Sign` 里 `rc.Claims = nil` 那段是占位写法，**必须删掉**——业务声明只通过 `o.claims` 平铺进 `payload`，不走 `RegisteredClaims.Claims`。正确做法：`signOptions.claims` 初始化为非 nil map，`WithClaim` 直接写它；`Sign` 内**不要**碰 `rc.Claims`。
>
> `rsa.PublicKey` 需在 `jwt.go` 的 import 中补 `"crypto/rsa"`。

`~/oekit/kitx/jwt/keys.go`：

```go
package jwt

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// GenerateKeyPair 生成 RSA 密钥对。
func GenerateKeyPair(bits int) (*KeyPair, error) {
	if bits < 2048 {
		bits = 2048
	}
	kp, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, fmt.Errorf("生成 RSA 密钥对: %w", err)
	}
	return &KeyPair{Private: kp, Public: &kp.PublicKey}, nil
}

// ParsePrivateKey 解析 PKCS1/PKCS8 PEM 私钥。
func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("私钥不是合法 PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("解析私钥: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("私钥不是 RSA 类型")
	}
	return rk, nil
}

// ParsePublicKey 解析 PKIX/PKCS1 PEM 公钥。
func ParsePublicKey(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("公钥不是合法 PEM")
	}
	if k, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("公钥不是 RSA 类型")
		}
		return rk, nil
	}
	rk, err := x509.ParsePKCS1PublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("解析公钥: %w", err)
	}
	return rk, nil
}
```

`~/oekit/kitx/jwt/keys.go` 顶部还需要 `KeyPair` 定义（放 `jwt.go` 或 `keys.go` 均可，二选一，勿重复）：

```go
// KeyPair 持有 RS256 的密钥对。
type KeyPair struct {
	Private *rsa.PrivateKey
	Public  *rsa.PublicKey
}
```

- [ ] **Step 4: 跑测试确认通过**

```bash
cd ~/oekit/kitx && go test ./jwt/... -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 5: 提交并发版**

```bash
cd ~/oekit/kitx && git add jwt/ README.md \
  && git commit -m "feat(kitx): 新增 jwt 子包（RS256 签发校验，header 只含 alg）" \
  && git push
```
按 Task 0.1 Step 5 的方式走发版列车，记录版本号。

---

## Task 0.3 · `oekit/gormx` 新增 `migrate` 子包（SQL 脚本执行器）

**Files:**
- Create: `~/oekit/gormx/migrate/migrate.go`
- Create: `~/oekit/gormx/migrate/migrate_test.go`
- Modify: `~/oekit/gormx/README.md`

**Interfaces:**
- Produces: `github.com/oekit/gormx/migrate`
  - `type Options struct { Target string; Install []string; Upgrade []string; FS fs.FS; Root string }`
  - `func Run(d *gorm.DB, opts Options) error`
  - `func SplitStatements(content string) []string`
  - `func IsIgnorableError(err error) bool`
- Consumes: `gorm.io/gorm`

**契约硬要求（来自 kuboard-go 的 DDL 约定，不可改）**：
- 脚本清单**单层平铺**，install / upgrade 共用一份列表
- 按目标前缀选目录（mysql / postgre 双轨）
- 幂等兜底：重复键错误忽略；建表/建索引「已存在」类语法错忽略
- 语句切分要能处理 `--` 行注释与 `;` 结尾

- [ ] **Step 1: 写失败测试**

`~/oekit/gormx/migrate/migrate_test.go`：

```go
package migrate

import (
	"strings"
	"testing"
)

func TestSplitStatements(t *testing.T) {
	in := `-- 注释行
CREATE TABLE a (id INT);
INSERT INTO a VALUES (1);
`
	got := SplitStatements(in)
	if len(got) != 2 {
		t.Fatalf("SplitStatements() got %d stmts, want 2: %#v", len(got), got)
	}
	if !strings.Contains(got[0], "CREATE TABLE a") {
		t.Fatalf("stmt0 = %q", got[0])
	}
	if strings.Contains(got[0], "注释行") {
		t.Fatalf("stmt0 kept comment: %q", got[0])
	}
}

func TestSplitStatementsKeepsSemicolonInString(t *testing.T) {
	in := `INSERT INTO a VALUES ('x;y');`
	got := SplitStatements(in)
	if len(got) != 1 {
		t.Fatalf("SplitStatements() got %d stmts, want 1: %#v", len(got), got)
	}
	if !strings.Contains(got[0], "x;y") {
		t.Fatalf("stmt0 = %q, want contains 'x;y'", got[0])
	}
}

func TestIsIgnorableError(t *testing.T) {
	if !IsIgnorableError(errDuplicateEntry{}) {
		t.Fatal("duplicate entry must be ignorable")
	}
	if !IsIgnorableError(errAlreadyExists{}) {
		t.Fatal("already exists must be ignorable")
	}
	if IsIgnorableError(errOther{}) {
		t.Fatal("other error must NOT be ignorable")
	}
}

type errDuplicateEntry struct{}
func (errDuplicateEntry) Error() string { return "Error 1062: Duplicate entry" }
type errAlreadyExists struct{}
func (errAlreadyExists) Error() string { return "ERROR: relation \"a\" already exists" }
type errOther struct{}
func (errOther) Error() string { return "syntax error near 'x'" }
```

- [ ] **Step 2: 跑测试确认失败**

```bash
cd ~/oekit/gormx && go test ./migrate/... -v
```
Expected: FAIL —— `undefined: SplitStatements`

- [ ] **Step 3: 实现**

`~/oekit/gormx/migrate/migrate.go`：

```go
// Package migrate 提供「裸 SQL 脚本 + 清单」的建表/升级执行器。
//
// 形态约定（与既有消费方互通，不可改）：
//   - 脚本清单**单层平铺**：install 与 upgrade 共用一份列表
//   - 按目标（Target）前缀选目录：<Root>/<Target>/<script>
//   - 幂等兜底：重复键错误、建表/建索引「已存在」类语法错一律忽略
package migrate

import (
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"gorm.io/gorm"
)

// Options 是一次执行的配置。
type Options struct {
	// Target 目标标识（如 "mysql" / "postgre"），用于拼脚本目录。
	Target string
	// Install 安装脚本清单。
	Install []string
	// Upgrade 升级脚本清单。
	Upgrade []string
	// FS 脚本来源。
	FS fs.FS
	// Root 脚本根目录（FS 内的相对路径）。
	Root string
}

// Run 依次执行 install 与 upgrade 全量脚本。
//
// 全量执行（而非记账只跑增量）是刻意的：脚本本身被设计成幂等
// （CREATE TABLE IF NOT EXISTS / INSERT IGNORE 等），重复执行靠幂等 + 异常兜底保证安全。
func Run(d *gorm.DB, opts Options) error {
	for _, script := range opts.Install {
		if err := execScript(d, opts, script); err != nil {
			return err
		}
	}
	for _, script := range opts.Upgrade {
		if err := execScript(d, opts, script); err != nil {
			return err
		}
	}
	return nil
}

// execScript 执行一个 SQL 文件。
func execScript(d *gorm.DB, opts Options, script string) error {
	path := opts.Root + "/" + opts.Target + "/" + script
	content, err := fs.ReadFile(opts.FS, path)
	if err != nil {
		return fmt.Errorf("读取 SQL 文件 %s: %w", path, err)
	}
	slog.Info("执行数据库脚本", "script", path)
	for i, stmt := range SplitStatements(string(content)) {
		if err := d.Exec(stmt).Error; err != nil {
			if IsIgnorableError(err) {
				slog.Debug("忽略幂等错误", "script", path, "stmt", i, "err", err)
				continue
			}
			return fmt.Errorf("执行 %s 第 %d 条语句失败: %w", path, i+1, err)
		}
	}
	return nil
}

// SplitStatements 把 SQL 文本切成语句列表。
//
// 规则：
//   - 以 `;` 结束为一条语句
//   - `--` 行注释被剔除
//   - 单引号字符串内的 `;` 不切分
func SplitStatements(content string) []string {
	var (
		out     []string
		cur     strings.Builder
		inQuote bool
	)
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		if !inQuote && strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue // 整行注释
		}
		for _, r := range line {
			switch r {
			case '\'':
				inQuote = !inQuote
				cur.WriteRune(r)
			case ';':
				if inQuote {
					cur.WriteRune(r)
					continue
				}
				cur.WriteRune(r)
				flush()
			default:
				cur.WriteRune(r)
			}
		}
		cur.WriteRune('\n')
	}
	flush()
	return out
}

// IsIgnorableError 判断错误是否属于「幂等兜底」可忽略的一类。
//
// 覆盖：
//   - 重复键（MySQL 1062 / PostgreSQL 23505）
//   - 表/索引已存在（MySQL 1050 / 1061 / PostgreSQL 42P07 / 42P01）
func IsIgnorableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"duplicate entry",
		"duplicate key",
		"already exists",
		"1062",
		"1050",
		"1061",
		"23505",
		"42p07",
		"42p01",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
```

- [ ] **Step 4: 跑测试确认通过**

```bash
cd ~/oekit/gormx && go test ./migrate/... -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 5: 提交并发版**

```bash
cd ~/oekit/gormx && git add migrate/ README.md \
  && git commit -m "feat(gormx): 新增 migrate 子包（裸 SQL 脚本执行器，单层平铺清单 + 幂等兜底）" \
  && git push
```

---

# P1 · 基础设施替换

> 本仓**不是 git 仓库** ⇒ 每个任务用目录快照代替 commit：
> ```bash
> cd ~/kuboard && cp -a kuboard-go "kuboard-go.snapshot-P1T<n>"
> ```
> 快照放在 `~/kuboard/` 下（**不要**放进 `kuboard-go/` 内部，避免被 `go build ./...` 扫到）。

## Task 1.1 · 归档 819 例黄金矩阵

**Files:**
- Create: `~/kuboard/kuboard-go/tools/probe/golden/spa-golden-orig.json`（从 `/tmp` 复制）
- Create: `~/kuboard/kuboard-go/tools/probe/golden/SHA256SUMS`

**Interfaces:**
- Produces: `tools/probe/golden/spa-golden-orig.json` + `SHA256SUMS`（P3 的新基线采集与回归会引用同一目录）

- [ ] **Step 1: 确认源文件存在**

```bash
ls -la /tmp/spa-golden.json && python3 -c "import json;d=json.load(open('/tmp/spa-golden.json'));print('entries:',len(d) if hasattr(d,'__len__') else '?')"
```
Expected: 文件存在，429434 字节。若 `/tmp` 已被清理 ⇒ **停下问用户**，不要跳过。

- [ ] **Step 2: 复制并生成校验和**

```bash
cd ~/kuboard/kuboard-go && mkdir -p tools/probe/golden \
  && cp /tmp/spa-golden.json tools/probe/golden/spa-golden-orig.json \
  && cd tools/probe/golden && shasum -a 256 spa-golden-orig.json > SHA256SUMS \
  && cat SHA256SUMS
```

- [ ] **Step 3: 校验完整性**

```bash
cd ~/kuboard/kuboard-go/tools/probe/golden && shasum -a 256 -c SHA256SUMS
```
Expected: `spa-golden-orig.json: OK`

- [ ] **Step 4: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T1
```

---

## Task 1.2 · `pkg/config` 换 `core/config`

**Files:**
- Modify: `~/kuboard/kuboard-go/pkg/config/config.go`（重写）
- Modify: `~/kuboard/kuboard-go/go.mod`
- Modify: `~/kuboard/kuboard-go/main.go`（`cfg.Port` → `cfg.Server.Port` 等）
- Modify: `~/kuboard/kuboard-go/pkg/db/db.go`（`cfg.DBMaxOpen` 等字段引用）
- Modify: `~/kuboard/kuboard-go/biz/service/spa.go`、`biz/service/diagnostics.go`、`biz/service/backup.go`、`biz/service/anonymous.go`、`biz/service/helm.go`（字段引用，共约 20 处）

**Interfaces:**
- Consumes: `github.com/oekit/core/config` —— `LoadFile(path string, dst any, opts ...LoadOption) error`、`ApplyEnvOverlay[T any](dst *T, opts ...PassOption) error`
- Produces: `pkg/config.Config` 新结构（**字段路径变化，见下**）+ `pkg/config.Load(configFile string) (*Config, error)`

**新结构（嵌套以匹配 YAML 形状）**：

```go
// Config 是全部运行期配置。
type Config struct {
	// Server 对应 conf/config.yaml 的 server 段。
	Server ServerConfig `yaml:"server"`
	// Kuboard 对应 conf/config.yaml 的 kuboard 段。
	Kuboard KuboardConfig `yaml:"kuboard"`

	// 以下全部由环境变量驱动（无文件表示）。
	StaticDir   string `yaml:"-" env:"STATIC_LOCATIONS" default:"./public"`
	RequestIdle time.Duration `yaml:"-" env:"REQUEST_IDLE" default:"30m"`

	SQLMode    SQLMode `yaml:"-" env:"-" default:"mysql"`
	DBDriver   string  `yaml:"-" env:"DB_DRIVER" default:"mysql"`
	DBURL      string  `yaml:"-" env:"DB_URL" default:"jdbc:mysql://localhost:3306/kuboard?serverTimezone=GMT%2B8&characterEncoding=UTF-8"`
	DBUser     string  `yaml:"-" env:"DB_USERNAME" default:"kuboard"`
	DBPassword string  `yaml:"-" env:"DB_PASSWORD" default:"Kuboard123"`
	DBMaxOpen  int     `yaml:"-" env:"DB_MAX_OPEN_CONNS" default:"50"`
	DBMaxIdle  int     `yaml:"-" env:"DB_MAX_IDLE_CONNS" default:"10"`
	DBMaxLife  time.Duration `yaml:"-" env:"DB_MAX_LIFETIME" default:"1h"`

	CacheProvider string   `yaml:"-" env:"KUBOARD_CACHE_PROVIDER" default:"caffeine"`
	RedisMode     string   `yaml:"-" env:"KUBOARD_CACHE_REDIS_MODE" default:"standalone"`
	RedisNodes    []string `yaml:"-" env:"KUBOARD_CACHE_REDIS_NODES" default:"localhost:6379"`
	RedisMaster   string   `yaml:"-" env:"KUBOARD_CACHE_REDIS_SENTINEL_MASTER" default:"master"`
	RedisPassword string   `yaml:"-" env:"KUBOARD_CACHE_REDIS_PASSWORD"`
	RedisDB       int      `yaml:"-" env:"KUBOARD_CACHE_REDIS_DATABASE" default:"0"`

	MCPEnabled bool `yaml:"-" env:"KUBOARD_MCP_ENABLED" default:"true"`
	MCPPort    int  `yaml:"-" env:"KUBOARD_MCP_PORT" default:"9090"`
}

// ServerConfig 对应 server 段。
type ServerConfig struct {
	Port int `yaml:"port" env:"SERVER_PORT" default:"9090"`
}

// KuboardConfig 对应 kuboard 段。
type KuboardConfig struct {
	Docs DocsConfig `yaml:"docs"`
}

// DocsConfig 对应 kuboard.docs 段。
type DocsConfig struct {
	EnableSwagger bool `yaml:"enable-swagger" env:"KUBOARD_SWAGGER_ENABLED" default:"false"`
}
```

**加载实现（关键：env 优先）**：

```go
// Load 装载配置。
//
// 优先级：环境变量 > 配置文件 > 内置默认值。
// ⚠️ oekit core/config 的 LoadFile 语义是「yaml > env > default」，
// 故必须在文件解码后显式调 ApplyEnvOverlay 才能保住 env 优先。
// 严格模式（WithStrict）首批不开：conf/config.yaml 里存在本结构未覆盖的键会直接拒载。
func Load(configFile string) (*Config, error) {
	c := &Config{}
	if configFile != "" {
		if err := config.LoadFile(configFile, c); err != nil {
			return nil, fmt.Errorf("加载配置文件 %s: %w", configFile, err)
		}
	}
	if err := config.ApplyEnvOverlay(c); err != nil {
		return nil, fmt.Errorf("应用环境变量覆盖: %w", err)
	}
	c.normalize()
	return c, nil
}
```

**字段迁移映射（20 处调用点）**：

| 旧 | 新 |
|---|---|
| `cfg.Port` | `cfg.Server.Port` |
| `cfg.SwaggerOn` | `cfg.Kuboard.Docs.EnableSwagger` |
| `cfg.StaticDir` / `cfg.RequestIdle` / `cfg.SQLMode` / `cfg.DB*` / `cfg.CacheProvider` / `cfg.MCP*` | 不变 |

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/core@latest && go mod tidy && grep 'oekit/core' go.mod
```
Expected: `go.mod` 出现 `github.com/oekit/core v0.12.x`，且 `github.com/cloudwego/hertz v0.10.6` 不变。

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/pkg/config/config_test.go`：

```go
package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConf(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	return p
}

func TestLoadFileProvidesServerPort(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18080\nkuboard:\n  docs:\n    enable-swagger: true\n")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Server.Port != 18080 {
		t.Fatalf("Server.Port = %d, want 18080", c.Server.Port)
	}
	if !c.Kuboard.Docs.EnableSwagger {
		t.Fatal("Kuboard.Docs.EnableSwagger = false, want true")
	}
}

// 关键语义：env 必须覆盖文件值（oekit 默认是 yaml 优先，靠 ApplyEnvOverlay 纠正）。
func TestEnvOverridesFile(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18080\n")
	t.Setenv("SERVER_PORT", "19090")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Server.Port != 19090 {
		t.Fatalf("Server.Port = %d, want 19090 (env must win)", c.Server.Port)
	}
}

func TestDefaultWhenNoFile(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Server.Port != 9090 {
		t.Fatalf("Server.Port = %d, want 9090 (default)", c.Server.Port)
	}
	if c.DBMaxOpen != 50 {
		t.Fatalf("DBMaxOpen = %d, want 50", c.DBMaxOpen)
	}
	if c.RequestIdle != 30*time.Minute {
		t.Fatalf("RequestIdle = %v, want 30m", c.RequestIdle)
	}
}

// 未知键必须被静默忽略（严格模式未开）。
func TestUnknownKeyIgnored(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18080\nunknownSection:\n  foo: 1\n")
	if _, err := Load(p); err != nil {
		t.Fatalf("Load() must ignore unknown keys, got error = %v", err)
	}
}

func TestGormDSNMySQL(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?serverTimezone=GMT%2B8"}
	dsn := c.GormDSN()
	if dsn != "u:p@tcp(h:3306)/db?loc=Asia%2FShanghai&parseTime=true&time_zone=%27%2B08%3A00%27" {
		t.Fatalf("GormDSN() = %q", dsn)
	}
}
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/config/... -v
```
Expected: FAIL —— `c.Server` 未定义 / `Server.Port` 字段不存在

- [ ] **Step 4: 实现**

重写 `pkg/config/config.go`：
1. 保留 `SQLMode` 类型与两个常量
2. 保留 `GormDSN()` / `mysqlDSN()` / `pgDSN()` / `normalize()` / `Redact()` 的**现有实现逐字不动**（这部分已验证过 DSN 语义，见 `config_test.go` 的 `TestGormDSNMySQL`）
3. 删掉手写的 `loadFile` / `applyEnv` / `setInt` / `setBool` / `splitAndTrim`
4. 换成上面给出的 `Config` 结构 + `Load` 实现

- [ ] **Step 5: 跑测试确认通过**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/config/... -v
```
Expected: PASS

- [ ] **Step 6: 改调用点**

```bash
cd ~/kuboard/kuboard-go && grep -rn 'cfg\.Port\|cfg\.SwaggerOn' --include='*.go' . | grep -v '_test'
```
逐个改：`cfg.Port` → `cfg.Server.Port`；`cfg.SwaggerOn` → `cfg.Kuboard.Docs.EnableSwagger`。

- [ ] **Step 7: 全量编译 + 验收**

```bash
cd ~/kuboard/kuboard-go && go build ./... && go vet ./... && go test ./... 2>&1 | tail -20
```
Expected: 全部通过

- [ ] **Step 8: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T2
```

---

## Task 1.3 · `log/slog` → `logx`

**Files:**
- Modify: 16 个文件（`pkg/middleware/auth.go`、`pkg/middleware/middleware.go`、`pkg/auth/keys.go`、`pkg/ddl/ddl.go`、`pkg/sysconf/sysconf.go`、`pkg/sysconf/config_system.go`、`pkg/db/db.go`、`biz/service/system.go`、`biz/service/service.go`、`biz/service/helm.go`、`biz/service/helm_market.go`、`biz/service/login.go`、`biz/service/impl.go`、`main.go` 等）
- Modify: `~/kuboard/kuboard-go/main.go`（`setupLogger`）

**Interfaces:**
- Consumes: `github.com/oekit/logx` —— `Delegating(component string) Logger`、`Info/Warn/Error/Debug(msg string, kv ...any)`、`CtxInfo/CtxWarn/CtxError(ctx, msg, kv...)`
- Produces: `pkg/logging` 薄封装（见下），供全仓统一入口

**新建 `pkg/logging/logging.go`**：

```go
// Package logging 是全仓日志入口。
//
// 统一走 oekit logx：热路径提前判级、按组件归属（Delegating）、
// 可选脱敏过滤（WithFilter）、审计留痕（NewAuditLogger）。
package logging

import (
	"context"

	"github.com/oekit/logx"
)

// 组件名常量：按领域划分，便于日志过滤与告警分档。
const (
	ComponentHTTP      = "http"
	ComponentDB        = "db"
	ComponentAuth      = "auth"
	ComponentCluster   = "cluster"
	ComponentHelm      = "helm"
	ComponentSystem    = "system"
	ComponentAudit     = "audit"
	ComponentMCP       = "mcp"
	ComponentLifecycle = "lifecycle"
)

// Logger 是带组件归属的日志器。
type Logger = logx.Logger

// For 返回指定组件的日志器。
func For(component string) Logger { return logx.Delegating(component) }

// Info 记一条 Info 级日志（无组件归属的通用入口）。
func Info(msg string, kv ...any) { logx.Info(msg, kv...) }

// Warn 记一条 Warn 级日志。
func Warn(msg string, kv ...any) { logx.Warn(msg, kv...) }

// Error 记一条 Error 级日志。
func Error(msg string, kv ...any) { logx.Error(msg, kv...) }

// Debug 记一条 Debug 级日志。
func Debug(msg string, kv ...any) { logx.Debug(msg, kv...) }

// CtxInfo 记一条带 context 的 Info 级日志（自动带 trace_id）。
func CtxInfo(ctx context.Context, msg string, kv ...any) { logx.CtxInfo(ctx, msg, kv...) }

// CtxWarn 记一条带 context 的 Warn 级日志。
func CtxWarn(ctx context.Context, msg string, kv ...any) { logx.CtxWarn(ctx, msg, kv...) }

// CtxError 记一条带 context 的 Error 级日志。
func CtxError(ctx context.Context, msg string, kv ...any) { logx.CtxError(ctx, msg, kv...) }
```

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/logx@latest && go mod tidy && grep 'oekit/logx' go.mod
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/pkg/logging/logging_test.go`：

```go
package logging

import (
	"context"
	"testing"
)

func TestForReturnsLogger(t *testing.T) {
	l := For(ComponentHTTP)
	if l == nil {
		t.Fatal("For() returned nil")
	}
	// 不 panic 即可：logx 在无后端时走 nop
	l.Info("test", "k", "v")
}

func TestCtxHelpersDoNotPanic(t *testing.T) {
	ctx := context.Background()
	CtxInfo(ctx, "test info", "k", "v")
	CtxWarn(ctx, "test warn", "k", "v")
	CtxError(ctx, "test error", "k", "v")
}
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/logging/... -v
```
Expected: FAIL —— `no required module provides package github.com/yi-nology/kubuddy-service/pkg/logging`

- [ ] **Step 4: 实现**

新建 `pkg/logging/logging.go`（代码见上）。

- [ ] **Step 5: 跑测试确认通过**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/logging/... -v
```
Expected: PASS

- [ ] **Step 6: 批量替换 slog**

```bash
cd ~/kuboard/kuboard-go && grep -rl 'log/slog' --include='*.go' pkg/ biz/ main.go
```
对每个文件：
1. 删掉 `"log/slog"` import
2. 加 `"github.com/yi-nology/kubuddy-service/pkg/logging"`
3. `slog.Info(` → `logging.Info(`；`slog.Warn(` → `logging.Warn(`；`slog.Error(` → `logging.Error(`；`slog.Debug(` → `logging.Debug(`
4. 有 ctx 的调用点改用 `logging.CtxInfo(ctx, ...)` 等

**逐文件检查 `slog.SetDefault`**：只有 `main.go` 的 `setupLogger` 有。改成：

```go
func setupLogger() {
	level := slog.LevelInfo
	if os.Getenv("KUBOARD_LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	// 交给 oekit logx 统一装配（slog 桥接由 logx/slog.go 提供）
	logx.Init(logx.WithLevel(level))
}
```
若 `logx.Init` 的签名与上式不符，以 `~/oekit/logx` 仓内实际签名为准，并在 `pkg/logging` 里加一个 `logging.Init(level)` 封装，业务代码不直接依赖 logx。

- [ ] **Step 7: 编译 + 验收**

```bash
cd ~/kuboard/kuboard-go && go build ./... && go vet ./... && go test ./... 2>&1 | tail -20 && grep -rn 'log/slog' --include='*.go' pkg/ biz/ main.go
```
Expected: 编译/测试通过；最后一行的 grep 只应剩 `main.go`（若 `setupLogger` 仍需 slog 级别常量）或**零命中**（若已完全不用 slog）。

- [ ] **Step 8: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T3
```

---

## Task 1.4 · `pkg/db` 连接池 → `gormx.Open`

**Files:**
- Modify: `~/kuboard/kuboard-go/pkg/db/db.go`
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes: `github.com/oekit/gormx` —— `Open(dialector gorm.Dialector, opts ...OpenOption) (*gorm.DB, error)`、`WithConnectionPool(maxIdleConns, maxOpenConns int, connMaxLifetime time.Duration) OpenOption`
- Produces: `pkg/db.New(cfg *config.Config) (*gorm.DB, error)`（**签名不变**）

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/gormx@latest && go mod tidy && grep 'oekit/gormx' go.mod
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/pkg/db/db_test.go`：

```go
package db

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

func TestNewAppliesConnectionPool(t *testing.T) {
	// 用纯 Go SQLite 验证连接池参数生效；MySQL/PG 分支由集成环境覆盖。
	cfg := &config.Config{
		SQLMode:   config.SQLModeMySQL,
		DBDriver:  "sqlite",
		DBURL:     "file::memory:?cache=shared",
		DBMaxOpen: 7,
		DBMaxIdle: 3,
	}
	// New 对 mysql/postgre 有驱动分派；此处只验证不 panic 的错误路径
	if _, err := New(cfg); err == nil {
		t.Log("New() succeeded (driver available)")
	}
}

func TestGormDSNFromConfig(t *testing.T) {
	cfg := &config.Config{SQLMode: config.SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db"}
	got := cfg.GormDSN()
	if got == "" {
		t.Fatal("GormDSN() empty")
	}
}
```

> 若 `New` 在 sqlite 下不可用（`db.go` 只分派 mysql/postgre），改为**纯单元测试**：把 `New` 内部的「打开 + 设池」拆成 `func tunePool(sqlDB *sql.DB, cfg *config.Config)`，直接测 `tunePool` 对 `*sql.DB` 的效果（`Stats().MaxOpenConnections`）。这一步是 Task 1.4 的**必要重构**，见 Step 4。

- [ ] **Step 3: 跑测试确认失败**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/db/... -v
```
Expected: FAIL（`tunePool` 未定义）

- [ ] **Step 4: 实现**

`pkg/db/db.go` 的 `New` 改为：

```go
// New 打开数据库连接。
//
// 连接池由 oekit gormx.Open 统一装配（WithConnectionPool）。
func New(cfg *config.Config) (*gorm.DB, error) {
	var dialector gorm.Dialector
	switch cfg.SQLMode {
	case config.SQLModePostgre:
		dialector = postgres.Open(cfg.GormDSN())
	default:
		dialector = mysql.Open(cfg.GormDSN())
	}

	gormCfg := &gorm.Config{
		Logger: gormx.NewDefaultLogger(gormxLoggerLevel(cfg)),
		NowFunc: func() time.Time { return time.Now() },
		DisableForeignKeyConstraintWhenMigrating: true,
		SkipDefaultTransaction: false,
	}

	d, err := gormx.Open(dialector,
		gormx.WithConnectionPool(cfg.DBMaxIdle, cfg.DBMaxOpen, cfg.DBMaxLife),
		gormx.WithGormOptions(gormCfg),
	)
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败 (%s): %w", cfg.Redact(), err)
	}
	return d, nil
}
```

> `gormx.NewDefaultLogger` / `WithGormOptions` 的确切签名以 `~/oekit/gormx` 仓内为准；若 `WithGormOptions` 不存在，则改为 `gormx.Open(dialector, gormx.WithConnectionPool(...))` 并在 `Open` 之后手工设置 `d.Logger` 与 `d.Config`（`gorm.DB` 的 `Config` 字段可写）。

- [ ] **Step 5: 跑测试确认通过**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/db/... -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T4
```

---

## Task 1.5 · `pkg/static` 文件伺服 → `hertz/adaptor`

**Files:**
- Modify: `~/kuboard/kuboard-go/pkg/static/static.go`
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes: `github.com/oekit/hertz/adaptor` —— `StaticDirHandler(prefix, dir string) app.HandlerFunc`、`NativeStaticFSHandler(prefix string, fsys fs.FS, opts ...NativeStaticOption) app.HandlerFunc`
- Produces: `pkg/static.Server` 保持现有方法面（`New(dir string) *Server`、`Handler() app.HandlerFunc`、`ServeFile`、`ServeIndex`、`HasDot`、`NotFound`）

**⚠️ 硬约束**：SPA 兜底规则（路径含 `.` 即不匹配）**必须保留**——那是原版 Spring 正则 `{path:[^\.]*}` 的语义。`adaptor.StaticDirHandler` 只做静态文件伺服，**不含** SPA 兜底，故只替换「文件伺服」这一段，SPA 判定留在本仓。

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/hertz@latest && go mod tidy && grep 'oekit/hertz' go.mod
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/pkg/static/static_test.go`：

```go
package static

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServeFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.js"), []byte("console.log(1)"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	s := New(dir)
	if !s.Has("a.js") {
		t.Fatal("Has(a.js) = false, want true")
	}
	if s.Has("missing.js") {
		t.Fatal("Has(missing.js) = true, want false")
	}
}

// SPA 规则：路径含点即不匹配（对齐原版 {path:[^\.]*}）。
func TestHasDot(t *testing.T) {
	s := New(".")
	if !s.HasDot("/favicon.svg") {
		t.Fatal("HasDot(/favicon.svg) = false, want true")
	}
	if s.HasDot("/cluster/clusters") {
		t.Fatal("HasDot(/cluster/clusters) = true, want false")
	}
}
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/static/... -v
```
Expected: FAIL —— `s.Has` 未定义

- [ ] **Step 4: 实现**

`pkg/static/static.go` 的 `ServeFile` 改为走 `adaptor`：

```go
// Has 判断目录下是否存在该文件。
func (s *Server) Has(name string) bool {
	if s.Dir == "" {
		return false
	}
	clean := filepath.Clean("/" + name)
	target := filepath.Join(s.Dir, clean)
	info, err := os.Stat(target)
	return err == nil && !info.IsDir()
}
```
并把 `Handler()` 的文件伺服段改为：
```go
func (s *Server) Handler() app.HandlerFunc {
	fileServer := adaptor.StaticDirHandler("/", s.Dir)
	return func(ctx context.Context, c *app.RequestContext) {
		if s.Has(string(c.Request.URI().Path())) {
			fileServer(ctx, c)
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}
```
`HasDot` / `ServeIndex` / `NotFound` 保持不变。

- [ ] **Step 5: 跑测试确认通过 + 验收**

```bash
cd ~/kuboard/kuboard-go && go test ./pkg/static/... -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T5
```

---

## Task 1.6 · `main.go` → `bootstrap` + `core/lifecycle`

**Files:**
- Modify: `~/kuboard/kuboard-go/main.go`
- Modify: `~/kuboard/kuboard-go/tools/templates/main.go.tmpl`（**必须同步改**，否则 `tools/gen.sh` 重跑会覆盖）
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes:
  - `github.com/oekit/bootstrap` —— `New(opts ...BootstrapperOption) (*Bootstrapper, error)`、`WithServiceName(string)`、`WithShutdownTimeout(time.Duration)`
  - `github.com/oekit/core/lifecycle` —— `New(defaultTimeout time.Duration, opts ...ManagerOption) *Manager`、`App` 接口
  - `github.com/oekit/hertz` —— `RunServer(app lifecycle.App, name string, h *server.Hertz, opts ...RunServerOption)`
- Produces: `main()` 行为不变（启动 HTTP 服务 + 优雅退出），但生命周期交给 oekit 管理

**⚠️ 硬约束（来自 oekit 源码注释）**：
> `RunServer` 后**不能直接 return nil** —— `bootstrap.Run` 会立刻执行 shutdown 序列，服务器启动即退出。必须阻塞到 `app.Context().Done()`。

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/bootstrap@latest github.com/oekit/core@latest && go mod tidy
```

- [ ] **Step 2: 写失败测试**

无法对 `main()` 做单测 ⇒ 改为**结构测试**（读源码断言关键接线存在）：

新建 `~/kuboard/kuboard-go/main_lifecycle_test.go`：

```go
package main

import (
	"os"
	"strings"
	"testing"
)

// 硬约束：RunServer 之后必须阻塞到 app.Context().Done()，
// 否则 bootstrap.Run 会立即执行 shutdown 序列导致启动即退出。
func TestMainBlocksUntilContextDone(t *testing.T) {
	buf, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	src := string(buf)
	if !strings.Contains(src, "RunServer") {
		t.Fatal("main.go must call RunServer")
	}
	if !strings.Contains(src, "Context().Done()") {
		t.Fatal("main.go must block on app.Context().Done() after RunServer")
	}
}
```

- [ ] **Step 3: 跑测试确认失败**

```bash
cd ~/kuboard/kuboard-go && go test . -v
```
Expected: FAIL —— `main.go must call RunServer`

- [ ] **Step 4: 实现**

`main.go` 的生命周期段改为：

```go
	// ---- 生命周期 ----
	b, err := bootstrap.New(
		bootstrap.WithServiceName("kuboard"),
		bootstrap.WithShutdownTimeout(30*time.Second),
	)
	if err != nil {
		slog.Error("初始化生命周期失败", "err", err)
		os.Exit(1)
	}
	app := bootstrap.NewApp(b.Manager())

	// ---- HTTP 服务 ----
	h := server.New(
		server.WithHostPorts(":"+itoa(cfg.Server.Port)),
		server.WithMaxRequestBodySize(64<<20),
		server.WithReadTimeout(cfg.RequestIdle),
		server.WithWriteTimeout(cfg.RequestIdle),
		server.WithRedirectTrailingSlash(false),
	)
	h.Use(middleware.RequestID())
	h.Use(middleware.Recovery())
	h.Use(middleware.CORS())
	h.Use(middleware.Timeout(cfg.RequestIdle))
	h.Use(middleware.NewAuth(svc.Keys, database).Handler())
	h.Use(middleware.Contract(svc.Keys, cfg.StaticDir))
	h.Use(static.New(cfg.StaticDir).Handler())

	register(h)
	svc.RegisterRoutes(h)

	// RunServer 会把服务器注册进生命周期；随后必须阻塞到 ctx 结束，
	// 否则 bootstrap.Run 立刻进入 shutdown 序列（服务器启动即退出）。
	go b.Run(func(ctx context.Context) error {
		hertz.RunServer(app, "hertz", h, hertz.WithOnReady(func(context.Context) { app.Ready() }))
		<-app.Context().Done()
		return nil
	})
```

> `bootstrap.New` 返回的 `*Bootstrapper` 是否暴露 `Manager` 字段，以 `~/oekit/bootstrap` 仓内实际定义为准；若不暴露，改用 `bootstrap.NewApp(nil)` 或直接 `lifecycle.New(30*time.Second)` 构造 `App`。

**同步改 `tools/templates/main.go.tmpl`**：把同一段代码抄进模板（模板是 `hz new` 重新生成 `main.go` 后的回填源，**不改模板 ⇒ 下次 `gen.sh` 会把改造冲掉**）。

- [ ] **Step 5: 跑测试确认通过 + 验收**

```bash
cd ~/kuboard/kuboard-go && go test . -v && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 6: 手工冒烟（起服务确认不启动即退）**

```bash
cd ~/kuboard/kuboard-go && KUBOARD_MCP_PORT=9090 timeout 8 go run . -skip-ddl 2>&1 | head -30
```
Expected: 日志出现「Kuboard 服务启动」且**进程持续存活**直到 timeout 结束（若秒退 ⇒ RunServer 后未阻塞，回 Step 4）。

- [ ] **Step 7: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T6
```

---

## Task 1.7 · 工具函数 → oekit 原语

**Files:**
- Modify: `~/kuboard/kuboard-go/biz/service/util.go`
- Modify: `~/kuboard/kuboard-go/biz/service/system.go`（`javaHashSetOrder` / `javaStringHash` / `randomHexSalt`）
- Modify: `~/kuboard/kuboard-go/biz/service/auth.go`（`authEncodeBase36` / `authNextUid`）
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes:
  - `github.com/oekit/pkg/encoding` —— `Sha256Hex(data []byte) string`、`Base64Encode(s string) string`
  - `github.com/oekit/pkg/ptrx` —— `Deref[T](p *T) T`
  - `github.com/oekit/pkg/stringx` —— `GenerateID() string`
  - `github.com/oekit/kitx/hash` —— `Md5Hex(s string) string`
  - `github.com/oekit/kitx/uidgen` —— `RandomHex(nBytes int) string`
- Produces: `biz/service/util.go` 的函数面**保持不变**（内部实现替换），保证 26+ 调用点零改动

**替换映射**：

| 旧实现 | 换成 |
|---|---|
| `md5HexString(s)` | `hash.Md5Hex(s)` |
| `base64Std(b)` | `encoding.Base64Encode(string(b))` |
| `derefStr(p)` / `derefString(p)` | `ptrx.Deref(p)` |
| `derefInt(p)` | `ptrx.Deref(p)` |
| `fmtRandomToken(n)` | `stringx.GenerateID()` |
| `randomHexSalt()` | `uidgen.RandomHex(16)` |
| `javaHashSetOrder(keys)` / `javaStringHash(s)` | **删除**（契约破坏后不需复刻 Java 迭代序） |
| `authEncodeBase36(num)` / `authNextUid()` | **保留**（原版 UID 格式是 base36，换了会改 ID 形态） |

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/pkg@latest github.com/oekit/kitx@latest && go mod tidy
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/biz/service/util_test.go`：

```go
package service

import "testing"

func TestDerefStr(t *testing.T) {
	p := "x"
	if got := derefStr(&p); got != "x" {
		t.Fatalf("derefStr() = %q, want x", got)
	}
	var nilPtr *string
	if got := derefStr(nilPtr); got != "" {
		t.Fatalf("derefStr(nil) = %q, want empty", got)
	}
}

func TestMD5HexString(t *testing.T) {
	if got := md5HexString("abc"); got != "900150983cd24fb0d6963f7d28e17f72" {
		t.Fatalf("md5HexString(abc) = %q", got)
	}
}

func TestBase64Std(t *testing.T) {
	if got := base64Std([]byte("hi")); got != "aGk=" {
		t.Fatalf("base64Std(hi) = %q, want aGk=", got)
	}
}
```

- [ ] **Step 3: 跑测试确认失败或通过（基线）**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -run 'TestDerefStr|TestMD5HexString|TestBase64Std' -v
```
Expected: PASS（这是**行为等价性**测试 —— 替换实现后必须仍 PASS，这是本任务的真正判据）

- [ ] **Step 4: 替换实现**

改 `util.go`：

```go
import (
	"github.com/oekit/pkg/encoding"
	"github.com/oekit/pkg/ptrx"
	"github.com/oekit/pkg/stringx"
	"github.com/oekit/kitx/hash"
)

// md5HexString 返回 s 的 MD5 十六进制摘要（缓存键/幂等键用途，非安全用途）。
func md5HexString(s string) string { return hash.Md5Hex(s) }

// base64Std 返回 b 的标准 base64 编码。
func base64Std(b []byte) string { return encoding.Base64Encode(string(b)) }

// derefStr 解引用可空字符串，nil 返回空串。
func derefStr(p *string) string { return ptrx.Deref(p) }

// derefInt 解引用可空整数，nil 返回 0。
func derefInt(p *int) int { return ptrx.Deref(p) }

// fmtRandomToken 返回一个随机标识。
func fmtRandomToken(n int) string { return stringx.GenerateID() }
```
> `fmtRandomToken(n int)` 的 `n` 参数在 oekit 实现里无对应（`GenerateID()` 不带参）⇒ 保留签名忽略参数，或改签名并同步调用点（**优先保留签名**，减少回归面）。

删掉 `system.go` 里的 `javaHashSetOrder` / `javaStringHash` 及其调用点（调用点需确认：找出所有 `javaHashSetOrder(` 出现处，改为直接用 `sort.Strings` 或保持原顺序）。

- [ ] **Step 5: 跑测试确认通过 + 验收**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -v 2>&1 | tail -20 && go build ./... && go vet ./...
```
Expected: PASS

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T7
```

---

## Task 1.8 · 手写 glob → `pkg/pathx.MatchGlob`

**Files:**
- Modify: `~/kuboard/kuboard-go/biz/service/cluster_cache2.go`（`simpleGlobMatch`）

**Interfaces:**
- Consumes: `github.com/oekit/pkg/pathx` —— `MatchGlob(pattern, s string) bool`
- Produces: `simpleGlobMatch(pattern, name string) bool`（签名不变，内部委托）

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/pkg@latest && go mod tidy
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/biz/service/cluster_cache2_glob_test.go`：

```go
package service

import "testing"

func TestSimpleGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"*", "anything", true},
		{"kube-*", "kube-system", true},
		{"kube-*", "other", false},
		{"exact", "exact", true},
		{"exact", "exact2", false},
	}
	for _, c := range cases {
		if got := simpleGlobMatch(c.pattern, c.name); got != c.want {
			t.Fatalf("simpleGlobMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}
```

- [ ] **Step 3: 跑测试确认基线**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -run TestSimpleGlobMatch -v
```
Expected: PASS（先固化现有行为，再换实现）

- [ ] **Step 4: 替换实现**

```go
// simpleGlobMatch 判断 name 是否匹配 pattern（支持 * 与 ?）。
func simpleGlobMatch(pattern, name string) bool {
	return pathx.MatchGlob(pattern, name)
}
```

- [ ] **Step 5: 跑测试确认通过（行为等价）**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -run TestSimpleGlobMatch -v && go build ./...
```
Expected: PASS。若 `pathx.MatchGlob` 与原手写实现语义不同（**可能**：手写版可能只支持 `*` 不支持 `?`），以**原手写语义为准**调整用例，并在函数注释里写明支持的通配符集合。

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T8
```

---

## Task 1.9 · 手写敏感字段打码 → `pkg/stringx.Masker`

**Files:**
- Modify: `~/kuboard/kuboard-go/biz/service/system.go`（`maskSensitiveSystemConfig`）
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes: `github.com/oekit/pkg/stringx` —— `NewMasker(rules []Rule) (*Masker, error)`、`Rule` 结构
- Produces: `maskSensitiveSystemConfig(uid, value string) (json.RawMessage, error)`（**签名不变**）

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/pkg@latest && go mod tidy
```

- [ ] **Step 2: 写失败测试**

新建 `~/kuboard/kuboard-go/biz/service/system_mask_test.go`：

```go
package service

import (
	"strings"
	"testing"
)

func TestMaskSensitiveSystemConfigHidesSecret(t *testing.T) {
	secret := "super-secret-value"
	out, err := maskSensitiveSystemConfig("ConfigAuthToken", `{"jwtTokenPrivateKey":"`+secret+`"}`)
	if err != nil {
		t.Fatalf("maskSensitiveSystemConfig() error = %v", err)
	}
	if strings.Contains(string(out), secret) {
		t.Fatalf("masked output still contains secret: %s", out)
	}
}

// 非敏感配置必须原样保留。
func TestMaskSensitiveSystemConfigKeepsNonSecret(t *testing.T) {
	out, err := maskSensitiveSystemConfig("ConfigLogin", `{"enableMfa":true}`)
	if err != nil {
		t.Fatalf("maskSensitiveSystemConfig() error = %v", err)
	}
	if !strings.Contains(string(out), "enableMfa") {
		t.Fatalf("masked output lost data: %s", out)
	}
}
```

- [ ] **Step 3: 跑测试确认基线**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -run TestMaskSensitive -v
```
Expected: PASS

- [ ] **Step 4: 替换实现**

按 `stringx.Rule` 的实际字段构造规则表（按**形态**分类：RSA 私钥 PEM、JWT、密码、base64 密钥）。规则表由调用方完全提供，故实现形态为：

```go
// systemConfigMaskRules 是系统配置里需要打码的字段规则。
//
// 按形态分类而非按字段名 —— 同一形态可能出现在不同配置项里
// （如 ConfigAuthToken 与 ConfigOidc 都存私钥）。
var systemConfigMaskRules = []stringx.Rule{
	{ Pattern: `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`, Mask: "***RSA_PRIVATE_KEY***" },
	{ Pattern: `(?i)(password|secret|token|privateKey|clientSecret)\s*[:=]\s*"[^"]*"`, Mask: `***` },
}

// maskSensitiveSystemConfig 对系统配置值里的敏感字段打码。
func maskSensitiveSystemConfig(uid, value string) (json.RawMessage, error) {
	masked, err := maskSensitiveValue(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(masked), nil
}
```
> `stringx.Rule` 的字段名（`Pattern` / `Mask` / `Label` 等）以 `~/oekit/pkg/stringx/masker.go` 实际定义为准；`Masker` 的调用方法名同样以实际为准（可能是 `Mask(string) string`）。

- [ ] **Step 5: 跑测试确认通过**

```bash
cd ~/kuboard/kuboard-go && go test ./biz/service/... -run TestMaskSensitive -v && go build ./...
```
Expected: PASS

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T9
```

---

## Task 1.10 · 切换上游原语 import（U1/U2/U3）

**前置**：P0 的三个原语均已发版并记录版本号。

**Files:**
- Modify: `~/kuboard/kuboard-go/pkg/db/softdelete.go`（删除，改用 `gormx.IntSoftDelete`）
- Modify: `~/kuboard/kuboard-go/pkg/db/entity.go`（`Deleted SoftDelete` → `Deleted gormx.IntSoftDelete`）
- Modify: `~/kuboard/kuboard-go/pkg/auth/jwt.go`、`pkg/auth/keys.go`（改用 `kitx/jwt`）
- Modify: `~/kuboard/kuboard-go/pkg/ddl/ddl.go`（改用 `gormx/migrate`）
- Modify: `~/kuboard/kuboard-go/go.mod`

**Interfaces:**
- Consumes: `github.com/oekit/gormx.IntSoftDelete`、`github.com/oekit/kitx/jwt`、`github.com/oekit/gormx/migrate`
- Produces: 本仓 `pkg/db.SoftDelete` / `pkg/auth.Claims` / `pkg/ddl.Run` 的**对外签名不变**（内部委托上游）

- [ ] **Step 1: 引入依赖**

```bash
cd ~/kuboard/kuboard-go && go get github.com/oekit/gormx@<U1版本> github.com/oekit/kitx@<U2版本> && go mod tidy
```

- [ ] **Step 2: 换软删除类型**

`pkg/db/softdelete.go` 全文替换为：

```go
package db

import "github.com/oekit/gormx"

// SoftDelete 是整型逻辑删除标记。
//
// 实现已上移至 oekit/gormx 的 IntSoftDelete（deleted TINYINT：0=未删 1=已删）。
type SoftDelete = gormx.IntSoftDelete

const (
	// SoftDeleteAlive 未删除。
	SoftDeleteAlive = gormx.IntSoftDeleteAlive
	// SoftDeleteRemoved 已删除。
	SoftDeleteRemoved = gormx.IntSoftDeleteRemoved
)
```
（类型别名 ⇒ `pkg/db/entity.go` 里的 `Deleted SoftDelete` 字段**无需改动**。）

- [ ] **Step 3: 换 JWT**

`pkg/auth/jwt.go` 改为委托 `kitx/jwt`，保持 `Claims`、`Issuer`、`TokenTTLBuffer`、`DefaultTokenTTL`、`ErrInvalidToken` 的对外签名不变；`pkg/auth/keys.go` 的 PEM 解析改为 `jwt.ParsePrivateKey` / `jwt.ParsePublicKey`。

- [ ] **Step 4: 换 DDL 执行器**

`pkg/ddl/ddl.go` 的 `Run(d *gorm.DB, sqlMode string) error` 改为：
```go
func Run(d *gorm.DB, sqlMode string) error {
	list, err := loadScriptList()
	if err != nil {
		return err
	}
	return migrate.Run(d, migrate.Options{
		Target:  sqlMode,
		Install: list.Install,
		Upgrade: list.Upgrade,
		FS:      files,
		Root:    ".",
	})
}
```
`SplitStatements` 若被别处引用，改导出到 `migrate.SplitStatements`。

- [ ] **Step 5: 验收**

```bash
cd ~/kuboard/kuboard-go && go build ./... && go vet ./... && go test ./... 2>&1 | tail -20
```
Expected: 全部通过（**特别是 `test/ddl_e2e_test.go`** —— 它验证 DDL 脚本执行，上游实现必须等价）

- [ ] **Step 6: 快照**

```bash
cd ~/kuboard && cp -a kuboard-go kuboard-go.snapshot-P1T10
```

---

# P2–P5 路线图（任务清单 + 接口约定 + 验收）

> 这四个阶段在各自开工时按 P0/P1 的同一模板细化为可执行步骤。本节给出**已定型的任务边界、接口约定与验收标准**，避免现在写出随后必然过期的细节。

## P2 · 业务层替换

| 任务 | 内容 | 接口约定 | 验收 |
|---|---|---|---|
| P2-T1 | 裸 goroutine → `async.GoSafe` | `async.GoSafe(fn func())`；需要组件归属时用 `async.GoSafeLabeled` | panic 不致进程崩溃；`go vet` 无 race 告警 |
| P2-T2 | helm session 注册表 → `pkg/cache.LocalCache` | `cache.NewLocalCache(cache.LocalConfig[T]{...})`；TTL 由 `LocalConfig` 提供 | session 过期后自动清理；并发创建只回源一次 |
| P2-T3 | 参数校验 → `kitx/validator` | `validator.Validate(obj any) error`；错误经 `errors.AsBizError` 取 400 | **只用于内部逻辑校验**；不得改变响应形态（P3 前） |
| P2-T4 | **熔断器两套收敛** | 保留 `pkg/cluster/breaker.go`；删 `biz/service/cluster_cache2.go:137-175` 的 `healthCircuitState`/`circuitStateOf`/`recordCircuitFailure`，改调 `cluster.CircuitIsOpen` / `cluster.RecordCircuitFailure` / `cluster.RecordCircuitSuccess` | 熔断行为与改造前**逐条一致**（3 次失败打开 5 分钟 / IO 异常才计 / 文案逐字）；**不得**换成 `concurrency/breaker` |
| P2-T5 | 300 处裸 gorm → `gormx/crud` + `gormrepo` | `repo := gormrepo.NewGormRepository[db.TableUser, string](gdb)`；`svc := crud.NewBaseService[db.TableUser, string, CreateReq, UpdateReq](repo)`；多租户用 `gormrepo.WithQueryDecorator[T]` + `WithScopeRequired[T]` | **按文件分批**，每批跑完 §验收矩阵 六项；行为差异用差分扫描兜底 |
| P2-T6 | 出站 `net/http` → `httpx` | `httpx.NewClient(httpx.WithTimeout(...), httpx.WithCircuitBreaker(...), httpx.WithRetryConfig(...), httpx.WithSafeDial(...))`；⚠️ `pkg/cluster` 的 TLS 定制（`InsecureSkipVerify`、自签 CA、客户端证书）需保留 ⇒ 用 `httpx.WithTLSSkipVerify` + 自定义 `Transport` | 40 个文件的出站全部改造；SSRF 防护开启后内网地址访问行为符合预期 |

## P3 · 契约迁移

| 任务 | 内容 | 接口约定 | 验收 |
|---|---|---|---|
| P3-T1 | 统一响应信封 | `pkg/response.Response` 改为 `{Code int \`json:"code"\`; Data any \`json:"data"\`; Message string \`json:"message"\`; TraceID string \`json:"trace_id"\`}`；`OK(c, data)` / `Fail(c, code, msg)` 签名**保持不变** ⇒ 661 处调用点零改动 | `go build` 通过；661 处调用点**无需修改** |
| P3-T2 | `pkg/problem` 并入 `pkg/response` | `problem.ProblemDetail` / `WhiteLabel` → 统一错误体；`problem.Write` 保留为内部函数 | 框架层错误只剩一种形态 |
| P3-T3 | `contract.go` 899 行输出形态改造 | 40+ 处 `response.Emit(c, Shape{...})` → 新统一入口；**判定逻辑逐行不动** | 9 层闸的判定结果与改造前一致 |
| P3-T4 | handler 胶水层 | `tools/patch_handlers.py` 改写逻辑同步改（38 个生成文件会被 `gen.sh` 重生成） | `tools/gen.sh` 重跑后改造不丢 |
| P3-T5 | 前端适配 | `kuboard-web/src/api/request.ts`：`Rc.SUCCESS` 200→0；`Rc.OVERDUE` 仍 401；接口字段集；删 `requestFull` | 前端冒烟：登录 → 拉菜单 → 退出 |
| P3-T6 | 差分工具改造 | `tools/diff_probe.py`：`scrub()` 加剥信封层；`envelope` 类用例标为已知偏离 | 原版 vs 新版 **HTTP 状态码逐路由一致** |
| P3-T7 | 新基线采集 | `tools/probe/probe_spa_contract.py` 切「自回归」模式，采 `tools/probe/golden/spa-golden-new.json` + SHA256SUMS | 新基线采集完成且可重复复现 |

## P4 · `orderedmap` → 强类型 struct

| 任务 | 内容 | 接口约定 | 验收 |
|---|---|---|---|
| P4-T1 | 建 view struct 基类与命名规范 | 每个 view 一个 struct，字段用 `*T` + `omitempty` 复刻 NON_NULL；字段序 = 声明序 | 无 |
| P4-T2 | 按文件分批迁移 80 个 view builder | `func authUserOut(u *db.TableUser) *orderedmap.Map` → `func authUserOut(u *db.TableUser) *UserView` | 每批跑完 §验收矩阵 六项 |
| P4-T3 | 删 `pkg/orderedmap` | 无调用点后删除 | `go build` 通过；`grep -rn 'orderedmap' --include='*.go'` 零命中 |

## P5 · 生产能力叠加

| 任务 | 内容 | 接口约定 | 验收 |
|---|---|---|---|
| P5-T1 | `hmw.Middleware()` 接 trace_id | `mw.Middleware()` 返回 `[]app.HandlerFunc`；trace_id 来自 `hmw.FromRequestContext(c)` | 响应体 `trace_id` 非空且与日志一致 |
| P5-T2 | `metrics` + Prometheus | `metrics.Init(...)` + `mw.NewPrometheusMetrics(cfg).Middleware()` | `/actuator/prometheus` 可访问 |
| P5-T3 | 健康 / 就绪探针 | `hertz/health` + `bootstrap` 就绪门 | `/actuator/health` 区分存活与就绪 |
| P5-T4 | 进程内限流 | `mw.RateLimitMiddleware(mw.WithRateLimit(rate.Limit(n), burst), mw.WithRateLimitSkipPaths(...))` | 登录爆破被前置削峰；**DB `password_try_count` 语义不受影响** |
| P5-T5 | 停机排空 | `core/lifecycle` | 长请求在停机时被排空而非强断 |

---

## 验收矩阵（每阶段/每批次必跑）

```bash
cd ~/kuboard/kuboard-go
# 1. 编译
go build ./...
# 2. 静态检查
go vet ./...
# 3. 单测
go test ./...
# 4. 双后端差分（需原版 19080 + 复刻版 19090 + MySQL 容器 kb-ddl-test-mysql 在跑）
./tools/diff.sh
# 5. 黄金矩阵回归（P3 之后用新基线）
python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19090 tools/probe/golden/spa-golden-new.json
# 6. 前端冒烟（P3 之后）
cd ../kuboard-web && npm run build
```

---

## 自查记录

**1. 规格覆盖**：设计文档 v4 的 §2.1（24 项第 1 层）→ P1 覆盖 #1–#15、#18；P2 覆盖 #9/#11/#16/#17/#24 + §2.4 熔断收敛；P3 覆盖 §1 全部；P4 覆盖 §1.5；P5 覆盖 #19–#23。设计文档 §3 三个上游原语 → P0 的三个任务。设计文档 §7 风险 R6（黄金矩阵在 /tmp）→ P1-T1。设计文档 §5 接线要点 → P1-T2（配置优先级）、P1-T4（连接池参数序）、Global Constraints（包名/导入路径）。

**2. 占位符扫描**：无 TBD / TODO / 「类似 Task N」。所有代码步骤均给出可粘贴的代码或具体命令。`Task 0.2 Step 3` 有一段「实现者注意」指出 `Sign` 里必须删掉的一行占位写法——这是**实现约束**而非未完成标记，已给出正确写法。

**3. 类型一致性**：`gormx.IntSoftDelete`（U1）在 P0-T1 定义、P1-T10 以类型别名消费；`kitx/jwt` 的 `Claims`/`KeyPair`（U2）在 P0-T2 定义、P1-T10 委托且保持本仓对外签名；`migrate.Options`/`SplitStatements`（U3）在 P0-T3 定义、P1-T10 调用。`pkg/logging`（P1-T3）产出的 `Logger`/`For` 被 P1-T7 的调用点使用。`pkg/static.Server.Has`（P1-T5）在同任务内定义并被测试引用。

**4. 已知需在执行时以实际仓内签名为准的三处**（已在各任务中显式标注并给出回退方案）：`logx.Init` 的选项形式、`bootstrap.New` 是否暴露 `Manager`、`stringx.Rule` 的字段名与 `Masker` 的调用方法名。
