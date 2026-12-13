package service

import (
	"strings"
	"testing"
)

// applyExportSlice 的行为钉住（对应原版导出的「已选 N 项 / 当前页 N 行」两档）。
func TestApplyExportSlice(t *testing.T) {
	rows := []*exportRow{
		{id: "a", name: "r1"},
		{id: "b", name: "r2"},
		{id: "c", name: "r3"},
		{id: "d", name: "r4"},
		{id: "e", name: "r5"},
	}

	t.Run("未指定档位时原样返回", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 0, 0)
		if len(got) != len(rows) {
			t.Fatalf("want %d rows, got %d", len(rows), len(got))
		}
	})

	t.Run("按 id 选取已选行", func(t *testing.T) {
		got := applyExportSlice(rows, []string{"c", "a"}, 0, 0)
		if len(got) != 2 || got[0].id != "a" || got[1].id != "c" {
			t.Fatalf("want [a c], got %+v", got)
		}
	})

	t.Run("按 id 选取时忽略未知 id", func(t *testing.T) {
		got := applyExportSlice(rows, []string{"zzz"}, 0, 0)
		if len(got) != 0 {
			t.Fatalf("want 0 rows, got %d", len(got))
		}
	})

	t.Run("取第一页", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 1, 2)
		if len(got) != 2 || got[0].id != "a" || got[1].id != "b" {
			t.Fatalf("want [a b], got %+v", got)
		}
	})

	t.Run("取第二页", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 2, 2)
		if len(got) != 2 || got[0].id != "c" || got[1].id != "d" {
			t.Fatalf("want [c d], got %+v", got)
		}
	})

	t.Run("页码缺省按第一页", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 0, 2)
		if len(got) != 2 || got[0].id != "a" {
			t.Fatalf("want [a b], got %+v", got)
		}
	})

	t.Run("越界返回空", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 9, 2)
		if len(got) != 0 {
			t.Fatalf("want 0 rows, got %d", len(got))
		}
	})

	t.Run("尾页不足整页", func(t *testing.T) {
		got := applyExportSlice(rows, nil, 3, 2)
		if len(got) != 1 || got[0].id != "e" {
			t.Fatalf("want [e], got %+v", got)
		}
	})
}

func TestExportCSVTrailingNewline(t *testing.T) {
	rows := []*exportRow{
		{cells: []string{"a", "b"}},
		{cells: []string{"c", "d"}},
	}

	// 服务端口径（原版服务端导出）：末行后**有** CRLF。
	withTail := string(exportCSV([]string{"h1", "h2"}, rows, false))
	if !strings.HasSuffix(withTail, "d\r\n") {
		t.Fatalf("服务端口径应以 CRLF 结尾：%q", withTail)
	}

	// 前端口径（原版「已选 / 当前页」两档前端拼 CSV）：末行后**没有**换行。
	noTail := string(exportCSV([]string{"h1", "h2"}, rows, true))
	if strings.HasSuffix(noTail, "\r\n") {
		t.Fatalf("前端口径不应有尾部换行：%q", noTail)
	}
	if noTail != "\uFEFFh1,h2\r\na,b\r\nc,d" {
		t.Fatalf("前端口径内容不符：%q", noTail)
	}
}
