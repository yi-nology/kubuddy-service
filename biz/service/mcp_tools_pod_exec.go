package service

// MCP Pod exec 工具（对应原版 cn.kuboard.mcp.tool.PodExecTools 与
// cn.kuboard.mcp.tool.exec.PodExecPolicy）。
//
// 两条工具：
//   - exec_pod       —— **只读**诊断命令，直接暴露（不在 WriteToolRegistry 里）。
//   - exec_pod_change—— 任意命令，**只能经 plan 审批流**调用（PlanOnly）。
//
// 只读路径必须过 PodExecPolicy 的五道判定（否则等于放开任意命令执行）：
//  1. 命令长度 ≤ 4096（PodExecPolicy.java:10 / :207-208）；
//  2. 不含 shell 元字符 ";&|><$\…\" 与换行（:12 / :210-223）；
//  3. token 数 ≤ 32（:11 / :234-235）；
//  4. 可执行文件不在 130 项拒绝名单（:14-145 / :238-241）；
//  5. 可执行文件在只读白名单（默认 53 项，:146-200 / :252-254）。
//
// 容器内执行走 apiserver 的 exec WebSocket（v4.channel.k8s.io），
// 与浏览器终端通道（biz/service/execws_server.go）同一套帧协议，
// 但**不**开 stdin/tty：跑一条命令、读 stdout/stderr、取退出码。

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/gorilla/websocket"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------- 策略常量（对应 PodExecPolicy.java） ----------

const (
	// podExecMaxCommandLength 是单条命令的最大长度（PodExecPolicy.java:10）。
	podExecMaxCommandLength = 4096
	// podExecMaxArgvSegments 是单条命令的最大参数个数（PodExecPolicy.java:11）。
	podExecMaxArgvSegments = 32
	// podExecShellMetacharacters 是禁止出现的 shell 元字符（PodExecPolicy.java:12）。
	podExecShellMetacharacters = ";&|><$`(){}\\"
	// podExecPolicyApproval / podExecPolicyReadOnly / podExecPolicyDisabled
	// 是 PodExecConfig.policy 的三个取值（ConfigMcp.java:589-591）。
	podExecPolicyApproval = "APPROVAL"
	podExecPolicyReadOnly = "READONLY"
	podExecPolicyDisabled = "DISABLED"
)

const (
	// podExecDefaultTimeoutSeconds 是未传 timeoutSeconds 时的默认超时
	// （PodExecTools.java:368）。
	podExecDefaultTimeoutSeconds = 30
	// podExecMaxTimeoutSeconds 是 maxTimeoutSeconds 的默认值
	// （ConfigMcp.java:601，默认 120）。
	podExecMaxTimeoutSeconds = 120
	// podExecMaxOutputBytes 是单次 stdout+stderr 合计字节上限
	// （ConfigMcp.java:607，默认 256KB）。
	podExecMaxOutputBytes = 262144
	// podExecMaxConcurrentPerUser 是单用户并发 exec 上限
	// （ConfigMcp.java:613，默认 4）。
	podExecMaxConcurrentPerUser = 4
)

// podExecDenyCommands 是只读路径的拒绝名单（PodExecPolicy.java:14-145，**130 项**）。
//
// 语义：这些命令要么能执行别的命令（sh / xargs / find / env …），
// 要么会改动状态（rm / cp / chmod / curl …）⇒ 只读路径一律拒绝。
var podExecDenyCommands = map[string]bool{
	"sh":          true,
	"bash":        true,
	"zsh":         true,
	"dash":        true,
	"ash":         true,
	"ksh":         true,
	"csh":         true,
	"tcsh":        true,
	"fish":        true,
	"mksh":        true,
	"busybox":     true,
	"perl":        true,
	"python":      true,
	"python2":     true,
	"python3":     true,
	"ruby":        true,
	"node":        true,
	"nodejs":      true,
	"php":         true,
	"java":        true,
	"lua":         true,
	"awk":         true,
	"gawk":        true,
	"mawk":        true,
	"sed":         true,
	"env":         true,
	"xargs":       true,
	"find":        true,
	"timeout":     true,
	"nice":        true,
	"nohup":       true,
	"setsid":      true,
	"stdbuf":      true,
	"watch":       true,
	"script":      true,
	"eval":        true,
	"exec":        true,
	"source":      true,
	"command":     true,
	"time":        true,
	"stdin":       true,
	"su":          true,
	"sudo":        true,
	"doas":        true,
	"nsenter":     true,
	"chroot":      true,
	"unshare":     true,
	"setpriv":     true,
	"capsh":       true,
	"mount":       true,
	"umount":      true,
	"pivot_root":  true,
	"switch_root": true,
	"kubectl":     true,
	"oc":          true,
	"k3s":         true,
	"crictl":      true,
	"ctr":         true,
	"nerdctl":     true,
	"docker":      true,
	"podman":      true,
	"runc":        true,
	"cgroup":      true,
	"systemctl":   true,
	"service":     true,
	"systemd-run": true,
	"at":          true,
	"crontab":     true,
	"batch":       true,
	"curl":        true,
	"wget":        true,
	"nc":          true,
	"ncat":        true,
	"netcat":      true,
	"socat":       true,
	"telnet":      true,
	"ssh":         true,
	"scp":         true,
	"sftp":        true,
	"rsync":       true,
	"tee":         true,
	"dd":          true,
	"cp":          true,
	"mv":          true,
	"rm":          true,
	"mkdir":       true,
	"rmdir":       true,
	"touch":       true,
	"chmod":       true,
	"chown":       true,
	"chgrp":       true,
	"ln":          true,
	"kill":        true,
	"killall":     true,
	"pkill":       true,
	"reboot":      true,
	"shutdown":    true,
	"poweroff":    true,
	"halt":        true,
	"truncate":    true,
	"shred":       true,
	"install":     true,
	"unlink":      true,
	"mktemp":      true,
	"mknod":       true,
	"mkfifo":      true,
	"traceroute6": true,
	"vi":          true,
	"vim":         true,
	"nvim":        true,
	"nano":        true,
	"emacs":       true,
	"ed":          true,
	"less":        true,
	"more":        true,
	"screen":      true,
	"tmux":        true,
	"expect":      true,
	"git":         true,
	"make":        true,
	"cmake":       true,
	"pip":         true,
	"pip3":        true,
	"npm":         true,
	"yarn":        true,
	"apt":         true,
	"apt-get":     true,
	"yum":         true,
	"dnf":         true,
	"apk":         true,
}

