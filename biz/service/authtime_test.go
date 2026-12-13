package service

import (
	"context"
	"strings"
	"testing"
	"time"
)

// mkEntry 构造条目：ts 由 time 字符串回解析（与 stampAuthTimeEntry 同路径）。
func mkEntry(t *testing.T, ts, hash string) *authTimeEntry {
	t.Helper()
	created, err := time.Parse(authTimeLayout, ts)
	if err != nil {
		t.Fatalf("解析 ts失败: %v", err)
	}
	return &authTimeEntry{created: created, hash: hash, signed: ts + "#x#" + hash}
}

// signed 组一段合法头：ts#md5(ts+salt)#hash。
func signed(ts, salt, hash string) string {
	return ts + "#" + md5HexString(ts+salt) + "#" + hash
}

// 三条拒绝文案钉死逐字（原版 KuboardUserAuthorityFactory 抛出的字符串，
// CustomAccessDeniedHandler 据 BAD_REQUEST 前缀渲染 400）。
func TestAuthTimeMessagesVerbatim(t *testing.T) {
	wantFormat := "BAD_REQUEST 请求头中的 Kb-Auth-Time 格式不合法，正确的格式为 2024-02-14T09:30:08.000+08:00#{signData}#{hash}，请使用 /api/auth.kuboard.cn/v4/menu 接口返回的 .authTimeAndSign"
	wantSign := "BAD_REQUEST 请求头中的 Kb-Auth-Time 签名不合法，请刷新页面，或使用 /api/auth.kuboard.cn/v4/menu 接口返回的 .authTimeAndSign"
	wantChanged := "BAD_REQUEST 您的授权信息已发生变化，请刷新页面，或重新获取接口请求头中的 Kb-Auth-Time"
	if authTimeMsgFormat != wantFormat {
		t.Errorf("格式文案漂移:\n got %q\nwant %q", authTimeMsgFormat, wantFormat)
	}
	if authTimeMsgSign != wantSign {
		t.Errorf("签名文案漂移:\n got %q\nwant %q", authTimeMsgSign, wantSign)
	}
	if authTimeMsgChanged != wantChanged {
		t.Errorf("变更文案漂移:\n got %q\nwant %q", authTimeMsgChanged, wantChanged)
	}
}

// ts 字符串往返必须保持毫秒精度相等 —— evaluateAuthTime 的 Equal 分支
// 依赖「条目 created（由 ts 回解析）」与「入站 ts（同 layout 解析）」同精度。
func TestAuthTimeLayoutRoundTripMillisecond(t *testing.T) {
	now := time.Now()
	ts := now.Format(authTimeLayout)
	parsed, err := time.Parse(authTimeLayout, ts)
	if err != nil {
		t.Fatalf("回解析失败: %v", err)
	}
	if !parsed.Equal(parsed.Truncate(time.Millisecond)) {
		t.Errorf("ts 含亚毫秒精度: %v", parsed)
	}
	// 同一 ts 两次解析必须 Equal（否则「相等放行」分支永假）。
	again, _ := time.Parse(authTimeLayout, ts)
	if !parsed.Equal(again) {
		t.Errorf("同 ts 解析不相等: %v vs %v", parsed, again)
	}
}

