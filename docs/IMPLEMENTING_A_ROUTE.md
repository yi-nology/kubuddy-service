# 在本仓库实现一条路由 —— 实现规约

> 这份文档是**给实现者（含并行 agent）看的操作手册**。
> 目标：新增的实现必须与 Kuboard v4.3.3.0 原版**逐字段一致**，并能被差分台验证。

---

## 0. 五分钟上手

```bash
cd /Users/zhangyi/kuboard/kuboard-go

# 1) 看某条路由的原版实现
grep -rn "class XxxController" ../kuboard-v4-source/server/src/main/java/cn/kuboard/

# 2) 看原版**真实响应**（最权威的黄金标准）
TOKEN=$(curl -s -X POST http://127.0.0.1:19080/api/login.kuboard.cn/v4/login \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"$(printf 'Kuboard123'|base64)\",\"userSource\":\"dao\"}" \
  | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['accessToken'])")
curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:19080/<path>"

# 3) 写实现（见下文）
# 4) 差分验证
./tools/diff.sh --only XxxController      # 必须 100% 一致
```

---

## 1. 文件与分层

```
biz/handler/kubuddy/model/**   hz 生成的胶水层（**会被 gen.sh 重新生成，不要手改**）
biz/service/*.go               业务实现（**你写这里，不会被重新生成冲掉**）
pkg/**                         基础设施（response / problem / db / auth / sysconf …）
```

**只往 `biz/service/` 加新文件**，不要改 `biz/handler/`（那是生成的）。

---

## 2. 注册路由（唯一入口）

在 `biz/service/` 新建文件，用 `init()` 注册：

```go
package service

import (
    "context"
    "net/http"

    "github.com/cloudwego/hertz/pkg/app"

    "github.com/yi-nology/kubuddy-service/model/<域>"   // 按类型实际所属的域引用
    "github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
    // key 必须是 "<Controller>.<原 Java 方法名>"
    // 用 `python3 -c "import json;print([r['controller']+'.'+r['java_method'] for r in json.load(open('idl/routes.meta.json'))['routes']])"` 查
    Register("XxxController.listSomething", func(ctx context.Context, c *app.RequestContext, req any) {
        Current().listSomething(ctx, c, req)
    })
}
```

- `Register` 在 `biz/service/dispatch.go`（**不要改**）
- `Current()` 返回进程级 `*Services`（含 `DB` / `Cfg` / `Keys` / `Conf`）

---

## 3. 拿请求参数

请求结构体是 hz 生成的，**字段名是 Go 风格**（`UID` / `ApiGroup` / `ID`），JSON 标签是原版的名字。

```go
func (s *Services) listSomething(ctx context.Context, c *app.RequestContext, req any) {
    r, ok := req.(*model.XxxControllerListSomethingReq)
    if !ok {
        response.Fail(c, http.StatusBadRequest, "请求参数缺失")
        return
    }
    _ = r.PageNum
}
```

**必填查询参数已在胶水层校验**（缺失 ⇒ 400 ProblemDetail），业务层不用再查。

---

## 4. 返回响应 —— 三种形态，别搞混

### 4.1 业务成功 ⇒ KuboardResponse 信封（最常见）

```go
response.OK(c, payload)
```

⇒ `{"code":200,"data":<payload>,"timestamp":"2026-11-01T20:39:00.000+08:00"}`

### 4.2 业务失败 ⇒ KuboardResponse + 正确的 HTTP 状态码

```go
response.Fail(c, http.StatusInternalServerError, "Bad credentials")
```

⇒ `{"code":500,"message":"Bad credentials","timestamp":"..."}`

⚠️ **原版的错误码不是都等于 401**，见第 6 节。

### 4.3 框架层错误 ⇒ RFC 7807 ProblemDetail

```go
problem.BadRequest(c, "Required parameter 'x' is not present.")
problem.NotFound(c, "No static resource api/foo.")
```

⇒ `{"type":"about:blank","title":"Bad Request","status":400,"detail":"...","instance":"/path"}`

**判据**：原版响应里有没有 `"type":"about:blank"` ⇒ 用 problem；否则用 response。

