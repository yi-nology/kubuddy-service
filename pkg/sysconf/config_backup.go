package sysconf

// 配置备份策略（ConfigBackup）的默认值。
//
// 对应原实现的 cn.kuboard.systemconfig.config.ConfigBackup。
//
// ⚠️ 结构体本身定义在 config_login.go（与原实现的 ConfigBackup 同名），
// 本文件只补默认值与生成逻辑。

// defaultConfigBackup 是 ConfigBackup 的默认值（原样 JSON 文本）。
const defaultConfigBackup = `{"enabled":true,"reminderIntervalDays":7,"criticalThresholdDays":30}`