// podExecDefaultReadOnlyCommands 是只读白名单（PodExecPolicy.java:146-200，**53 项**）。
//
// 可由系统配置 ConfigMcp.podExec.readOnlyCommands 覆盖（空列表 = 用这份默认）。
var podExecDefaultReadOnlyCommands = []string{
	"ls",
	"cat",
	"head",
	"tail",
	"grep",
	"egrep",
	"fgrep",
	"wc",
	"stat",
	"file",
	"echo",
	"pwd",
	"whoami",
	"id",
	"groups",
	"hostname",
	"uname",
	"date",
	"printenv",
	"ps",
	"top",
	"df",
	"du",
	"free",
	"uptime",
	"dmesg",
	"vmstat",
	"iostat",
	"mpstat",
	"lsblk",
	"blkid",
	"netstat",
	"ss",
	"dig",
	"nslookup",
	"ping",
	"host",
	"traceroute",
	"journalctl",
	"jq",
	"column",
	"tr",
	"cut",
	"basename",
	"dirname",
	"realpath",
	"readlink",
	"md5sum",
	"sha1sum",
	"sha256sum",
	"getent",
	"locale",
	"tty",
}

// ---------- 策略判定（对应 PodExecPolicy） ----------

// podExecDecision 对应原版 PodExecPolicy.Decision。
type podExecDecision int

const (
	// podExecAllow 放行。
	podExecAllow podExecDecision = iota
	// podExecDeny 拒绝。
	podExecDeny
	// podExecRequireApproval 需要人工审批（只读路径不会走到这里）。
	podExecRequireApproval
)

// podExecVerdict 对应原版 PodExecPolicy.ReadOnlyVerdict。
type podExecVerdict struct {
	readOnly bool
	reason   string
}

// podExecEvaluateReadOnly 判定命令是否满足只读策略。
//
// 逐条对齐 PodExecPolicy.evaluateReadOnly（:205-261）：顺序、判定文案逐字照抄。
func podExecEvaluateReadOnly(command string, allowlist []string) podExecVerdict {
	if command == "" || strings.TrimSpace(command) == "" {
		return podExecVerdict{readOnly: false, reason: "command is empty"}
	}
	if len(command) > podExecMaxCommandLength {
		return podExecVerdict{readOnly: false, reason: fmt.Sprintf(
			"command is too long (max %d chars)", podExecMaxCommandLength)}
	}
	for i := range len(command) {
		c := command[i]
		if strings.IndexByte(podExecShellMetacharacters, c) >= 0 {
			return podExecVerdict{readOnly: false, reason: fmt.Sprintf(
				"command contains shell metacharacter '%c'; only a single simple command is allowed "+
					"(use grep -e instead of '|' in regular expressions)", c)}
		}
		if c == 10 || c == 13 {
			return podExecVerdict{readOnly: false, reason: "command contains a line break; only a single command is allowed"}
		}
	}
	tokens, err := podExecTokenize(command)
	if err != nil {
		return podExecVerdict{readOnly: false, reason: err.Error()}
	}
	if len(tokens) == 0 {
		return podExecVerdict{readOnly: false, reason: "command is empty"}
	}
	if len(tokens) > podExecMaxArgvSegments {
		return podExecVerdict{readOnly: false, reason: fmt.Sprintf(
			"command has too many arguments (max %d)", podExecMaxArgvSegments)}
	}
	executable := podExecBaseName(tokens[0])
	if podExecDenyCommands[executable] {
		return podExecVerdict{readOnly: false, reason: fmt.Sprintf(
			"command '%s' is not allowed in the read-only path "+
				"(it can execute other commands or modify state)", executable)}
	}
	allowed := make(map[string]bool, len(allowlist))
	for _, item := range allowlist {
		if strings.TrimSpace(item) == "" {
			continue
		}
		allowed[podExecBaseName(strings.TrimSpace(item))] = true
	}
	if !allowed[executable] {
		return podExecVerdict{readOnly: false, reason: fmt.Sprintf(
			"command '%s' is not in the read-only allow list", executable)}
	}
	return podExecVerdict{readOnly: true}
}