---

## 5. 字段顺序 / 空值语义（很容易错）

原版 Jackson 全局 `default-property-inclusion = NON_NULL`：
- **null 字段不出现**
- `""` / `0` / `false` **照常出现**

⇒ 用 `pkg/orderedmap`（保序 + nil 跳过）而不是 `map[string]any`（Go 会按 key 排序，且无法表达"null 不出现"）：

```go
out := newOrderedMap().
    Put("metadata", meta).      // 顺序 = 插入顺序
    Put("kind", "User").
    Put("apiVersion", "auth.kuboard.cn/v4")
response.OK(c, out)
```

`Put(k, v)`：**v 为 nil 时跳过该键**（对齐 NON_NULL）。

时间格式：`pkg/response.FormatTime(t)` → `2006-01-02T15:04:05.000Z07:00`（Asia/Shanghai）。

---

## 6. 原版错误码对照（实测）

| 场景 | HTTP | body.code | message |
|---|---|---|---|
| 密码错 / 账号锁定 / 账号过期 / 密码过期 | **500** | 500 | `Bad credentials` / `User account is locked` / `User account has expired` / `密码已过期` |
| 未认证访问 API | 401 | 401 | `Full authentication is required to access this resource` |
| 缺必填查询参数 | 400 | — | ProblemDetail |
| 未知路径（已认证） | 404 | — | ProblemDetail `No static resource xxx.` |
| 资源不存在（业务） | 看原版实测 | | |

---

## 7. 数据访问

实体在 `pkg/db/entity.go`（20 张表，列名/类型与原库一致）。

```go
var rows []db.TableCluster
q := s.DB.Model(&db.TableCluster{}).
    Where("name LIKE ?", "%"+r.Name+"%").
    Order("create_time DESC").
    Offset(int((pageNum-1)*pageSize)).Limit(int(pageSize))
if err := q.Find(&rows).Error; err != nil { ... }
```

⚠️ **软删除**：`deleted` 列是整型（`db.SoftDelete`），GORM 已全局处理 ——
普通查询自动带 `deleted = 0`，`Delete()` 自动转成 `deleted = 1`。**不要手写这两个条件**。

⚠️ **空值**：实体里可空列是 `*string` / `*time.Time` / `*int`。用 `derefStr(p)` 取值。

---

## 8. 差分验证（必须做）

```bash
./tools/diff.sh --only XxxController
```

期望输出：`一致 N / 状态码不同 0 / 内容差异 0 / 信封不同 0`。

**不一致就继续改，直到 0。** 差分台会自动忽略：
- `timestamp` / `accessToken` / `tokenId` / `jti` 等易变字段
- `extraData` 的签名段（每请求不同）

若**状态码不同**（例如 501 vs 200）：说明接口没实现 / 路径错了。
若**内容差异**：逐字段对比原版响应，改到一致。

写接口（POST/PUT/DELETE）差分默认**跳过**（`--skip-write`），因为会改数据。
要验证写接口，请手动对原版与复刻各发一次相同请求再对比。

---

## 9. 常见坑（都是实测踩出来的）

1. **路径尾斜杠**：原版 `@GetMapping("")` ⇒ 路径**无**尾斜杠；`/api/x/` 返回 **404**。
2. **枚举**：原版 Java 枚举在 JSON 里是**字符串**。模型里对应字段就是 `string`。
3. **密码**：登录接口的密码是 **Base64 编码**的。
4. **分页参数**：原版很多接口 `pageNum/pageSize` 有 `defaultValue` ⇒ 缺失不报 400。
5. **Date 字段**：原版序列化成 `2026-11-01T20:39:00.000+08:00`。
6. **Map/List 请求体**：顶层平铺，不是 `{"body":{...}}`。
7. **`data` 为 null 时**：原版整个键不出现（Jackson NON_NULL）。

---

## 10. 提交前自检

```bash
export PATH=$PATH:$HOME/go/bin
gofmt -w biz/service/ && go build ./... && go vet ./...
./tools/diff.sh --only XxxController
```

三件事都过，才算完成一条路由。
