package service

// 登录 body 绑定口径钉测（43 集群对拍差异 D-2）。
//
// 对照原版 kb-orig **v4.3.7.1** 实测（2026-12-07）：
//
//	body 形态                        原版            复刻（修复前）
//	--------------------------     --------------   ----------------
//	语法错（not-json / {bad）        白标 500         400 ProblemDetail
//	null / 数字 / 字符串 / 数组       白标 500         400 ProblemDetail
//	字段类型不符（number→string）    白标 500         401（还多记一次口令错）
//	合法对象但字段值非法             400              400（一致）
//	合法且齐全但口令错               401              401（一致）
//
//	即「解析/类型绑定失败 ⇒ 500；只有 @Valid 语义失败才是 400」。
//
//	变异验证：把 BindLoginBody 里的 CheckLoginBody 调用去掉，本用例必红。

import (
	"encoding/json"
	"net/http"
	"testing"

	login "github.com/yi-nology/kubuddy-service/model/login"
)

// TestBindLoginBodyRejectsUnbindableBodies 不可绑定的 body ⇒ 白标 500。
func TestBindLoginBodyRejectsUnbindableBodies(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"语法错", "not-json"},
		{"截断的 JSON", "{bad json"},
		{"null", "null"},
		{"数字", "123"},
		{"字符串", "\"str\""},
		{"数组", "[]"},
		{"字段类型不符", "{\"username\":123,\"password\":\"eA==\",\"userSource\":\"dao\"}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
			fixJSONBody(c, tc.body)

			var req login.LoginControllerLoginReq
			if BindLoginBody(c, &req) {
				t.Fatalf("body=%s 应当绑定失败（⇒ 白标 500），实际放行", tc.body)
			}
			if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
				t.Fatalf("body=%s 状态码 = %d，期望 500", tc.body, got)
			}
			var m map[string]any
			if err := json.Unmarshal(c.Response.Body(), &m); err != nil {
				t.Fatalf("body=%s 响应不是 JSON：%s", tc.body, string(c.Response.Body()))
			}
			if m["error"] != "Internal Server Error" {
				t.Fatalf("body=%s error = %v，期望 Internal Server Error（Spring 白标体）", tc.body, m["error"])
			}
			if m["path"] != "/api/login.kuboard.cn/v4/login" {
				t.Fatalf("body=%s path = %v，期望登录端点路径", tc.body, m["path"])
			}
			if _, ok := m["timestamp"]; !ok {
				t.Fatalf("body=%s 响应缺少 timestamp（Spring 白标体字段）：%v", tc.body, m)
			}
		})
	}
}

// TestCheckLoginBodyAcceptsValidObject 合法 JSON 对象 ⇒ 通过 body 判定（后续由 @Valid 判 400）。
//
// ⚠️ 这里只断言**判定结果**，不断言绑定后的结构体内容：
// 裸 app.NewContext(0) 夹具里 hz 的 BindAndValidate 不填字段（生产链路正常：
// 线上对合法 body 是 401 ⇒ 绑定确实生效），断言它会得到与生产不一致的假象。
func TestCheckLoginBodyAcceptsValidObject(t *testing.T) {
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, "{\"username\":\"admin\",\"password\":\"eA==\",\"userSource\":\"dao\",\"extra\":1}")

	if err := CheckLoginBody(c); err != nil {
		t.Fatalf("合法对象应通过 body 判定：%v", err)
	}
	if len(c.Response.Body()) != 0 {
		t.Fatalf("判定阶段不应写响应，实际：%s", string(c.Response.Body()))
	}
}