func TestEvaluateAuthTime(t *testing.T) {
	const salt = "salt-32"
	tsNew := time.Now().Format(authTimeLayout)
	tsOld := time.Now().Add(-time.Hour).Format(authTimeLayout)
	e := mkEntry(t, tsNew, "HASH_A")

	cases := []struct {
		name    string
		header  string
		entry   *authTimeEntry
		reload  func() *authTimeEntry
		wantMsg string
		wantOK  bool
	}{
		{name: "空头放行", header: "", entry: e, wantOK: true},
		{
			name: "无分隔符 ⇒ 格式错", header: "garbage", entry: e,
			wantMsg: authTimeMsgFormat,
		},
		{
			name: "仅两段 ⇒ 格式错（原版 try 内取 spliced[2] 越界）",
			// 两段但 ts 合法、签名也合法：仍必须先因段数不足报格式错。
			header: signed(tsNew, salt, "H")[:len(tsNew)+1+32], entry: e,
			wantMsg: authTimeMsgFormat,
		},
		{
			name: "ts 不可解析 ⇒ 格式错", header: "not-a-time#a#b", entry: e,
			wantMsg: authTimeMsgFormat,
		},
		{
			name:   "签名不匹配 ⇒ 签名错",
			header: tsNew + "#" + strings.Repeat("0", 32) + "#HASH_A", entry: e,
			wantMsg: authTimeMsgSign,
		},
		{
			name: "hash 相等 ⇒ 放行", header: signed(tsOld, salt, "HASH_A"), entry: e,
			wantOK: true,
		},
		{
			name: "ts 相等 + hash 不等 ⇒ 放行（原版 equals 分支）",
			// 条目 ts 与头 ts 同值：用同一条目的 ts 构造不同 hash 的头。
			header: signed(tsNew, salt, "HASH_B"), entry: e,
			wantOK: true,
		},
		{
			name:   "ts 更早 + hash 不等 ⇒ 拒绝（授权已变化）",
			header: signed(tsOld, salt, "HASH_B"), entry: e,
			wantMsg: authTimeMsgChanged,
		},
		{
			name:   "ts 更新 + hash 不等 ⇒ 重建后放行",
			header: signed(time.Now().Add(time.Hour).Format(authTimeLayout), salt, "HASH_B"),
			entry:  e,
			reload: func() *authTimeEntry { return mkEntry(t, tsNew, "HASH_B") },
			wantOK: true,
		},
		{
			name:   "无条目 + 按需加载成功且 hash 相等 ⇒ 放行",
			header: signed(tsNew, salt, "HASH_A"), entry: nil,
			reload: func() *authTimeEntry { return e },
			wantOK: true,
		},
		{
			name:   "无条目 + 加载失败 ⇒ 放行（不让服务端故障伪装成 400）",
			header: signed(tsNew, salt, "HASH_A"), entry: nil,
			reload: func() *authTimeEntry { return nil },
			wantOK: true,
		},
		{
			name: "四段头只取前三段", header: signed(tsNew, salt, "HASH_A") + "#extra",
			entry: e, wantOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reload := tc.reload
			if reload == nil {
				reload = func() *authTimeEntry { return e }
			}
			msg, ok := evaluateAuthTime(tc.header, salt, tc.entry, reload)
			if ok != tc.wantOK {
				t.Errorf("ok=%v want %v (msg=%q)", ok, tc.wantOK, msg)
			}
			if msg != tc.wantMsg {
				t.Errorf("msg=%q want %q", msg, tc.wantMsg)
			}
		})
	}
}

// 条目 TTL：对齐原版 Caffeine expireAfterWrite=5 分钟 —— 过期读取必须视作未命中
// （触发按需重建），未过期读取原样返回。
func TestAuthTimeEntryTTL(t *testing.T) {
	const uid = "ttl-test-user"
	t.Cleanup(func() { evictAuthTimeEntry(uid) })

	fresh := &authTimeEntry{created: time.Now(), hash: "H", signed: "x"}
	storeAuthTimeEntry(uid, fresh)
	if got := loadAuthTimeEntry(uid); got != fresh {
		t.Fatalf("未过期条目应命中: got %v", got)
	}

	stale := &authTimeEntry{created: time.Now().Add(-authTimeEntryTTL - time.Second), hash: "H", signed: "x"}
	storeAuthTimeEntry(uid, stale)
	if got := loadAuthTimeEntry(uid); got != nil {
		t.Fatalf("过期条目应视作未命中: got %v", got)
	}
	if e, err := authTimeEntryStore.Get(context.Background(), uid); err == nil && e != nil {
		t.Fatal("过期条目应被顺手清除")
	}
}

// 空盐：AuthTimeSalt 读取失败时 signAuthTime 与校验同按 "" 降级 ⇒ 两侧仍自洽。
func TestEvaluateAuthTimeEmptySaltConsistent(t *testing.T) {
	ts := time.Now().Format(authTimeLayout)
	e := mkEntry(t, ts, "H")
	msg, ok := evaluateAuthTime(signed(ts, "", "H"), "", e, func() *authTimeEntry { return e })
	if !ok || msg != "" {
		t.Fatalf("空盐自洽应放行, msg=%q ok=%v", msg, ok)
	}
}

// 重建触发计数：hash 不等且 ts 更新时必须真的走一次 reload（原版 evict+getCached）。
func TestEvaluateAuthTimeNewerTriggersReload(t *testing.T) {
	const salt = "s"
	e := mkEntry(t, time.Now().Format(authTimeLayout), "H1")
	future := time.Now().Add(2 * time.Hour).Format(authTimeLayout)
	calls := 0
	msg, ok := evaluateAuthTime(signed(future, salt, "H2"), salt, e, func() *authTimeEntry {
		calls++
		return e
	})
	if !ok || msg != "" {
		t.Fatalf("应放行, msg=%q ok=%v", msg, ok)
	}
	if calls != 1 {
		t.Errorf("reload 调用次数=%d want 1", calls)
	}
}