// podExecTokenize 按空白切词并处理引号（对应 PodExecPolicy.tokenize，:281-315）。
//
// 与原版同款：引号内的空白**不**切词；引号未闭合 ⇒ 报错
// "command has an unterminated quote"。
func podExecTokenize(command string) ([]string, error) {
	tokens := make([]string, 0, 8)
	var cur strings.Builder
	inSingle, inDouble, started := false, false, false
	for i := range len(command) {
		c := command[i]
		switch {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
			started = true
		case c == '"' && !inSingle:
			inDouble = !inDouble
			started = true
		case inSingle || inDouble || !isSpaceByte(c):
			cur.WriteByte(c)
			started = true
		case started:
			tokens = append(tokens, cur.String())
			cur.Reset()
			started = false
		}
	}
	if inSingle || inDouble {
		return nil, errors.New("command has an unterminated quote")
	}
	if started {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// isSpaceByte 判定是否 Java 的 Character.isWhitespace 覆盖的空白。
func isSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

// podExecBaseName 取路径末段（对应 PodExecPolicy.baseName，:317-324）。
func podExecBaseName(path string) string {
	if _, after, ok := strings.CutLast(path, "/"); ok {
		return after
	}
	return path
}

// podExecBuildArgv 构造 argv（对应 PodExecPolicy.buildArgv，:263-266）。
//
// shell=true ⇒ ["/bin/sh","-c",trimmed]（原版固定走 shell）。
func podExecBuildArgv(command string, shell bool) []string {
	trimmed := strings.TrimSpace(command)
	if !shell {
		return []string{trimmed}
	}
	return []string{"/bin/sh", "-c", trimmed}
}

// podExecDecide 按策略决定放行与否（对应 PodExecPolicy.decide，:268-279）。
//
//   - DISABLED ⇒ 一律 DENY；
//   - READONLY ⇒ 只读路径 ALLOW、变更路径 DENY；
//   - APPROVAL（默认）⇒ 只读 ALLOW、变更 REQUIRE_APPROVAL。
func podExecDecide(policy string, readOnly bool) podExecDecision {
	normalized := podExecPolicyApproval
	if policy != "" {
		normalized = strings.ToUpper(strings.TrimSpace(policy))
	}
	switch normalized {
	case podExecPolicyDisabled:
		return podExecDeny
	case podExecPolicyReadOnly:
		if readOnly {
			return podExecAllow
		}
		return podExecDeny
	default:
		if readOnly {
			return podExecAllow
		}
		return podExecRequireApproval
	}
}

// ---------- 配置（对应 ConfigMcp.PodExecConfig） ----------

// podExecConfig 是 Pod exec 子配置的复刻（ConfigMcp.java:583-742）。
type podExecConfig struct {
	enabled              bool
	policy               string
	readOnlyCommands     []string
	maxTimeoutSeconds    int
	maxOutputBytes       int
	maxConcurrentPerUser int
}

// podExecConfigOverride 供单测注入；生产恒 nil ⇒ 用上游默认值。
var podExecConfigOverride *podExecConfig

// podExecCurrentConfig 取当前 Pod exec 配置。
//
// 对齐上游 ConfigMcp.PodExecConfig（ConfigMcp.java:583-613）：值来自系统配置的
// ConfigMcp.podExec 子对象（上游 ConfigMcp.java:101），缺省时用上游默认值
// （enabled=true / policy=APPROVAL / maxTimeoutSeconds=120 /
// maxOutputBytes=256KB / maxConcurrentPerUser=4）。
//
// ⚠️ 此前本函数**硬编码**上游默认值（原注释称 sysconf.ConfigMcp 没有 podExec
// 子配置）—— A1 批次已在 pkg/sysconf/config_mcp.go 补上 PodExec 子配置
// （ConfigMcpPodExec，6 个字段）⇒ 现在改为真读配置，管理员在配置页改
// podExec.policy / maxTimeoutSeconds / maxOutputBytes / maxConcurrentPerUser
// 才会真正生效。
func podExecCurrentConfig() podExecConfig {
	if podExecConfigOverride != nil {
		return *podExecConfigOverride
	}
	cfg := podExecMcpConfig()
	if cfg == nil {
		return podExecConfig{
			enabled:              true,
			policy:               podExecPolicyApproval,
			readOnlyCommands:     nil,
			maxTimeoutSeconds:    podExecMaxTimeoutSeconds,
			maxOutputBytes:       podExecMaxOutputBytes,
			maxConcurrentPerUser: podExecMaxConcurrentPerUser,
		}
	}
	return podExecConfig{
		enabled:              cfg.Enabled,
		policy:               cfg.Policy,
		readOnlyCommands:     cfg.ReadOnlyCommands,
		maxTimeoutSeconds:    cfg.MaxTimeoutSeconds,
		maxOutputBytes:       cfg.MaxOutputBytes,
		maxConcurrentPerUser: cfg.MaxConcurrentPerUser,
	}
}

// podExecMcpConfig 取系统配置里的 ConfigMcp.podExec 子配置；不可用时返回 nil。
func podExecMcpConfig() *sysconf.ConfigMcpPodExec {
	svc := Current()
	if svc == nil || svc.Conf == nil {
		return nil
	}
	cfg := svc.Conf.LoadMcp()
	if cfg == nil {
		return nil
	}
	return cfg.PodExec
}

// podExecReadOnlyAllowList 取只读白名单（配置非空时用配置，否则用内置默认）。
// 对应 PodExecTools.readOnlyAllowList（:376-379）。
func podExecReadOnlyAllowList(cfg podExecConfig) []string {
	if len(cfg.readOnlyCommands) > 0 {
		return cfg.readOnlyCommands
	}
	return podExecDefaultReadOnlyCommands
}

// podExecResolveTimeout 解析超时（对应 PodExecTools.resolveTimeout，:367-374）。
func podExecResolveTimeout(timeoutSeconds int, cfg podExecConfig) int {
	timeout := timeoutSeconds
	if timeout <= 0 {
		timeout = podExecDefaultTimeoutSeconds
	}
	if cfg.maxTimeoutSeconds > 0 && timeout > cfg.maxTimeoutSeconds {
		timeout = cfg.maxTimeoutSeconds
	}
	return timeout
}

// ---------- 并发闸（对应 PodExecTools.concurrentGate） ----------

// podExecConcurrentGate 记每个用户在途的 exec 数（key = userKey）。
//
// 为什么用「互斥锁 + 计数 map」而不是 sync.Map + 原子计数：
//
//  1. 只增不减 ⇒ 每个用过 exec 的用户在 map 里**永久留一条**（计数归零也不删）
//     ⇒ 键数随用户数无界增长。现在归零即删键 ⇒ 键数 = 当前有在途 exec 的用户数。
//  2. 「归零删键」与「并发自增」天然竞态（删键会丢一次自增 ⇒ 上限被放松一名额）；
//     用一把锁把「读-改-写」做成整体 ⇒ 无竞态、无需哨兵值。
//  3. 原来的 LoadOrStore(userKey, new(int32)) **每次调用都分配**一个 int32（命中时
//     白分配）⇒ 去掉。
var podExecConcurrentGate = struct {
	sync.Mutex
	counts map[string]int
}{counts: map[string]int{}}

// podExecAcquire 申请一个并发名额；返回 false 表示超过上限。
func podExecAcquire(userKey string, limit int) bool {
	if limit <= 0 {
		limit = podExecMaxConcurrentPerUser
	}
	podExecConcurrentGate.Lock()
	defer podExecConcurrentGate.Unlock()
	cur := podExecConcurrentGate.counts[userKey]
	if cur+1 > limit {
		return false
	}
	podExecConcurrentGate.counts[userKey] = cur + 1
	return true
}

// podExecRelease 归还并发名额。
func podExecRelease(userKey string) {
	podExecConcurrentGate.Lock()
	defer podExecConcurrentGate.Unlock()
	cur, ok := podExecConcurrentGate.counts[userKey]
	if !ok {
		return
	}
	if cur <= 1 {
		// 归零 ⇒ 无人再用该键 ⇒ 删键（键数保持有界）。
		delete(podExecConcurrentGate.counts, userKey)
		return
	}
	podExecConcurrentGate.counts[userKey] = cur - 1
}

// ---------- 工具实现 ----------

func init() {
	RegisterMCPHandler("exec_pod", mcpExecPod)
	RegisterMCPHandler("exec_pod_change", mcpExecPodChange)
}

// mcpExecPod 实现 exec_pod（只读）。
//
// 对应 PodExecTools.exec_pod（:90-114）：配置未启用 ⇒ 报错；只读策略不通过 ⇒
// 报错并提示改用 exec_pod_change；策略不允许 ⇒ 报错；否则执行。
func mcpExecPod(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	cfg := podExecCurrentConfig()
	if !cfg.enabled {
		return mcpToolContent(mcpResultError("Pod exec tool is disabled by server configuration", nil)), nil
	}
	command := mcpArg(args, "command")
	verdict := podExecEvaluateReadOnly(command, podExecReadOnlyAllowList(cfg))
	if !verdict.readOnly {
		return mcpToolContent(mcpResultError(
			"Command rejected by the read-only policy: "+verdict.reason+
				". Use exec_pod_change if a human approval is acceptable.", nil)), nil
	}
	if podExecDecide(cfg.policy, true) != podExecAllow {
		return mcpToolContent(mcpResultError(
			"Pod exec is not allowed by the current policy ("+cfg.policy+")", nil)), nil
	}
	// ⚠️ 安全加固（上游 exec_pod 没有 dryRun 参数，但上游的 plan 预检会往
	// 工具入参里塞 dryRun=true；上游靠 ALLOWED_STEP_TOOLS 不含 exec_pod
	// 挡住了这条路径）。复刻端同样不把 exec_pod 放进 plan 步骤白名单，
	// 但这里再加一道：带 dryRun=true 时**只校验不执行**，杜绝误执行。
	dryRun := mcpArgBool(args, "dryRun")
	return mcpPodExecDo(user, "exec_pod",
		mcpArg(args, "clusterId"), mcpArg(args, "namespace"), mcpArg(args, "name"),
		mcpArg(args, "container"), command, mcpArgInt(args, "timeoutSeconds", -1),
		cfg, false, dryRun)
}

// mcpExecPodChange 实现 exec_pod_change（任意命令，走 plan 审批流）。
//
// 对应 PodExecTools.exec_pod_change（:127-145）：dryRun=true 时只做校验
// （权限 / 容器 / 命令解析），不执行命令。
func mcpExecPodChange(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	cfg := podExecCurrentConfig()
	if !cfg.enabled {
		return mcpToolContent(mcpResultError("Pod exec tool is disabled by server configuration", nil)), nil
	}
	if podExecDecide(cfg.policy, false) == podExecDeny {
		return mcpToolContent(mcpResultError(
			"Pod exec is not allowed by the current policy ("+cfg.policy+")", nil)), nil
	}
	return mcpPodExecDo(user, "exec_pod_change",
		mcpArg(args, "clusterId"), mcpArg(args, "namespace"), mcpArg(args, "name"),
		mcpArg(args, "container"), mcpArg(args, "command"),
		mcpArgInt(args, "timeoutSeconds", -1), cfg, true, mcpArgBool(args, "dryRun"))
}

// mcpPodExecDo 是 exec_pod / exec_pod_change 的共同主流程
// （对应 PodExecTools.doExec，:147-277）。
func mcpPodExecDo(user *auth.User, toolName, clusterID, namespace, podName, container, command string,
	timeoutSeconds int, cfg podExecConfig, allowMutating, dryRun bool) (*orderedmap.Map, error) {
	if strings.TrimSpace(command) == "" {
		return mcpToolContent(mcpResultError("command is required", nil)), nil
	}
	if len(command) > podExecMaxCommandLength {
		return mcpToolContent(mcpResultError(
			fmt.Sprintf("command is too long (max %d chars)", podExecMaxCommandLength), nil)), nil
	}

	// 授权：namespace 作用域 / group="" / resource="pods/exec" / verb=create
	// （PodExecTools.java:162-165）。
	//
	// user 为 nil（未认证）⇒ 直接判无权限，不去碰授权集。
	if user == nil {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no create permission on pods/exec in "+
				clusterID+"/"+namespace, nil)), nil
	}
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "", "pods/exec",
		authz.VerbCreate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no create permission on pods/exec in "+
				clusterID+"/"+namespace, nil)), nil
	}

	resolution := mcpPodExecResolveContainer(clusterID, namespace, podName, container)
	if resolution.err != "" {
		return mcpToolContent(mcpResultError(resolution.err, nil)), nil
	}

	timeout := podExecResolveTimeout(timeoutSeconds, cfg)
	argv := podExecBuildArgv(command, true)

	if dryRun {
		return mcpPodExecDryRun(clusterID, namespace, podName, resolution.container,
			command, argv, timeout, allowMutating), nil
	}

	userKey := mcpPodExecUserKey(user)
	if !podExecAcquire(userKey, cfg.maxConcurrentPerUser) {
		return mcpToolContent(mcpResultError(fmt.Sprintf(
			"Too many concurrent pod exec operations for this user (max %d). Retry later.",
			cfg.maxConcurrentPerUser), nil)), nil
	}
	outcome := podExecRun(clusterID, namespace, podName, resolution.container, argv,
		timeout, cfg.maxOutputBytes)
	podExecRelease(userKey)

	// 执行结果留痕：失败（FORBIDDEN / TIMEOUT / NOT_FOUND / 非零退出）此前在服务端
	// 完全无日志。**绝不打印 stdout/stderr**（容器输出可能含凭据）。
	if outcome.status != "SUCCESS" {
		logx.Warn("MCP pod exec 未成功", "tool", toolName, "cluster", clusterID,
			"namespace", namespace, "pod", podName, "container", resolution.container,
			"status", outcome.status, "exitCode", outcome.exitCode,
			"durationMs", outcome.durationMs, "user", user.ID)
	}

	data := orderedmap.New()
	data.Put("podName", podName)
	data.Put("namespace", namespace)
	data.Put("container", resolution.container)
	data.Put("command", command)
	data.Put("argv", argv)
	data.Put("status", outcome.status)
	data.Put("exitCode", outcome.exitCode)
	data.Put("stdout", outcome.stdout)
	data.Put("stderr", outcome.stderr)
	data.Put("truncated", outcome.truncated)
	data.Put("durationMs", outcome.durationMs)

	meta := mcpMetaWith(clusterID, namespace)

	summary := fmt.Sprintf("Executed '%s' in %s/%s (container: %s), status=%s, exit=%d, %dms",
		command, clusterID, namespace, resolution.container,
		outcome.status, outcome.exitCode, outcome.durationMs)
	if outcome.truncated {
		summary += " (output truncated)"
	}

	danger := DangerLow
	if allowMutating {
		danger = DangerHigh
	}
	if outcome.status != "SUCCESS" {
		if outcome.message != "" {
			summary += " -- " + outcome.message
		}
		r := mcpResultError(summary, data)
		r.dangerLevel = danger
		r.meta = meta
		return mcpToolContent(r), nil
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = danger
	r.meta = meta
	return mcpToolContent(r), nil
}

