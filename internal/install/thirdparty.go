package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
	"tokshare/internal/ota"
)

const (
	TargetAntigravityCLIStatusLine = "antigravity-cli-statusline"
	TargetClaudeCodeStatusLine     = "claude-code-statusline"
	TargetAntigravityAppPlugin     = "antigravity-app-plugin"
)

// BackupManifest 保存在 <TOKSHARE_HOME>/install/manifest.json，记录全部第三方配置改动与备份。
type BackupManifest struct {
	Version int           `json:"version"`
	Entries []BackupEntry `json:"entries"`
}

type BackupEntry struct {
	ID                string            `json:"id"`
	Kind              string            `json:"kind"` // statusline / plugin
	Client            model.Client      `json:"client"`
	TargetPath        string            `json:"target_path"`
	Existed           bool              `json:"existed"`
	BackupFile        string            `json:"backup_file,omitempty"`
	OrigMode          uint32            `json:"orig_mode,omitempty"`
	WrittenSHA256     string            `json:"written_sha256,omitempty"`
	WrittenCommand    string            `json:"written_command,omitempty"`
	OrigStatusLineRaw json.RawMessage   `json:"orig_statusline_raw,omitempty"`
	PluginFiles       map[string]string `json:"plugin_files,omitempty"` // relPath -> written sha256
	PluginBackups     map[string]string `json:"plugin_backups,omitempty"`
}

// IntegrateOptions 配置第三方工具接入路径（测试时传入临时 HomeDir，绝不触碰真实配置）。
type IntegrateOptions struct {
	Layout          config.Layout
	HomeDir         string
	TokshareBin     string
	DataDir         map[string]string
	ClaudeConfigDir string
	OS              string
}

type IntegrateResult struct {
	Target  string
	Path    string
	Action  string // installed / updated / skipped_not_found
	Message string
}

type RestoreResult struct {
	Target  string
	Path    string
	Action  string // restored / restored_partial / removed / skipped_modified / already_removed
	Warning string
}

func manifestPath(layout config.Layout) string {
	return filepath.Join(layout.Install(), "manifest.json")
}

func backupsDir(layout config.Layout) string {
	return filepath.Join(layout.Install(), "backups")
}

