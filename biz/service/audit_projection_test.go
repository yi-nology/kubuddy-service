package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 审计事件的「列表 / 历史投影」与「详情全量」必须区分开。
//
// 上游证据（cn/kuboard/audit/AuditEventService.java）：
//   - 列表	listAuditEvents   :194-226 的 qw.select(...) **不含**
//     app_name / host_name / request_uri / user_agent；
//   - 历史	listRevisionHistory :374-406 的列清单与列表逐项相同；
//   - 详情	retrieveAuditEvent :696-707 走 selectById ⇒ 全列。
//
// 被裁掉的列在 entry 上为 null，经 @JsonInclude(NON_NULL) 从报文里消失。
// 复刻端原先三处共用同一填充函数 ⇒ 列表多出 4 个 status 键（真实对拍发现）。
//
// 本测试钉住两条：slim 投影不掉别的字段、full 投影四项齐在。
func TestAuditEventListProjectionOmitsRequestMeta(t *testing.T) {
	app := "KuboardServer"
	host := "kuboard-server"
	ua := "Mozilla/5.0"
	uri := "/api/cluster.kuboard.cn/v4/cluster"
	uid := "u-1"
	status := 200
	row := &db.TableAuditEvent{
		ID:         "a1",
		RequestID:  "r1",
		AppName:    app,
		HostName:   &host,
		UserAgent:  &ua,
		RequestURI: &uri,
		Status:     &status,
		UID:        &uid,
		ReqTime:    new(time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)),
	}

	slimJSON, err := json.Marshal(populateAuditEventSlim(row))
	if err != nil {
		t.Fatalf("marshal slim: %v", err)
	}
	for _, key := range []string{"appName", "hostName", "userAgent", "url"} {
		if strings.Contains(string(slimJSON), `"`+key+`"`) {
			t.Errorf("列表投影不应包含 status.%s：%s", key, slimJSON)
		}
	}
	// 裁掉的只应是这四项：其余列表字段照旧（防止顺手裁多了）
	for _, want := range []string{`"requestId":"r1"`, `"status":200`, `"uid":"u-1"`} {
		if !strings.Contains(string(slimJSON), want) {
			t.Errorf("列表投影丢了字段 %s：%s", want, slimJSON)
		}
	}

	fullJSON, err := json.Marshal(populateAuditEvent(row))
	if err != nil {
		t.Fatalf("marshal full: %v", err)
	}
	for _, want := range []string{`"appName":"KuboardServer"`, `"hostName":"kuboard-server"`, `"userAgent":"Mozilla/5.0"`, `"url":"/api/cluster.kuboard.cn/v4/cluster"`} {
		if !strings.Contains(string(fullJSON), want) {
			t.Errorf("详情投影应包含 %s：%s", want, fullJSON)
		}
	}
}