// mcpPodExecDryRun 构造 dry-run 结果（对应 PodExecTools.dryRunResult，:279-299）。
func mcpPodExecDryRun(clusterID, namespace, podName, container, command string,
	argv []string, timeoutSeconds int, allowMutating bool) *orderedmap.Map {
	data := orderedmap.New()
	data.Put("podName", podName)
	data.Put("namespace", namespace)
	data.Put("container", container)
	data.Put("command", command)
	data.Put("argv", argv)
	data.Put("timeoutSeconds", timeoutSeconds)
	data.Put("status", "DRY_RUN")
	data.Put("executed", false)
	data.Put("containerResolved", container != "")

	meta := mcpMetaWith(clusterID, namespace)
	meta.Put("dryRun", true)

	summary := fmt.Sprintf("Validated (dry-run, not executed) '%s' for %s/%s (container: %s)",
		command, clusterID, namespace, container)
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerLow
	if allowMutating {
		r.dangerLevel = DangerHigh
	}
	r.dryRun = true
	r.meta = meta
	return mcpToolContent(r)
}

// mcpPodExecUserKey 取并发闸的用户键（对应 PodExecTools.currentUserKey，:386-397）。
func mcpPodExecUserKey(user *auth.User) string {
	if user != nil && user.ID != "" {
		return user.ID
	}
	return "anonymous"
}