func loadBackupManifest(layout config.Layout) (*BackupManifest, error) {
	b, err := os.ReadFile(manifestPath(layout))
	if errors.Is(err, os.ErrNotExist) {
		return &BackupManifest{Version: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	var m BackupManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m.Version == 0 {
		m.Version = 1
	}
	return &m, nil
}

func saveBackupManifest(layout config.Layout, m *BackupManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return config.WriteFileAtomic(manifestPath(layout), b, 0o600)
}

func (m *BackupManifest) find(id string) *BackupEntry {
	for i := range m.Entries {
		if m.Entries[i].ID == id {
			return &m.Entries[i]
		}
	}
	return nil
}

func (m *BackupManifest) upsert(e BackupEntry) {
	for i := range m.Entries {
		if m.Entries[i].ID == e.ID {
			m.Entries[i] = e
			return
		}
	}
	m.Entries = append(m.Entries, e)
}

// HookStatusLineCommand 构造写入第三方 settings.json 的 hook statusline 命令。
func HookStatusLineCommand(tokshareBin string, client model.Client, goos string) string {
	return quoteCommandExe(tokshareBin, goos) + " hook statusline --client " + string(client)
}

func quoteCommandExe(exe, goos string) string {
	if goos == "windows" {
		return `"` + exe + `"`
	}
	if !strings.ContainsAny(exe, " \t'\"\\$`!#&*()[]{}<>|;?") {
		return exe
	}
	return "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
}

// IntegrateThirdParty 检测本机已安装的 Antigravity CLI、Claude Code 与 Antigravity App，
// 备份原配置并接入 statusLine 与 App 插件。
func IntegrateThirdParty(opts IntegrateOptions) ([]IntegrateResult, error) {
	if opts.OS == "" {
		opts.OS = runtime.GOOS
	}
	if opts.HomeDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		opts.HomeDir = h
	}
	if opts.TokshareBin == "" {
		opts.TokshareBin = filepath.Join(opts.Layout.Bin(), ota.BinaryName("tokshare", opts.OS))
	}

	manifest, err := loadBackupManifest(opts.Layout)
	if err != nil {
		return nil, err
	}

	var results []IntegrateResult

	// 1. Antigravity CLI statusLine
	agyCLIDir := resolveDir(opts.DataDir, model.ClientAntigravityCLI, filepath.Join(opts.HomeDir, ".gemini", "antigravity-cli"))
	if dirExists(agyCLIDir) {
		res, err := integrateStatusLine(opts, manifest, TargetAntigravityCLIStatusLine, model.ClientAntigravityCLI, filepath.Join(agyCLIDir, "settings.json"), true)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	} else {
		results = append(results, IntegrateResult{
			Target: TargetAntigravityCLIStatusLine, Path: filepath.Join(agyCLIDir, "settings.json"), Action: "skipped_not_found",
		})
	}

	// 2. Claude Code statusLine
	claudeDefault := filepath.Join(opts.HomeDir, ".claude")
	if opts.ClaudeConfigDir != "" {
		claudeDefault = opts.ClaudeConfigDir
	} else if envDir := os.Getenv("CLAUDE_CONFIG_DIR"); envDir != "" && opts.HomeDir == userHomeOrEmpty() {
		claudeDefault = envDir
	}
	claudeDir := resolveDir(opts.DataDir, model.ClientClaudeCode, claudeDefault)
	if dirExists(claudeDir) {
		res, err := integrateStatusLine(opts, manifest, TargetClaudeCodeStatusLine, model.ClientClaudeCode, filepath.Join(claudeDir, "settings.json"), false)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	} else {
		results = append(results, IntegrateResult{
			Target: TargetClaudeCodeStatusLine, Path: filepath.Join(claudeDir, "settings.json"), Action: "skipped_not_found",
		})
	}

	// 3. Antigravity App 插件（sidecar）
	agyAppDir := resolveDir(opts.DataDir, model.ClientAntigravityApp, filepath.Join(opts.HomeDir, ".gemini", "antigravity"))
	pluginDir := filepath.Join(opts.HomeDir, ".gemini", "config", "plugins", "tokshare")
	if dirExists(agyAppDir) {
		res, err := integrateAppPlugin(opts, manifest, pluginDir)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	} else {
		results = append(results, IntegrateResult{
			Target: TargetAntigravityAppPlugin, Path: pluginDir, Action: "skipped_not_found",
		})
	}

	if err := saveBackupManifest(opts.Layout, manifest); err != nil {
		return results, err
	}
	return results, nil
}

func integrateStatusLine(opts IntegrateOptions, manifest *BackupManifest, targetID string, client model.Client, settingsPath string, supportsStackDefault bool) (IntegrateResult, error) {
	hookCmd := HookStatusLineCommand(opts.TokshareBin, client, opts.OS)
	existingEntry := manifest.find(targetID)

	rawOrig, statErr := os.ReadFile(settingsPath)
	existed := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return IntegrateResult{}, statErr
	}
	var origMode os.FileMode = 0o600
	if existed {
		if fi, err := os.Stat(settingsPath); err == nil {
			origMode = fi.Mode().Perm()
		}
	}

	// 解析现有 JSON（空文件视为 {}）。
	root := map[string]json.RawMessage{}
	if existed && len(strings.TrimSpace(string(rawOrig))) > 0 {
		if err := json.Unmarshal(rawOrig, &root); err != nil {
			return IntegrateResult{}, fmt.Errorf("解析 %s 失败: %w", settingsPath, err)
		}
	}

	// 提取当前 statusLine 对象。
	var curSL map[string]any
	var curSLRaw json.RawMessage
	if slRaw, ok := root["statusLine"]; ok && len(strings.TrimSpace(string(slRaw))) > 0 && string(strings.TrimSpace(string(slRaw))) != "null" {
		curSLRaw = append([]byte(nil), slRaw...)
		if err := json.Unmarshal(slRaw, &curSL); err != nil {
			return IntegrateResult{}, fmt.Errorf("解析 %s 中的 statusLine 失败: %w", settingsPath, err)
		}
	}
	curCmd, _ := curSL["command"].(string)

	// 若当前命令已经是 tokshare 写入的 hook 命令，则幂等更新，绝不覆盖原始备份！
	alreadyHooked := existingEntry != nil && curCmd != "" && (curCmd == existingEntry.WrittenCommand || isTokshareHookCmd(curCmd, client))

	var entry BackupEntry
	if alreadyHooked {
		entry = *existingEntry
		entry.TargetPath = settingsPath
	} else {
		entry = BackupEntry{
			ID:                targetID,
			Kind:              "statusline",
			Client:            client,
			TargetPath:        settingsPath,
			Existed:           existed,
			OrigMode:          uint32(origMode),
			OrigStatusLineRaw: curSLRaw,
		}
		if existed {
			bakName := targetID + ".bak"
			if err := config.WriteFileAtomic(filepath.Join(backupsDir(opts.Layout), bakName), rawOrig, 0o600); err != nil {
				return IntegrateResult{}, err
			}
			entry.BackupFile = bakName
		}

		// 保存原 statusLine 命令给 tokshare hook statusline 转发使用。
		saved := hook.SavedStatusLine{
			Client:      client,
			HadOriginal: curCmd != "",
		}
		if curCmd != "" {
			saved.OriginalCommand = curCmd
		}
		if en, ok := curSL["enabled"].(bool); ok {
			saved.OriginalEnabled = &en
		}
		if err := hook.SaveStatusLineState(opts.Layout, saved); err != nil {
			return IntegrateResult{}, err
		}
	}

	// 决定是否原本存在有效的原命令。
	savedState, _ := hook.LoadSavedStatusLine(opts.Layout, client)
	hasActiveOrig := savedState != nil && savedState.ActiveOriginalCommand() != ""

	newSL := map[string]any{}
	if hasActiveOrig && curSL != nil {
		for k, v := range curSL {
			newSL[k] = v
		}
	}
	newSL["type"] = "command"
	newSL["command"] = hookCmd
	if supportsStackDefault {
		newSL["enabled"] = true
		if !hasActiveOrig {
			newSL["stack_with_default"] = true
		}
	}

	slBytes, err := json.Marshal(newSL)
	if err != nil {
		return IntegrateResult{}, err
	}
	root["statusLine"] = json.RawMessage(slBytes)

	outBytes, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return IntegrateResult{}, err
	}
	outBytes = append(outBytes, '\n')

	if err := config.WriteFileAtomic(settingsPath, outBytes, origMode); err != nil {
		return IntegrateResult{}, err
	}

	entry.WrittenSHA256 = sha256Hex(outBytes)
	entry.WrittenCommand = hookCmd
	manifest.upsert(entry)

	action := "installed"
	if alreadyHooked {
		action = "updated"
	}
	return IntegrateResult{Target: targetID, Path: settingsPath, Action: action}, nil
}

