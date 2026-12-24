package service

// 备份导出与系统配置历史的行为固化（2026-11-21 三项修复）：
//
//   · licenses 按 name 升序（对齐原版 BackupService.java:434 orderByAsc("name")）
//   · ConfigLogin.data 掩码**保键序**（对齐原版 LinkedHashMap；map 往返会重排成字典序）
//   · 系统配置历史行裁到 ≤10（对齐原版 SystemConfigService.java:159-162）

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/systemconfig"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func newExportTestDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	// 权限缓存是进程级的（键 = (source, userId)）⇒ 换库不换键 ⇒ 显式驱逐，
	// 等价于生产里「RBAC 写完驱逐」（用例直写库，绕过服务层驱逐点）。
	auth.EvictAllAuthority()
	dsn := fmt.Sprintf("file:export_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(models...); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return d
}

// TestExportSnapshotLicensesOrderByName 钉住许可证导出顺序：
// 原版 orderByAsc("name")，Go 曾是 valid_until desc（同一份数据快照顺序不同）。
func TestExportSnapshotLicensesOrderByName(t *testing.T) {
	d := newExportTestDB(t, &db.TableLicense{})
	now := time.Now()
	later := now.AddDate(1, 0, 0)
	// 故意按 name 降序插入，且让 valid_until 与 name 序相反
	for _, l := range []db.TableLicense{
		{ID: "lic-b", Name: "beta", Content: "b", ValidUntil: &later},
		{ID: "lic-a", Name: "alpha", Content: "a", ValidUntil: &now},
	} {
		if err := d.Create(&l).Error; err != nil {
			t.Fatalf("插入许可证失败: %v", err)
		}
	}
	s := &Services{DB: d}
	spec := &snapshotSpecOut{}
	_ = s.exportSnapshotLicenses(spec)
	if len(spec.Licenses) != 2 {
		t.Fatalf("导出条数 = %d, 期望 2", len(spec.Licenses))
	}
	if spec.Licenses[0].Name != "alpha" || spec.Licenses[1].Name != "beta" {
		t.Errorf("顺序 = [%s, %s], 期望按 name 升序 [alpha, beta]",
			spec.Licenses[0].Name, spec.Licenses[1].Name)
	}
}

// TestExportSnapshotSystemConfigsPreservesKeyOrder 钉住掩码的**键序保持**：
// 原文键序是 zeta→oidcClientSecret→alpha→webhookSharedSecret（非字典序），
// 掩码后除密钥值被换成占位符外必须**逐字节同序**。
func TestExportSnapshotSystemConfigsPreservesKeyOrder(t *testing.T) {
	d := newExportTestDB(t, &db.TableSystemConfig{})
	now := time.Now()
	const stored = `{"zeta":"keep","oidcClientSecret":"s3cr3t","alpha":1,"webhookSharedSecret":"wh"}`
	if err := d.Create(&db.TableSystemConfig{
		ID: "00000000500", Name: "ConfigLogin", Value: stored,
		IsCurrent: true, TargetType: "cn.kuboard.systemconfig.config.ConfigLogin",
		TargetService: "kuboard-server", CreateTime: now, UpdateTime: now,
	}).Error; err != nil {
		t.Fatalf("插入系统配置失败: %v", err)
	}
	s := &Services{DB: d}
	spec := &snapshotSpecOut{}
	_ = s.exportSnapshotSystemConfigs(spec)
	if len(spec.SystemConfigs) != 1 {
		t.Fatalf("导出条数 = %d, 期望 1", len(spec.SystemConfigs))
	}
	got := string(spec.SystemConfigs[0].Data)
	want := `{"zeta":"keep","oidcClientSecret":"<excluded>","alpha":1,"webhookSharedSecret":"<excluded>"}`
	if got != want {
		t.Errorf("掩码后字节不保序\n got: %s\nwant: %s", got, want)
	}
	if strings.Contains(got, "s3cr3t") || strings.Contains(got, "\"wh\"") {
		t.Errorf("明文泄漏: %s", got)
	}
	// 反向证明：map 往返（字典序）的结果必须与保序结果不同——
	// 若哪天退回 map 实现，此断言会红。
	var m map[string]json.RawMessage
	_ = json.Unmarshal([]byte(stored), &m)
	if b, _ := json.Marshal(m); string(b) == got {
		t.Error("掩码结果与 map 字典序一致 ⇒ 键序保持失效")
	}
}

// TestSystemConfigHistoryTrimmedTo10 钉住历史行裁剪：
// 连续保存 11 次 ⇒ 该 name 的行数稳态 10（对齐原版 size>10 删最旧一条）。
func TestSystemConfigHistoryTrimmedTo10(t *testing.T) {
	s := newSystemConfigServices(t)
	const original = `{"enableOidc":false,"initPasswordValidDays":3,"modifyPasswordValidDays":90}`
	putSystemConfig(t, s, "00000000500", "ConfigLogin", original)

	for i := range 11 {
		body := fmt.Sprintf(
			`{"metadata":{"uid":"00000000500"},"spec":{"data":{"enableOidc":%t,"initPasswordValidDays":3,"modifyPasswordValidDays":90}}}`,
			i%2 == 0)
		c := app.NewContext(0)
		c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000500")
		fixJSONBody(c, body)
		s.updateSystemConfigById(context.TODO(), c,
			&systemconfig.SystemConfigControllerUpdateSystemConfigByIdReq{UID: "00000000500"})
		if v, ok := c.Get(response.AuditRespBodyKey); ok {
			if raw, ok := v.([]byte); ok && strings.Contains(string(raw), "\"code\":400") {
				t.Fatalf("第 %d 次保存被拒: %s", i+1, raw)
			}
		}
	}

	var count int64
	if err := s.DB.Model(&db.TableSystemConfig{}).
		Where("name = ?", "ConfigLogin").Count(&count).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if count != 10 {
		t.Errorf("历史行总数 = %d, 期望 10（11 次保存后裁到上限）", count)
	}
}