// mcpPodExecResolveContainer 解析目标容器
// （对应 PodExecTools.resolveContainer，:301-365）。
type podExecContainerResolution struct {
	container string
	err       string
}

func mcpPodExecResolveContainer(clusterID, namespace, podName, container string) podExecContainerResolution {
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return podExecContainerResolution{
			err: "Cannot read Pod " + namespace + "/" + podName + ": " + err.Error()}
	}
	raw, err := mcpApiserverGet(cl, "/api/v1/namespaces/"+namespace+"/pods/"+podName)
	if err != nil {
		return podExecContainerResolution{
			err: "Cannot read Pod " + namespace + "/" + podName + ": " + err.Error()}
	}
	var pod map[string]any
	if err := json.Unmarshal([]byte(raw), &pod); err != nil {
		return podExecContainerResolution{
			err: "Cannot read Pod " + namespace + "/" + podName + ": " + err.Error()}
	}
	spec, ok := pod["spec"].(map[string]any)
	if !ok {
		return podExecContainerResolution{err: "Pod " + namespace + "/" + podName + " not found"}
	}
	containers := podExecNameList(spec["containers"])
	initContainers := podExecNameList(spec["initContainers"])

	phase := ""
	if status, ok := pod["status"].(map[string]any); ok {
		phase, _ = status["phase"].(string)
	}
	if phase != "Running" {
		if phase == "" {
			phase = "Unknown"
		}
		return podExecContainerResolution{
			err: "Pod " + podName + " is not Running (phase=" + phase + ")"}
	}

	target := container
	if strings.TrimSpace(container) != "" {
		if podExecContains(initContainers, container) {
			return podExecContainerResolution{
				err: "Container '" + container + "' is an initContainer and cannot be exec'd"}
		}
		if !podExecContains(containers, container) {
			return podExecContainerResolution{
				err: "Container '" + container + "' not found in Pod " + podName}
		}
	} else {
		if len(containers) == 0 {
			return podExecContainerResolution{
				err: "Pod " + podName + " has no application container"}
		}
		if len(containers) > 1 {
			return podExecContainerResolution{
				err: "Pod " + podName + " has multiple containers (" +
					strings.Join(containers, ", ") +
					"); please specify the 'container' argument"}
		}
		target = containers[0]
	}

	if status, ok := pod["status"].(map[string]any); ok {
		for _, item := range podExecMapList(status["containerStatuses"]) {
			name, _ := item["name"].(string)
			if name != target {
				continue
			}
			if state, ok := item["state"].(map[string]any); ok {
				if _, has := state["terminated"]; has {
					return podExecContainerResolution{
						err: "Container '" + target + "' has terminated"}
				}
			}
			break
		}
	}
	return podExecContainerResolution{container: target}
}