func integrateAppPlugin(opts IntegrateOptions, manifest *BackupManifest, pluginDir string) (IntegrateResult, error) {
	existing := manifest.find(TargetAntigravityAppPlugin)

	pluginJSON, err := json.MarshalIndent(map[string]any{
		"name": "tokshare",
	}, "", "  ")
	if err != nil {
		return IntegrateResult{}, err
	}
	pluginJSON = append(pluginJSON, '\n')

	sidecarJSON, err := json.MarshalIndent(map[string]any{
		"command":        opts.TokshareBin,
		"args":           []string{"hook", "plugin"},
		"restart_policy": "on-failure",
		"display_name":   "tokshare quota",
		"description":    "Report Antigravity App quota observations to tokshare",
	}, "", "  ")
	if err != nil {
		return IntegrateResult{}, err
	}
	sidecarJSON = append(sidecarJSON, '\n')

	files := map[string][]byte{
		"plugin.json": pluginJSON,
		filepath.ToSlash(filepath.Join("sidecars", "quota", "sidecar.json")): sidecarJSON,
	}

	entry := BackupEntry{
		ID:            TargetAntigravityAppPlugin,
		Kind:          "plugin",
		Client:        model.ClientAntigravityApp,
		TargetPath:    pluginDir,
		PluginFiles:   map[string]string{},
		PluginBackups: map[string]string{},
	}
	if existing != nil {
		entry.Existed = existing.Existed
		for k, v := range existing.PluginBackups {
			entry.PluginBackups[k] = v
		}
	} else {
		_, err := os.Stat(pluginDir)
		entry.Existed = err == nil
	}

	for rel, content := range files {
		full := filepath.Join(pluginDir, filepath.FromSlash(rel))
		// 首次覆盖已有文件时先备份原字节。
		if existing == nil {
			if orig, err := os.ReadFile(full); err == nil {
				bakName := "plugin-" + strings.ReplaceAll(rel, "/", "_") + ".bak"
				if err := config.WriteFileAtomic(filepath.Join(backupsDir(opts.Layout), bakName), orig, 0o600); err != nil {
					return IntegrateResult{}, err
				}
				entry.PluginBackups[rel] = bakName
			}
		}
		if err := config.WriteFileAtomic(full, content, 0o644); err != nil {
			return IntegrateResult{}, err
		}
		entry.PluginFiles[rel] = sha256Hex(content)
	}

	manifest.upsert(entry)
	action := "installed"
	if existing != nil {
		action = "updated"
	}
	return IntegrateResult{Target: TargetAntigravityAppPlugin, Path: pluginDir, Action: action}, nil
}

