// Package hook 提供 statusLine 与 App 插件的运行外壳、原命令转发及状态保存。
// 载荷解析与 spool 存储实现由采集器模块通过小接口注入。
package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/model"
)

const (
	// DefaultSpoolBudget 是 hook 自身落盘的时间预算，超时后立即转发原命令。
	DefaultSpoolBudget = 50 * time.Millisecond
	// MaxStdinBytes 限制单次 statusLine stdin 读取上限，防止异常输入占用过多内存。
	MaxStdinBytes = 16 << 20
)

// Spooler 是采集器模块实现的载荷解析与落盘接口。
type Spooler interface {
	Spool(client model.Client, raw []byte, env []string) error
}

// SpoolFunc 便于用普通函数实现 Spooler。
type SpoolFunc func(client model.Client, raw []byte, env []string) error

func (f SpoolFunc) Spool(client model.Client, raw []byte, env []string) error {
	if f == nil {
		return nil
	}
	return f(client, raw, env)
}

// PluginRunner 是采集器模块实现的 Antigravity App 插件进程接口。
type PluginRunner interface {
	Run(ctx context.Context) error
}

// PluginFunc 便于用普通函数实现 PluginRunner。
type PluginFunc func(ctx context.Context) error

func (f PluginFunc) Run(ctx context.Context) error {
	if f == nil {
		return nil
	}
	return f(ctx)
}

// SavedStatusLine 保存在 <TOKSHARE_HOME>/install/hook-<client>.json，
// 由 install 写入、hook statusline 读取，以便转发原命令而不解析第三方配置。
type SavedStatusLine struct {
	Client          model.Client `json:"client"`
	HadOriginal     bool         `json:"had_original"`
	OriginalCommand string       `json:"original_command,omitempty"`
	OriginalEnabled *bool        `json:"original_enabled,omitempty"`
}

// ActiveOriginalCommand 返回需要转发的原命令；若原本未配置或被禁用则返回空。
func (s *SavedStatusLine) ActiveOriginalCommand() string {
	if s == nil || !s.HadOriginal {
		return ""
	}
	if s.OriginalEnabled != nil && !*s.OriginalEnabled {
		return ""
	}
	return strings.TrimSpace(s.OriginalCommand)
}

// SavedStatusLinePath 返回某客户端原 statusLine 配置的保存路径。
func SavedStatusLinePath(layout config.Layout, client model.Client) string {
	return filepath.Join(layout.Install(), "hook-"+string(client)+".json")
}

// SaveStatusLineState 原子写入原 statusLine 状态。
func SaveStatusLineState(layout config.Layout, state SavedStatusLine) error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return config.WriteFileAtomic(SavedStatusLinePath(layout, state.Client), b, 0o600)
}

// LoadSavedStatusLine 读取原 statusLine 状态；不存在时返回 nil, os.ErrNotExist。
func LoadSavedStatusLine(layout config.Layout, client model.Client) (*SavedStatusLine, error) {
	b, err := os.ReadFile(SavedStatusLinePath(layout, client))
	if err != nil {
		return nil, err
	}
	var st SavedStatusLine
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// StatusLineOptions 配置 statusLine 外壳的执行行为。
type StatusLineOptions struct {
	Client          model.Client
	OriginalCommand string
	Spooler         Spooler
	Budget          time.Duration // <=0 时使用 DefaultSpoolBudget
	Stdin           io.Reader
	Stdout          io.Writer
	Stderr          io.Writer
	Env             []string
	Dir             string
}

// RunStatusLine 读取 stdin、在预算内尽力调用 Spooler 落盘，随后把相同 stdin 交给原命令
// 并原样透传 stdout/stderr/退出码。任何落盘错误、超时或 panic 都不影响原命令，也不产生任何额外输出。
func RunStatusLine(ctx context.Context, opts StatusLineOptions) int {
	stdin := opts.Stdin
	if stdin == nil {
		stdin = bytes.NewReader(nil)
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = DefaultSpoolBudget
	}

	raw, _ := io.ReadAll(io.LimitReader(stdin, MaxStdinBytes))

	if opts.Spooler != nil {
		spoolWithBudget(opts.Spooler, opts.Client, raw, env, budget)
	}

	origCmd := strings.TrimSpace(opts.OriginalCommand)
	if origCmd == "" {
		return 0
	}

	cmd := shellCommand(ctx, opts.Client, origCmd, env)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = env
	if opts.Dir != "" {
		cmd.Dir = opts.Dir
	}

	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func spoolWithBudget(spooler Spooler, client model.Client, raw []byte, env []string, budget time.Duration) {
	// 拷贝一份给后台落盘，避免超时后与原命令并发访问同一底层切片。
	cp := make([]byte, len(raw))
	copy(cp, raw)

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		_ = spooler.Spool(client, cp, env)
	}()

	timer := time.NewTimer(budget)
	defer timer.Stop()

	select {
	case <-done:
	case <-timer.C:
	}
}