// podExecNameList 取容器名列表。
func podExecNameList(v any) []string {
	out := make([]string, 0, 4)
	for _, item := range podExecMapList(v) {
		name, _ := item["name"].(string)
		out = append(out, name)
	}
	return out
}

// podExecMapList 把 any 变成对象列表。
func podExecMapList(v any) []map[string]any {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// podExecContains 判定字符串是否在列表里。
func podExecContains(list []string, v string) bool {
	return slices.Contains(list, v)
}

// ---------- 容器内执行（apiserver exec WebSocket） ----------

// podExecOutcome 是 exec 的执行结果（对应原版 PodExecResult）。
type podExecOutcome struct {
	status     string
	exitCode   int
	stdout     string
	stderr     string
	truncated  bool
	durationMs int64
	message    string
}

// podExecExitCodePattern 从错误文本里抠退出码（对应 PodExecOutcomeParser，:12）。
var podExecExitCodePattern = regexp.MustCompile("(?i)exit code ([0-9]+)")

// podExecFailurePattern 判定失败文本（对应 PodExecOutcomeParser，:11）。
var podExecFailurePattern = regexp.MustCompile(
	"(?i)error|failed|failure|unable|non-zero|terminated|not found|not allowed|forbidden")

// podExecRun 在容器里跑一条命令并收集输出。
//
// 走 apiserver 的 exec WebSocket（v4.channel.k8s.io）：首字节是通道号
// （0 stdin / 1 stdout / 2 stderr / 3 error），与浏览器终端通道
// （biz/service/execws_server.go）同一套协议，但**不开** stdin/tty。
// 退出码来自 error 通道的 v1.Status JSON（details.causes[reason=ExitCode]）。
func podExecRun(clusterID, namespace, podName, container string, argv []string,
	timeoutSeconds, maxOutputBytes int) podExecOutcome {
	start := time.Now()
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return podExecOutcome{status: "NOT_FOUND", exitCode: -1,
			durationMs: time.Since(start).Milliseconds(), message: err.Error()}
	}

	q := url.Values{}
	for _, arg := range argv {
		q.Add("command", arg)
	}
	q.Set("container", container)
	q.Set("stdin", "false")
	q.Set("stdout", "true")
	q.Set("stderr", "true")
	q.Set("tty", "false")

	kubeHost := strings.Replace(strings.Replace(cl.Host, "https://", "wss://", 1), "http://", "ws://", 1)
	kubeURL := kubeHost + "/api/v1/namespaces/" + url.PathEscape(namespace) +
		"/pods/" + url.PathEscape(podName) + "/exec?" + q.Encode()

	hdr := http.Header{}
	if cl.BearerToken != "" {
		hdr.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	dialer := websocket.Dialer{
		TLSClientConfig:  cl.TLSConfig,
		HandshakeTimeout: 15 * time.Second,
		Subprotocols:     []string{k8sExecSubProtocol},
	}
	kws, resp, err := dialer.Dial(kubeURL, hdr)
	if err != nil {
		msg := "exec connection failed: " + err.Error()
		status := "ERROR"
		if resp != nil {
			msg = strings.TrimSpace(respStatusSummary(resp))
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				status = "FORBIDDEN"
			case http.StatusNotFound, http.StatusBadRequest:
				status = "NOT_FOUND"
			}
		}
		return podExecOutcome{status: status, exitCode: -1,
			durationMs: time.Since(start).Milliseconds(), message: msg}
	}
	defer func() { _ = kws.Close() }()

	var stdout, stderr strings.Builder
	statusText := ""
	deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
	_ = kws.SetReadDeadline(deadline)
	for {
		mt, data, rerr := kws.ReadMessage()
		if rerr != nil {
			var netErr net.Error
			if errors.As(rerr, &netErr) && netErr.Timeout() {
				return podExecOutcome{
					status:     "TIMEOUT",
					exitCode:   -1,
					stdout:     stdout.String(),
					stderr:     stderr.String(),
					durationMs: time.Since(start).Milliseconds(),
					message:    fmt.Sprintf("command timed out after %ds", timeoutSeconds),
				}
			}
			break // 流正常结束
		}
		if mt != websocket.BinaryMessage || len(data) == 0 {
			continue
		}
		switch data[0] {
		case k8sChanStdout:
			stdout.Write(data[1:])
		case k8sChanStderr:
			stderr.Write(data[1:])
		case k8sChanError:
			statusText = string(data[1:])
		}
		// 累积阶段就封顶：此前是「全量累积完再截断」⇒ 上限只截断返回值，
		// 不保护内存（话痨命令可把进程吃爆）。超限后停止读取，交给下方截断逻辑。
		if maxOutputBytes > 0 && stdout.Len()+stderr.Len() > maxOutputBytes*2 {
			break
		}
	}

	outText, errText := stdout.String(), stderr.String()
	truncated := false
	if maxOutputBytes > 0 && len(outText)+len(errText) > maxOutputBytes {
		outText, errText, truncated = podExecTruncateOutput(outText, errText, maxOutputBytes)
	}

	status, exitCode, message := podExecParseOutcome(statusText)
	return podExecOutcome{
		status:     status,
		exitCode:   exitCode,
		stdout:     outText,
		stderr:     errText,
		truncated:  truncated,
		durationMs: time.Since(start).Milliseconds(),
		message:    message,
	}
}

