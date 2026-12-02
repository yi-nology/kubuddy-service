package config

import "testing"

// TestParseDataSizeBytes 钉住 Spring DataSize.parse 的语义（上游
// DiagnosticsService.parseMaxHttpRequestHeaderSize 用它算 maxRequestHeaderBytes）。
//
// 上游真相源：org.springframework.util.unit.DataSize.parse ——
// 纯数字按字节；后缀 B/K/M/G/T/P（与 KB/MB/GB/TB/PB 等价）按 1024 进位；
// 非法输入抛 IllegalArgumentException（上游捕获后把该字段置 null）。
func TestParseDataSizeBytes(t *testing.T) {
	ok := []struct {
		in   string
		want int64
	}{
		{"32KB", 32768},
		{"32kb", 32768},
		{"32768", 32768},
		{"1MB", 1024 * 1024},
		{"1M", 1024 * 1024},
		{"512B", 512},
		{"1GB", 1024 * 1024 * 1024},
		{"2TB", 2 * 1024 * 1024 * 1024 * 1024},
		{" 32KB ", 32768},
	}
	for _, c := range ok {
		got, err := ParseDataSizeBytes(c.in)
		if err != nil {
			t.Errorf("ParseDataSizeBytes(%q) 报错: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseDataSizeBytes(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	bad := []string{"", "   ", "abc", "32XB", "1.5MB", "KB", "-"}
	for _, in := range bad {
		if _, err := ParseDataSizeBytes(in); err == nil {
			t.Errorf("ParseDataSizeBytes(%q) 应报错（上游抛 IllegalArgumentException）", in)
		}
	}
}
