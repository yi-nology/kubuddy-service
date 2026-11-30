package service

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// kind 形态三分（ISSUE-045 留档「kind 空串形态未读到决定性证据」的收口）：
//
//   - 键缺失/null ⇒ cdAuditGuard 复刻的原 AuditFilter 无保护解引用 ⇒ 500 白标
//     （AuditFilter 是 servlet filter，先于 DispatcherServlet ⇒ 读体与 bean 校验
//     都轮不到 kind 缺失）；
//   - ""/非法枚举值 ⇒ jackson-databind 2.21.2（原版 jar 实测）抛 InvalidFormatException
//     ⇒ HttpMessageNotReadable ⇒ 400 ProblemDetail "Failed to read request"
//     （detail 文案出自原版 spring-webmvc-6.2.17.jar）；
//   - 合法枚举值 ⇒ 进入 bean 校验/业务（既有 TestCd* 用例覆盖）。
func TestCdKindShapeEvidenceBacked(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := context.Background()

	t.Run("kind 缺失 ⇒ AuditFilter NPE 500 白标", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
		nicdSetJSONBody(c, "{\"cluster\":\"c1\",\"namespace\":\"ns\",\"name\":\"d1\"}")
		s.cdUpdateImageTag(ctx, c, nil)

		if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
			t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"status\":500") || !strings.Contains(body, "Internal Server Error") {
			t.Fatalf("应为 500 白标: %s", body)
		}
		if strings.Contains(body, "Validation failed") || strings.Contains(body, "Failed to read request") {
			t.Fatalf("guard 先于读体/bean 校验，不得出现其文案: %s", body)
		}
	})

	t.Run("kind 空串 ⇒ Failed to read request（ProblemDetail）", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
		nicdSetJSONBody(c, "{\"cluster\":\"c1\",\"namespace\":\"ns\",\"kind\":\"\",\"name\":\"d1\"}")
		s.cdUpdateImageTag(ctx, c, nil)

		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
		}
		ct := string(c.Response.Header.ContentType())
		if ct != "application/problem+json" {
			t.Fatalf("Content-Type = %q, want application/problem+json", ct)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"detail\":\"Failed to read request\"") {
			t.Fatalf("detail 应为 Failed to read request: %s", body)
		}
	})
}