// podExecTruncateOutput 按合计字节上限截断输出（超限时截 stdout，再截 stderr）。
func podExecTruncateOutput(stdout, stderr string, maxBytes int) (string, string, bool) {
	remaining := maxBytes
	if len(stdout) > remaining {
		stdout = stdout[:remaining]
		remaining = 0
	}
	if len(stderr) > remaining {
		stderr = stderr[:remaining]
	}
	return stdout, stderr, true
}

// podExecParseOutcome 解析 error 通道的 Status 文本
// （对应 PodExecOutcomeParser.parse，:16-45）。
//
//   - 空文本 ⇒ SUCCESS / exitCode=-1；
//   - 以 "{" 开头 ⇒ 按 v1.Status JSON 解析（status / details.causes[ExitCode]）；
//   - 否则 ⇒ 用 "exit code N" 抠退出码 + 失败关键字判定成败。
func podExecParseOutcome(statusText string) (status string, exitCode int, message string) {
	text := strings.TrimSpace(statusText)
	if text == "" {
		return "SUCCESS", -1, ""
	}
	if strings.HasPrefix(text, "{") {
		if s, code, msg, ok := podExecParseJSONStatus(text); ok {
			return s, code, msg
		}
	}
	code := -1
	if m := podExecExitCodePattern.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			code = n
		}
	}
	if podExecIsFailureText(text) {
		return "FAILED", code, text
	}
	return "SUCCESS", code, ""
}

