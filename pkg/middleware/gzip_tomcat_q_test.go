package middleware

// Tomcat10.1.53 Accept-Encoding 实测向量表（work/probe-tails/ProbeGzip：
// AcceptEncoding.parse 级 + CompressionConfig.useCompression 端到端双输出）。
//
// 与旧宽松口径（畸形 q 按 1、* 展开、整头短路）的三类差异全部按实测收口：
//  ① 畸形/越界权重（q=abc/q=2/q=1.5/q=1e-3/q=.5/q=01/q=0.0001）⇒ token 丢弃；
//  ② 「*」不展开（useCompression 只 equalsIgnoreCase("gzip")）；
//  ③ 逐 token 判定（gzip;q=0, gzip 后者救回）。

import "testing"

// TestGzipTomcatAcceptVectors逐条镜像 ProbeGzip 的 USE 决策。
func TestGzipTomcatAcceptVectors(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		// 基本形态
		{"gzip", true},
		{"GZIP", true},
		{"identity, gzip", true},
		{"gzip, deflate, br", true},
		{"br, gzip;q=0.5", true},
		{" gzip ; q=0.5 ", true},
		{"gzip;q=0.001", true},
		{"deflate", false},
		{"br", false},
		{"x-gzip", false},
		// 畸形/越界 q ⇒ 0.0 丢弃（旧宽松口径按 1 接受，实测推翻）
		{"gzip;q=abc", false},
		{"gzip ; q = abc", false},
		{"gzip;q=2", false},
		{"gzip;q=1.5", false},
		{"gzip;q=1e-3", false},
		{"gzip;q=.5", false},
		{"gzip;q=01", false},
		{"gzip;q=0.0001", false}, // 4 位小数被截断成 0.000 ⇒ 0
		// q=0 家族
		{"gzip;q=0", false},
		{"gzip;q=0.000", false},
		// 「*」不展开（旧断言「触发」实测推翻）
		{"*", false},
		{"*;q=1", false},
		{"*;q=0", false},
		{"*;q=abc", false},
		{"*;q=1, gzip;q=0", false},
		// 逐 token 而非整头短路
		{"gzip;q=0, gzip", true},
		{"gzip;q=abc, gzip", true},
		{"br, gzip;q=0.9, *;q=1", true},
	}
	for _, tc := range cases {
		if got := acceptsGzip([][]byte{[]byte(tc.header)}); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, 期望 %v（ProbeGzip 实测）", tc.header, got, tc.want)
		}
	}
}

// TestGzipTomcatWeightPrecision 钉住 readWeight 的权重精度语义
// （小数 3 位截断、q>1 判 0、';' 直接结束 = 权重 1）。
func TestGzipTomcatWeightPrecision(t *testing.T) {
	cases := []struct {
		header string
		wantQ  float64 // 期望 gzip token 的权重；0 = 无 gzip token
	}{
		{"gzip", 1},
		{"gzip;", 1},          // ';' 后直接结束 ⇒ 1.0
		{"gzip;, deflate", 1}, // ';' 后紧跟逗号 ⇒ 1.0（逗号被消费）
		{"gzip;q=0.5", 0.5},
		{"gzip;q=0.123456", 0.123}, // 3 位截断
		{"gzip;q=1", 1},
		{"gzip;q=abc", 0},
		{"gzip;q=2", 0},
		{"gzip;q=0", 0},
	}
	for _, tc := range cases {
		var q float64
		for _, tok := range parseAcceptEncodingTokens(tc.header) {
			if tok.encoding == "gzip" {
				q = tok.quality
			}
		}
		if q != tc.wantQ {
			t.Errorf("parse(%q) gzip q = %v, 期望 %v", tc.header, q, tc.wantQ)
		}
	}
}
