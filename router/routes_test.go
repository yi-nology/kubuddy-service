package router

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/hlog"
)

// goldenPath 是路由表的基准文件（METHOD + PATH，每行一条，字典序）。
const goldenPath = "routes.golden.txt"

// routeTable 把 Hertz 路由树摊平成「METHOD PATH」清单。
//
// 用 h.Routes()（遍历路由树）而不是解析生成物源码 ⇒ 拿到的是**真正注册进去**的
// 路径，与「生成物里写了什么」解耦：IDL 拆分后生成物分成 14 个包，但对外契约
// （方法 + 路径）必须逐条不变。
func routeTable() string {
	// Hertz 注册路由时会用 SystemLogger 打 Debug 日志（每条一条）⇒
	// 168 条路由会把测试输出淹掉。这里把级别提到 Fatal，只在失败时才有噪音。
	hlog.SetLevel(hlog.LevelFatal)
	h := server.New()
	GeneratedRegister(h)
	lines := make([]string, 0, 512)
	for _, r := range h.Routes() {
		lines = append(lines, r.Method+" "+r.Path)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// TestRouteTableGolden 把当前路由表与 golden 逐字节比对。
//
// 为什么要有这道门禁：IDL 按域拆分后，168 条路由从「一个 router 包」变成
// 「14 个 router 包」，注册顺序也随 hz 的并入顺序变了。Hertz 的路由树按
// static > param > any 优先级匹配，理论上顺序无关 —— 但「理论上」不是证据。
// 这条门禁把「拆分前后对外路由面逐条一致」变成可复跑的断言。
//
// 更新基准：UPDATE_GOLDEN=1 go test ./router/
func TestRouteTableGolden(t *testing.T) {
	got := routeTable()
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		if os.Getenv("UPDATE_GOLDEN") == "1" {
			if werr := os.WriteFile(goldenPath, []byte(got), 0o644); werr != nil {
				t.Fatalf("写 golden 失败: %v", werr)
			}
			t.Logf("已更新 golden（%d 行）", strings.Count(got, "\n"))
			return
		}
		t.Fatalf("读 golden 失败: %v（UPDATE_GOLDEN=1 可重新生成）", err)
	}
	// ⚠️ UPDATE_GOLDEN 必须在**内容不一致**时也能刷新。
	// 历史实现只在「读文件失败」分支里认这个开关 ⇒ 注释里写的
	// 「UPDATE_GOLDEN=1 可重新生成」在 golden 已存在时是**假的**
	// （只能先手动删文件才能重建）⇒ 路由面变更后极易踩空。
	if got != string(want) && os.Getenv("UPDATE_GOLDEN") == "1" {
		if werr := os.WriteFile(goldenPath, []byte(got), 0o644); werr != nil {
			t.Fatalf("写 golden 失败: %v", werr)
		}
		t.Logf("已更新 golden（%d 行）", strings.Count(got, "\n"))
		return
	}
	if got != string(want) {
		gotSet := strings.Split(got, "\n")
		wantSet := strings.Split(string(want), "\n")
		for _, line := range diffLines(gotSet, wantSet) {
			t.Error(line)
		}
		t.Errorf("路由表与 golden 不一致（实际 %d 行 / golden %d 行）",
			len(gotSet)-1, len(wantSet)-1)
	}
}

// diffLines 输出两侧路线集合的对称差，便于定位。
func diffLines(got, want []string) []string {
	inGot := map[string]bool{}
	for _, l := range got {
		inGot[l] = true
	}
	inWant := map[string]bool{}
	for _, l := range want {
		inWant[l] = true
	}
	var out []string
	for _, l := range got {
		if !inWant[l] {
			out = append(out, "只有实际有: "+l)
		}
	}
	for _, l := range want {
		if !inGot[l] {
			out = append(out, "只有 golden 有: "+l)
		}
	}
	return out
}