// podExecParseJSONStatus 解析 v1.Status JSON（对应 PodExecOutcomeParser.parseJsonStatus，:59-108）。
func podExecParseJSONStatus(text string) (status string, exitCode int, message string, ok bool) {
	var node map[string]any
	if err := json.Unmarshal([]byte(text), &node); err != nil {
		return "", 0, "", false
	}
	st, _ := node["status"].(string)
	reason, _ := node["reason"].(string)
	msg, _ := node["message"].(string)
	exitCode = -1
	if details, ok := node["details"].(map[string]any); ok {
		if causes, ok := details["causes"].([]any); ok {
			for _, item := range causes {
				cause, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if r, _ := cause["reason"].(string); r != "ExitCode" {
					continue
				}
				m, _ := cause["message"].(string)
				if n, err := strconv.Atoi(strings.TrimSpace(m)); err == nil {
					exitCode = n
				}
				break
			}
		}
	}
	if exitCode == -1 {
		if m := podExecExitCodePattern.FindStringSubmatch(msg); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				exitCode = n
			}
		}
	}
	switch {
	case strings.EqualFold(st, "Success"):
		return "SUCCESS", exitCode, "", true
	case strings.EqualFold(st, "Failure"):
		detail := msg
		if strings.TrimSpace(detail) == "" {
			detail = reason
		}
		if strings.TrimSpace(detail) == "" {
			detail = ""
		}
		return "FAILED", exitCode, detail, true
	default:
		if podExecIsFailureText(text) {
			if strings.TrimSpace(msg) == "" {
				msg = text
			}
			return "FAILED", exitCode, msg, true
		}
		return "SUCCESS", exitCode, "", true
	}
}

// podExecIsFailureText 判定失败文本（对应 PodExecOutcomeParser.isFailureText，:47-57）。
//
// 带 "\"status\"" 且含 "Success" 的 Status JSON 不算失败。
func podExecIsFailureText(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if strings.Contains(trimmed, "\"status\"") && strings.Contains(trimmed, "Success") {
		return false
	}
	return podExecFailurePattern.MatchString(trimmed)
}
