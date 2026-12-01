package ota

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"tokshare/internal/config"
)

const (
	// ExitCodeRestartForUpgrade 是 agent 通知 launcher “已就地替换为新版，请立即重启”的退出码。
	ExitCodeRestartForUpgrade = 75

	DefaultHealthTimeout = 2 * time.Minute
	DefaultMaxCrashes    = 3
)

// UpdateState 保存在 <TOKSHARE_HOME>/update/state.json。
type UpdateState struct {
	Pending      *PendingUpgrade `json:"pending,omitempty"`
	Blacklist    []BlacklistItem `json:"blacklist,omitempty"`
	LastStatus   string          `json:"last_status,omitempty"`
	LastCheckAt  int64           `json:"last_check_at,omitempty"`
	AvailableVer string          `json:"available_version,omitempty"`
}

// PendingUpgrade 记录一次正在应用或尚未通过健康确认的升级。
// OldSHA256 与 NewSHA256 用于在任意步骤中断后判定“已替换/未替换”，并确保回退只能回到 PrevVersion 对应的那份文件。
type PendingUpgrade struct {
	Version           string `json:"version"`
	PrevVersion       string `json:"prev_version"`
	OldSHA256         string `json:"old_sha256,omitempty"`
	NewSHA256         string `json:"new_sha256,omitempty"`
	OldLauncherSHA256 string `json:"old_launcher_sha256,omitempty"`
	NewLauncherSHA256 string `json:"new_launcher_sha256,omitempty"`
	StartedAt         int64  `json:"started_at"`
	CrashCount        int    `json:"crash_count"`
	StateBackupPath   string `json:"state_backup_path,omitempty"`
	HadStateDB        bool   `json:"had_state_db"`
	LauncherUpdated   bool   `json:"launcher_updated,omitempty"`
}

// BlacklistItem 记录启动失败/崩溃回退后的版本黑名单。
type BlacklistItem struct {
	Version  string `json:"version"`
	Reason   string `json:"reason"`
	FailedAt int64  `json:"failed_at"`
}

// HealthMarker 保存在 <TOKSHARE_HOME>/update/healthy.json，由新版 agent 写入。
type HealthMarker struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	At      int64  `json:"at"`
}

func StatePath(layout config.Layout) string {
	return filepath.Join(layout.Update(), "state.json")
}

func HealthPath(layout config.Layout) string {
	return filepath.Join(layout.Update(), "healthy.json")
}

func RestartRequestPath(layout config.Layout) string {
	return filepath.Join(layout.Update(), "restart-request")
}

// LoadState 读取升级状态；文件不存在时返回空状态且 err == nil。
func LoadState(layout config.Layout) (*UpdateState, error) {
	b, err := os.ReadFile(StatePath(layout))
	if errors.Is(err, os.ErrNotExist) {
		return &UpdateState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st UpdateState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// SaveState 原子写入升级状态。
func SaveState(layout config.Layout, st *UpdateState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return config.WriteFileAtomic(StatePath(layout), b, 0o600)
}

// IsBlacklisted 报告指定版本是否在本机黑名单中。
func (s *UpdateState) IsBlacklisted(version string) bool {
	if s == nil {
		return false
	}
	for _, b := range s.Blacklist {
		if b.Version == version {
			return true
		}
	}
	return false
}

// AddBlacklist 把失败版本加入黑名单（按版本去重更新）。
func (s *UpdateState) AddBlacklist(version, reason string, at int64) {
	for i := range s.Blacklist {
		if s.Blacklist[i].Version == version {
			s.Blacklist[i].Reason = reason
			s.Blacklist[i].FailedAt = at
			return
		}
	}
	s.Blacklist = append(s.Blacklist, BlacklistItem{
		Version:  version,
		Reason:   reason,
		FailedAt: at,
	})
}

// MarkHealthy 由新版 agent 在完成打开状态库、读配置、扫描一轮后调用。
func MarkHealthy(layout config.Layout, version string) error {
	m := HealthMarker{
		Version: version,
		PID:     os.Getpid(),
		At:      time.Now().UTC().UnixMilli(),
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return config.WriteFileAtomic(HealthPath(layout), b, 0o600)
}

// LoadHealthMarker 读取最近一次健康标记。
func LoadHealthMarker(layout config.Layout) (*HealthMarker, error) {
	b, err := os.ReadFile(HealthPath(layout))
	if err != nil {
		return nil, err
	}
	var m HealthMarker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// UpdateStatus 返回适合上报到 Heartbeat.UpdateStatus 的摘要字符串。
func UpdateStatus(layout config.Layout) string {
	st, err := LoadState(layout)
	if err != nil {
		return ""
	}
	if st.LastStatus != "" {
		return st.LastStatus
	}
	if st.AvailableVer != "" {
		return "available:" + st.AvailableVer
	}
	return ""
}

// RequestRestart 写入重启请求标记，通知正在运行的 tokshare-launcher 立即重启 agent。
func RequestRestart(layout config.Layout) error {
	return config.WriteFileAtomic(RestartRequestPath(layout), []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n"), 0o600)
}

// ConsumeRestartRequest 检测并清除重启请求标记。
func ConsumeRestartRequest(layout config.Layout) bool {
	p := RestartRequestPath(layout)
	if _, err := os.Stat(p); err != nil {
		return false
	}
	_ = os.Remove(p)
	return true
}
