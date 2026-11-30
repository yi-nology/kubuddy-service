// Package version 是本产品（KuBuddy）的版本单一真相源。
//
// 两个版本概念必须分清：
//
//	· Version —— **KuBuddy 自己的产品版本**（semver，带 v 前缀）。
//	  由构建期 ldflags 注入（见 build.sh / Makefile），未注入时回退到
//	  DefaultVersion。官网版本页、登录页、诊断接口的 platform.version
//	  都读它。
//
//	· UpstreamVersion —— **被复刻的上游版本**（Kuboard v4.3.3.0）。
//	  本项目是上游的 Go 重写，API 契约与上游保持一致 ⇒ 导出配置的
//	  kuboardVersion 记的是**产出这份快照的上游基线**，不是本产品版本。
//	  改它会让与原版的差分门禁报差异 ⇒ 视为契约常量，不随发版变动。
//
// 另有一组构建元信息（Commit / BuildTime），供诊断与官网版本页展示。
package version

import (
	"fmt"
	"runtime"
)

const (
	// DefaultVersion 是未通过 ldflags 注入时的回退版本。
	//
	// ⚠️ 保持与 DefaultVersion 一致的是 **kubuddy** 这个产品身份，
	// 不是上游版本号 —— 上游基线见 UpstreamVersion。
	DefaultVersion = "v0.1.0"

	// UpstreamVersion 是被复刻的上游（Kuboard）版本基线。
	//
	// ⚠️ 这是**接口契约常量**：备份导出的 kuboardVersion 与诊断接口的
	// platform.version 都要与原版逐字一致 ⇒ 差分门禁才不报差异。
	// 本产品发版**不改**它。
	UpstreamVersion = "v4.3.3.0"
)

var (
	// version 由 ldflags -X 注入。
	version = DefaultVersion
	// commit 由 ldflags -X 注入（git rev-parse --short HEAD）。
	commit = ""
	// buildTime 由 ldflags -X 注入（RFC3339）。
	buildTime = ""
)

// Version 返回本产品的版本号（如 v0.1.0）。
func Version() string {
	if version == "" {
		return DefaultVersion
	}
	return version
}

// Commit 返回构建时的 git commit（短 SHA）；未注入时返回空串。
func Commit() string { return commit }

// BuildTime 返回构建时间（RFC3339）；未注入时返回空串。
func BuildTime() string { return buildTime }

// Info 是版本信息的完整视图，用于诊断输出与官网版本页。
type Info struct {
	Version     string `json:"version"`
	Commit      string `json:"commit,omitempty"`
	BuildTime   string `json:"buildTime,omitempty"`
	GoVersion   string `json:"goVersion"`
	Platform    string `json:"platform"`
	UpstreamVer string `json:"upstreamVersion"`
}

// Get 返回当前构建的版本信息快照。
func Get() Info {
	return Info{
		Version:     Version(),
		Commit:      commit,
		BuildTime:   buildTime,
		GoVersion:   runtime.Version(),
		Platform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		UpstreamVer: UpstreamVersion,
	}
}

// String 返回适合展示的一行版本摘要。
func (i Info) String() string {
	s := i.Version
	if i.Commit != "" {
		s += " (" + i.Commit + ")"
	}
	return s
}