// RestoreThirdParty 还原安装时修改过的第三方配置。
// 未被用户改动的文件严格逐字节还原（安装前不存在则删除）；用户已改动的文件跳过并给出提示，绝不覆盖。
func RestoreThirdParty(layout config.Layout) ([]RestoreResult, error) {
	manifest, err := loadBackupManifest(layout)
	if err != nil {
		return nil, err
	}
	if len(manifest.Entries) == 0 {
		return nil, nil
	}

	var results []RestoreResult
	var remaining []BackupEntry

	for _, e := range manifest.Entries {
		switch e.Kind {
		case "statusline":
			res, keep, err := restoreStatusLineEntry(layout, e)
			if err != nil {
				return results, err
			}
			results = append(results, res)
			if keep {
				remaining = append(remaining, e)
			}
		case "plugin":
			res, keep, err := restorePluginEntry(layout, e)
			if err != nil {
				return results, err
			}
			results = append(results, res)
			if keep {
				remaining = append(remaining, e)
			}
		}
	}

	manifest.Entries = remaining
	if len(remaining) == 0 {
		_ = os.Remove(manifestPath(layout))
	} else if err := saveBackupManifest(layout, manifest); err != nil {
		return results, err
	}
	return results, nil
}

func restoreStatusLineEntry(layout config.Layout, e BackupEntry) (RestoreResult, bool, error) {
	curBytes, err := os.ReadFile(e.TargetPath)
	if errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
		if e.BackupFile != "" {
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
		}
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "already_removed"}, false, nil
	}
	if err != nil {
		return RestoreResult{}, true, err
	}

	// 情形 1：文件自安装后未被改动 -> 严格逐字节还原（或删除新建文件）。
	if sha256Hex(curBytes) == e.WrittenSHA256 {
		if e.Existed {
			origBytes, err := os.ReadFile(filepath.Join(backupsDir(layout), e.BackupFile))
			if err != nil {
				return RestoreResult{}, true, fmt.Errorf("读取备份 %s 失败: %w", e.BackupFile, err)
			}
			mode := os.FileMode(e.OrigMode)
			if mode == 0 {
				mode = 0o600
			}
			if err := config.WriteFileAtomic(e.TargetPath, origBytes, mode); err != nil {
				return RestoreResult{}, true, err
			}
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
			_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
			return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored"}, false, nil
		}
		if err := os.Remove(e.TargetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return RestoreResult{}, true, err
		}
		_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "removed"}, false, nil
	}

	// 情形 2：文件内容已变化 -> 仅当 statusLine 仍为 tokshare 写入值时局部还原，否则绝不覆盖。
	var root map[string]json.RawMessage
	if err := json.Unmarshal(curBytes, &root); err != nil {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 已被用户改动（无法解析 JSON），跳过还原以防覆盖", e.TargetPath),
		}, false, nil
	}
	var curSL map[string]any
	if slRaw, ok := root["statusLine"]; ok {
		_ = json.Unmarshal(slRaw, &curSL)
	}
	curCmd, _ := curSL["command"].(string)
	if curCmd != e.WrittenCommand {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 的 statusLine 已被用户修改，跳过还原以防覆盖", e.TargetPath),
		}, false, nil
	}

	// statusLine 仍为 tokshare 写入值，但用户修改了其他配置项：仅还原 statusLine 字段，保留用户其余改动。
	if len(e.OrigStatusLineRaw) > 0 {
		root["statusLine"] = e.OrigStatusLineRaw
	} else {
		delete(root, "statusLine")
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return RestoreResult{}, true, err
	}
	out = append(out, '\n')
	mode := os.FileMode(e.OrigMode)
	if mode == 0 {
		mode = 0o600
	}
	if err := config.WriteFileAtomic(e.TargetPath, out, mode); err != nil {
		return RestoreResult{}, true, err
	}
	if e.BackupFile != "" {
		_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
	}
	_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
	return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored_partial"}, false, nil
}

