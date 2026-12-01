package config

import "time"

// NativeDirectoryConfig configures the built-in "native directory" feature. It
// materializes the notes, attachments, folders and (optionally) settings that
// already live in FNS storage into an ordinary directory on the server host,
// and can write external directory changes back through the business write
// chain. Every switch defaults to the safe side: the feature is off and no
// directory is allowed until an administrator lists it in allowed-roots.
//
// NativeDirectoryConfig 配置内置“本地目录”功能：把已落盘的笔记、附件、目录
// （可选含配置）物化到服务端主机上的普通目录，并可把外部目录的改动经完整业务
// 写入口写回。所有开关默认取安全值：功能关闭，且 allowed-roots 为空时不允许
// 任何目录被接管。
type NativeDirectoryConfig struct {
	// Enabled is the global master switch. It MUST be *bool: LoadConfig runs
	// defaults.Set after yaml.Unmarshal, and a plain bool cannot distinguish an
	// explicit "false" from an unset field.
	// Enabled 是全局总开关。必须用 *bool：LoadConfig 在 yaml.Unmarshal 之后会再次
	// defaults.Set，普通 bool 无法区分显式 false 与未写字段。
	Enabled *bool `yaml:"enabled" default:"false"`

	// AllowedRoots lists the only host directories a mapping may live under.
	// Empty means no mapping can be created; this is deliberate so enabling the
	// feature never silently grants access to arbitrary host paths.
	// AllowedRoots 列出允许承载映射的主机目录。为空表示不能创建任何映射；
	// 这是刻意的安全默认值，避免打开功能即放开任意主机路径。
	AllowedRoots []string `yaml:"allowed-roots"`

	// ReconcileIntervalMinutes is the periodic full reconcile interval.
	// ReconcileIntervalMinutes 周期全量对账间隔（分钟）。
	ReconcileIntervalMinutes int `yaml:"reconcile-interval-minutes" default:"10"`

	// DebounceSeconds is how long watcher events are coalesced before a write-back
	// task is enqueued.
	// DebounceSeconds 是监听事件合并后延迟入队写回任务的秒数。
	DebounceSeconds int `yaml:"debounce-seconds" default:"2"`

	// MaxDeletionsPerCycle and MaxDeletionPercent form the deletion guard: when a
	// reconcile would delete more than either threshold, the mapping pauses
	// instead of deleting. 0 disables the corresponding threshold.
	// MaxDeletionsPerCycle 与 MaxDeletionPercent 组成删除保护：一次对账要删除的
	// 数量超过任一阈值时暂停映射而不是删除。0 表示关闭该阈值。
	MaxDeletionsPerCycle int `yaml:"max-deletions-per-cycle" default:"50"`
	MaxDeletionPercent   int `yaml:"max-deletion-percent" default:"20"`
}

// EnabledValue reports the global switch. A nil pointer falls back to false.
// EnabledValue 返回全局开关；nil 指针回退为 false。
func (c NativeDirectoryConfig) EnabledValue() bool {
	if c.Enabled == nil {
		return false
	}
	return *c.Enabled
}

// ReconcileInterval returns the periodic reconcile interval, defaulting to 10 minutes.
// ReconcileInterval 返回周期对账间隔，默认 10 分钟。
func (c NativeDirectoryConfig) ReconcileInterval() time.Duration {
	if c.ReconcileIntervalMinutes <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(c.ReconcileIntervalMinutes) * time.Minute
}

// Debounce returns the watcher debounce duration, defaulting to 2 seconds.
// Debounce 返回监听防抖时长，默认 2 秒。
func (c NativeDirectoryConfig) Debounce() time.Duration {
	if c.DebounceSeconds <= 0 {
		return 2 * time.Second
	}
	return time.Duration(c.DebounceSeconds) * time.Second
}

// DeletionGuardLimits returns the configured guard thresholds, filling the
// documented defaults when the values are zero or negative.
// DeletionGuardLimits 返回删除保护阈值；未配置时填入文档默认值。
func (c NativeDirectoryConfig) DeletionGuardLimits() (maxItems int, maxPercent int) {
	maxItems = c.MaxDeletionsPerCycle
	if maxItems <= 0 {
		maxItems = 50
	}
	maxPercent = c.MaxDeletionPercent
	if maxPercent <= 0 {
		maxPercent = 20
	}
	return maxItems, maxPercent
}