func restorePluginEntry(layout config.Layout, e BackupEntry) (RestoreResult, bool, error) {
	var skipped []string
	for rel, wantHash := range e.PluginFiles {
		full := filepath.Join(e.TargetPath, filepath.FromSlash(rel))
		cur, err := os.ReadFile(full)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return RestoreResult{}, true, err
		}
		if sha256Hex(cur) != wantHash {
			skipped = append(skipped, rel)
			continue
		}
		if bakName, ok := e.PluginBackups[rel]; ok {
			orig, err := os.ReadFile(filepath.Join(backupsDir(layout), bakName))
			if err != nil {
				return RestoreResult{}, true, err
			}
			if err := config.WriteFileAtomic(full, orig, 0o644); err != nil {
				return RestoreResult{}, true, err
			}
			_ = os.Remove(filepath.Join(backupsDir(layout), bakName))
		} else {
			_ = os.Remove(full)
		}
	}

	if len(skipped) > 0 {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("App 插件文件 %s 已被用户改动，跳过删除以防覆盖", strings.Join(skipped, ", ")),
		}, false, nil
	}

	// 尝试清理我们创建的空目录（不强制删除用户留下的其他文件）。
	_ = os.Remove(filepath.Join(e.TargetPath, "sidecars", "quota"))
	_ = os.Remove(filepath.Join(e.TargetPath, "sidecars"))
	if !e.Existed {
		_ = os.Remove(e.TargetPath)
	}
	action := "removed"
	if e.Existed {
		action = "restored"
	}
	return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: action}, false, nil
}

func resolveDir(overrides map[string]string, client model.Client, fallback string) string {
	if overrides != nil {
		if v := strings.TrimSpace(overrides[string(client)]); v != "" {
			return v
		}
	}
	return fallback
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func userHomeOrEmpty() string {
	h, _ := os.UserHomeDir()
	return h
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func isTokshareHookCmd(cmd string, client model.Client) bool {
	return strings.Contains(cmd, "hook statusline") && strings.Contains(cmd, string(client))
}
