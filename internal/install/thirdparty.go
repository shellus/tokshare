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
	TargetAntigravityCLIStatusLine    = "antigravity-cli-statusline"
	TargetClaudeCodeStatusLine        = "claude-code-statusline"
	TargetAntigravityAppPlugin        = "antigravity-app-plugin"
	TargetAntigravityAppSidecarConfig = "antigravity-app-sidecar-config"

	AppSidecarID = "tokshare/quota"
)

// BackupManifest 保存在 <TOKSHARE_HOME>/install/manifest.json，记录全部第三方配置改动与备份。
type BackupManifest struct {
	Version int           `json:"version"`
	Entries []BackupEntry `json:"entries"`
}

type BackupEntry struct {
	ID                  string            `json:"id"`
	Kind                string            `json:"kind"` // statusline / plugin / sidecar_config
	Client              model.Client      `json:"client"`
	TargetPath          string            `json:"target_path"`
	Existed             bool              `json:"existed"`
	BackupFile          string            `json:"backup_file,omitempty"`
	OrigMode            uint32            `json:"orig_mode,omitempty"`
	WrittenSHA256       string            `json:"written_sha256,omitempty"`
	WrittenCommand      string            `json:"written_command,omitempty"`
	OrigStatusLineRaw   string            `json:"orig_statusline_raw,omitempty"`
	OrigSidecarRaw      string            `json:"orig_sidecar_raw,omitempty"`
	SidecarsParentExist bool              `json:"sidecars_parent_exist,omitempty"`
	PluginFiles         map[string]string `json:"plugin_files,omitempty"` // relPath -> written sha256
	PluginBackups       map[string]string `json:"plugin_backups,omitempty"`
	// External 表示 statusLine 由用户或其他配置工具组合接入 tokshare，install 未写入，uninstall 不还原。
	External bool `json:"external,omitempty"`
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
	Action  string // installed / updated / skipped_existing / skipped_external / skipped_not_found / skipped_invalid_json
	Message string
	Warning string
}

type RestoreResult struct {
	Target  string
	Path    string
	Action  string // restored / restored_partial / removed / skipped_modified / skipped_external / already_removed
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
// 规则按各客户端实测 shell 确定：
//   - Windows + Antigravity CLI：agy 使用 Go exec.Command("cmd", "/c", command)，双引号会被 EscapeArg 转义为 \" 导致 cmd 失败；
//     无空格/特殊字符时直接输出无引号路径；含空格/特殊字符时由 prepareStatusLineCommand 生成 bin/hook-agy.cmd 并返回 ^ 转义路径。
//   - Windows + Claude Code：实测默认由 Git Bash (bash.exe -c) 执行，无 Git Bash 时回退 PowerShell；
//     统一使用正斜杠路径，无空格时无引号（两者皆可执行），含空格时按本机是否装有 Git Bash 分别生成单引号或 PowerShell `& '...'`。
//   - Linux / macOS：POSIX sh / bash 单引号转义。
func HookStatusLineCommand(tokshareBin string, client model.Client, goos string) string {
	return hookStatusLineCommandWithBash(tokshareBin, client, goos, hook.FindGitBash(os.Environ()) != "")
}

func hookStatusLineCommandWithBash(tokshareBin string, client model.Client, goos string, hasGitBash bool) string {
	args := " hook statusline --client " + string(client)
	if goos == "windows" {
		if client == model.ClientClaudeCode {
			slash := filepath.ToSlash(tokshareBin)
			if !strings.ContainsAny(slash, " \t'\"\\$`!#&*()[]{}<>|;?") {
				return slash + args
			}
			if hasGitBash {
				return "'" + strings.ReplaceAll(slash, "'", `'\''`) + "'" + args
			}
			return "& '" + strings.ReplaceAll(slash, "'", "''") + "'" + args
		}
		// Antigravity CLI on Windows (exec.Command("cmd", "/c", command))
		if !needsWindowsCmdWrapper(tokshareBin) {
			return tokshareBin + args
		}
		wrapper := filepath.Join(filepath.Dir(tokshareBin), "hook-agy.cmd")
		return escapeCmdPathNoQuotes(wrapper)
	}
	if !strings.ContainsAny(tokshareBin, " \t'\"\\$`!#&*()[]{}<>|;?") {
		return tokshareBin + args
	}
	return "'" + strings.ReplaceAll(tokshareBin, "'", `'\''`) + "'" + args
}

func needsWindowsCmdWrapper(path string) bool {
	return strings.ContainsAny(path, " \t&|<>()^%\"'")
}

func escapeCmdPathNoQuotes(path string) string {
	repl := strings.NewReplacer(
		"^", "^^",
		" ", "^ ",
		"&", "^&",
		"|", "^|",
		"<", "^<",
		">", "^>",
		"(", "^(",
		")", "^)",
	)
	return repl.Replace(path)
}

func ensureWindowsAgyWrapper(tokshareBin string) error {
	if !needsWindowsCmdWrapper(tokshareBin) {
		return nil
	}
	wrapper := filepath.Join(filepath.Dir(tokshareBin), "hook-agy.cmd")
	base := filepath.Base(tokshareBin)
	content := fmt.Sprintf("@echo off\r\n\"%%~dp0%s\" hook statusline --client %s %%*\r\n", base, model.ClientAntigravityCLI)
	return config.WriteFileAtomic(wrapper, []byte(content), 0o755)
}

// IntegrateThirdParty 检测本机已安装的 Antigravity CLI、Claude Code 与 Antigravity App，
// 备份原配置并以最小改动（保留符号链接、BOM、缩进、键序与未转义字符）接入 statusLine 与 App 插件。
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

	// 3. Antigravity App 插件（sidecar）及 ~/.gemini/config/config.json 启用
	agyAppDir := resolveDir(opts.DataDir, model.ClientAntigravityApp, filepath.Join(opts.HomeDir, ".gemini", "antigravity"))
	pluginDir := filepath.Join(opts.HomeDir, ".gemini", "config", "plugins", "tokshare")
	geminiConfigPath := filepath.Join(opts.HomeDir, ".gemini", "config", "config.json")
	if dirExists(agyAppDir) {
		res, err := integrateAppPlugin(opts, manifest, pluginDir)
		if err != nil {
			return results, err
		}
		results = append(results, res)

		cfgRes, err := integrateSidecarConfig(opts, manifest, geminiConfigPath)
		if err != nil {
			return results, err
		}
		results = append(results, cfgRes)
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
	if opts.OS == "windows" && client == model.ClientAntigravityCLI {
		if err := ensureWindowsAgyWrapper(opts.TokshareBin); err != nil {
			return IntegrateResult{}, err
		}
	}
	hookCmd := HookStatusLineCommand(opts.TokshareBin, client, opts.OS)
	existingEntry := manifest.find(targetID)

	targetFile, existed, _, origMode, err := statFollowSymlink(settingsPath)
	if err != nil {
		return IntegrateResult{}, err
	}

	var rawOrig []byte
	if existed {
		rawOrig, err = os.ReadFile(targetFile)
		if err != nil {
			return IntegrateResult{}, err
		}
	}

	srcBytes := rawOrig
	if !existed {
		srcBytes = []byte("{}\n")
	}

	// 严格校验 JSON；无法解析则跳过并提示，绝不写入覆盖！
	curSLRaw, hasSL, jerr := GetJSONMemberRaw(srcBytes, []string{"statusLine"})
	if jerr != nil {
		return IntegrateResult{
			Target:  targetID,
			Path:    settingsPath,
			Action:  "skipped_invalid_json",
			Warning: fmt.Sprintf("%s 不是合法的 JSON 对象，跳过写入以防破坏原配置", settingsPath),
		}, nil
	}

	var curSL map[string]any
	if hasSL && string(strings.TrimSpace(string(curSLRaw))) != "null" {
		if err := json.Unmarshal(curSLRaw, &curSL); err != nil {
			return IntegrateResult{
				Target:  targetID,
				Path:    settingsPath,
				Action:  "skipped_invalid_json",
				Warning: fmt.Sprintf("%s 中的 statusLine 不是合法对象，跳过写入以防破坏原配置", settingsPath),
			}, nil
		}
	}
	curCmd, _ := curSL["command"].(string)

	// 已有 statusLine 命令且不是 tokshare 上次写入的值：绝不改动，状态栏归用户或其他配置工具管理。
	alreadyHooked := existingEntry != nil && !existingEntry.External && curCmd != "" && curCmd == existingEntry.WrittenCommand
	if curCmd != "" && !alreadyHooked {
		if isTokshareHookCmd(curCmd, client) {
			// 外部已把 tokshare 组合进命令：仅登记供状态检查使用；命令即事实，清理隐藏的转发状态。
			if existingEntry != nil && existingEntry.BackupFile != "" {
				_ = os.Remove(filepath.Join(backupsDir(opts.Layout), existingEntry.BackupFile))
			}
			_ = os.Remove(hook.SavedStatusLinePath(opts.Layout, client))
			manifest.upsert(BackupEntry{
				ID:             targetID,
				Kind:           "statusline",
				Client:         client,
				TargetPath:     settingsPath,
				Existed:        existed,
				WrittenCommand: curCmd,
				External:       true,
			})
			return IntegrateResult{Target: targetID, Path: settingsPath, Action: "skipped_external"}, nil
		}
		return IntegrateResult{
			Target: targetID,
			Path:   settingsPath,
			Action: "skipped_existing",
			Warning: fmt.Sprintf("%s 已配置 statusLine，tokshare 不改动；如需采集额度，请在管理该配置的地方把命令改为：%s -- %s",
				settingsPath, hookCmd, curCmd),
		}, nil
	}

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
			OrigStatusLineRaw: string(curSLRaw),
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

	outBytes, err := SetJSONMember(srcBytes, []string{"statusLine"}, newSL)
	if err != nil {
		return IntegrateResult{
			Target:  targetID,
			Path:    settingsPath,
			Action:  "skipped_invalid_json",
			Warning: fmt.Sprintf("%s 编辑失败（%v），跳过写入", settingsPath, err),
		}, nil
	}

	if err := writeFileAtomicFollowSymlink(settingsPath, outBytes, origMode); err != nil {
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

	pluginJSON, err := marshalNoEscapeHTML(map[string]any{
		"name":        "tokshare",
		"version":     "1.0.0",
		"description": "Report Antigravity App account and quota to tokshare",
	}, "", "  ", "\n")
	if err != nil {
		return IntegrateResult{}, err
	}
	pluginJSON = append(pluginJSON, '\n')

	sidecarJSON, err := marshalNoEscapeHTML(map[string]any{
		"command":        opts.TokshareBin,
		"args":           []string{"hook", "plugin"},
		"restart_policy": "on-failure",
		"display_name":   "tokshare quota",
		"description":    "Report Antigravity App account and quota observations to tokshare",
	}, "", "  ", "\n")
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
		// 使用 Lstat，若 pluginDir 本身是符号链接也视为原本存在，卸载绝不删除用户的符号链接！
		_, err := os.Lstat(pluginDir)
		entry.Existed = err == nil
	}

	// 若 pluginDir 本身是符号链接，先解析到其目标目录再在其下写入文件。
	effectiveDir, _, err := resolveWriteTarget(pluginDir)
	if err != nil {
		return IntegrateResult{}, err
	}

	for rel, content := range files {
		full := filepath.Join(effectiveDir, filepath.FromSlash(rel))
		if existing == nil {
			target, existedTarget, _, _, serr := statFollowSymlink(full)
			if serr == nil && existedTarget {
				if orig, rerr := os.ReadFile(target); rerr == nil {
					bakName := "plugin-" + strings.ReplaceAll(rel, "/", "_") + ".bak"
					if err := config.WriteFileAtomic(filepath.Join(backupsDir(opts.Layout), bakName), orig, 0o600); err != nil {
						return IntegrateResult{}, err
					}
					entry.PluginBackups[rel] = bakName
				}
			}
		}
		if err := writeFileAtomicFollowSymlink(full, content, 0o644); err != nil {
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

// integrateSidecarConfig 按 Antigravity 官方文档在 ~/.gemini/config/config.json 中启用 sidecar "tokshare/quota"。
// 复用与 settings.json 完全相同的备份、符号链接追踪与最小改动规则。
func integrateSidecarConfig(opts IntegrateOptions, manifest *BackupManifest, configPath string) (IntegrateResult, error) {
	existingEntry := manifest.find(TargetAntigravityAppSidecarConfig)

	targetFile, existed, _, origMode, err := statFollowSymlink(configPath)
	if err != nil {
		return IntegrateResult{}, err
	}
	var rawOrig []byte
	if existed {
		rawOrig, err = os.ReadFile(targetFile)
		if err != nil {
			return IntegrateResult{}, err
		}
	}
	srcBytes := rawOrig
	if !existed {
		srcBytes = []byte("{}\n")
	}

	// 检查 config.json 合法性以及现有 sidecars / tokshare/quota 状态。
	sidecarsRaw, hasSidecars, err := GetJSONMemberRaw(srcBytes, []string{"sidecars"})
	if err != nil {
		return IntegrateResult{
			Target:  TargetAntigravityAppSidecarConfig,
			Path:    configPath,
			Action:  "skipped_invalid_json",
			Warning: fmt.Sprintf("%s 不是合法的 JSON 对象，跳过启用 App sidecar", configPath),
		}, nil
	}
	var curSidecarRaw json.RawMessage
	if hasSidecars {
		r, _, rerr := GetJSONMemberRaw(srcBytes, []string{"sidecars", AppSidecarID})
		if rerr != nil {
			return IntegrateResult{
				Target:  TargetAntigravityAppSidecarConfig,
				Path:    configPath,
				Action:  "skipped_invalid_json",
				Warning: fmt.Sprintf("%s 中的 sidecars 不是合法对象，跳过启用 App sidecar", configPath),
			}, nil
		}
		curSidecarRaw = r
	}
	_ = sidecarsRaw

	alreadyConfigured := existingEntry != nil && len(curSidecarRaw) > 0 && isTokshareSidecarEnabledObj(curSidecarRaw)

	var entry BackupEntry
	if alreadyConfigured {
		entry = *existingEntry
		entry.TargetPath = configPath
	} else {
		entry = BackupEntry{
			ID:                  TargetAntigravityAppSidecarConfig,
			Kind:                "sidecar_config",
			Client:              model.ClientAntigravityApp,
			TargetPath:          configPath,
			Existed:             existed,
			OrigMode:            uint32(origMode),
			OrigSidecarRaw:      string(curSidecarRaw),
			SidecarsParentExist: hasSidecars,
		}
		if existed {
			bakName := TargetAntigravityAppSidecarConfig + ".bak"
			if err := config.WriteFileAtomic(filepath.Join(backupsDir(opts.Layout), bakName), rawOrig, 0o600); err != nil {
				return IntegrateResult{}, err
			}
			entry.BackupFile = bakName
		}
	}

	outBytes, err := SetJSONMember(srcBytes, []string{"sidecars", AppSidecarID}, map[string]any{"enabled": true})
	if err != nil {
		return IntegrateResult{
			Target:  TargetAntigravityAppSidecarConfig,
			Path:    configPath,
			Action:  "skipped_invalid_json",
			Warning: fmt.Sprintf("%s 写入 App sidecar 启用项失败（%v），跳过", configPath, err),
		}, nil
	}
	if err := writeFileAtomicFollowSymlink(configPath, outBytes, origMode); err != nil {
		return IntegrateResult{}, err
	}

	entry.WrittenSHA256 = sha256Hex(outBytes)
	manifest.upsert(entry)
	action := "installed"
	if alreadyConfigured {
		action = "updated"
	}
	return IntegrateResult{Target: TargetAntigravityAppSidecarConfig, Path: configPath, Action: action}, nil
}

// RestoreThirdParty 还原安装时修改过的第三方配置。
// 未被用户改动的文件严格逐字节还原（安装前不存在则删除），符号链接均作用于链接目标且保持链接本身不变；
// 用户已改动目标配置项时跳过并提示，绝不覆盖；用户仅改动其他配置项时只做最小局部还原。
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
			if e.External {
				results = append(results, RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "skipped_external"})
				continue
			}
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
		case "sidecar_config":
			res, keep, err := restoreSidecarConfigEntry(layout, e)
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
	targetFile, existedNow, _, curMode, err := statFollowSymlink(e.TargetPath)
	if err != nil {
		return RestoreResult{}, true, err
	}
	if !existedNow {
		_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
		if e.BackupFile != "" {
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
		}
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "already_removed"}, false, nil
	}

	curBytes, err := os.ReadFile(targetFile)
	if err != nil {
		return RestoreResult{}, true, err
	}

	// 情形 1：文件自安装后未被改动 -> 严格逐字节还原（或删除新建目标文件，保持符号链接本身不变）。
	if sha256Hex(curBytes) == e.WrittenSHA256 {
		if e.Existed {
			origBytes, err := os.ReadFile(filepath.Join(backupsDir(layout), e.BackupFile))
			if err != nil {
				return RestoreResult{}, true, fmt.Errorf("读取备份 %s 失败: %w", e.BackupFile, err)
			}
			mode := os.FileMode(e.OrigMode)
			if mode == 0 {
				mode = curMode
			}
			if err := writeFileAtomicFollowSymlink(e.TargetPath, origBytes, mode); err != nil {
				return RestoreResult{}, true, err
			}
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
			_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
			return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored"}, false, nil
		}
		if err := removeFileFollowSymlink(e.TargetPath); err != nil {
			return RestoreResult{}, true, err
		}
		_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "removed"}, false, nil
	}

	// 情形 2：文件内容已变化 -> 仅当 statusLine 仍为 tokshare 写入值时局部修改 statusLine 成员，其余字节不动。
	curSLRaw, found, jerr := GetJSONMemberRaw(curBytes, []string{"statusLine"})
	if jerr != nil {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 已被用户改动（无法解析 JSON），跳过还原以防覆盖", e.TargetPath),
		}, false, nil
	}
	var curSL map[string]any
	if found {
		_ = json.Unmarshal(curSLRaw, &curSL)
	}
	curCmd, _ := curSL["command"].(string)
	if !found || curCmd != e.WrittenCommand {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 的 statusLine 已被用户修改，跳过还原以防覆盖", e.TargetPath),
		}, false, nil
	}

	var out []byte
	if len(e.OrigStatusLineRaw) > 0 {
		out, err = SetJSONMember(curBytes, []string{"statusLine"}, json.RawMessage(e.OrigStatusLineRaw))
	} else {
		out, err = DeleteJSONMember(curBytes, []string{"statusLine"}, false)
	}
	if err != nil {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 局部还原失败（%v），跳过以防覆盖", e.TargetPath, err),
		}, false, nil
	}

	mode := os.FileMode(e.OrigMode)
	if mode == 0 {
		mode = curMode
	}
	if err := writeFileAtomicFollowSymlink(e.TargetPath, out, mode); err != nil {
		return RestoreResult{}, true, err
	}
	if e.BackupFile != "" {
		_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
	}
	_ = os.Remove(hook.SavedStatusLinePath(layout, e.Client))
	return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored_partial"}, false, nil
}

func restoreSidecarConfigEntry(layout config.Layout, e BackupEntry) (RestoreResult, bool, error) {
	targetFile, existedNow, _, curMode, err := statFollowSymlink(e.TargetPath)
	if err != nil {
		return RestoreResult{}, true, err
	}
	if !existedNow {
		if e.BackupFile != "" {
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
		}
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "already_removed"}, false, nil
	}
	curBytes, err := os.ReadFile(targetFile)
	if err != nil {
		return RestoreResult{}, true, err
	}

	// 情形 1：未被改动 -> 逐字节还原或删除新建文件。
	if sha256Hex(curBytes) == e.WrittenSHA256 {
		if e.Existed {
			origBytes, err := os.ReadFile(filepath.Join(backupsDir(layout), e.BackupFile))
			if err != nil {
				return RestoreResult{}, true, fmt.Errorf("读取备份 %s 失败: %w", e.BackupFile, err)
			}
			mode := os.FileMode(e.OrigMode)
			if mode == 0 {
				mode = curMode
			}
			if err := writeFileAtomicFollowSymlink(e.TargetPath, origBytes, mode); err != nil {
				return RestoreResult{}, true, err
			}
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
			return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored"}, false, nil
		}
		if err := removeFileFollowSymlink(e.TargetPath); err != nil {
			return RestoreResult{}, true, err
		}
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "removed"}, false, nil
	}

	// 情形 2：用户修改过 config.json -> 仅当 sidecars["tokshare/quota"] 仍为 tokshare 写入的 {"enabled":true} 时最小局部还原。
	curRaw, found, jerr := GetJSONMemberRaw(curBytes, []string{"sidecars", AppSidecarID})
	if jerr != nil {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 已被用户改动（无法解析 JSON），跳过还原以防覆盖", e.TargetPath),
		}, false, nil
	}
	if !found {
		if e.BackupFile != "" {
			_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
		}
		return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "already_removed"}, false, nil
	}
	if !isTokshareSidecarEnabledObj(curRaw) {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 中的 %s 配置已被用户修改，跳过还原以防覆盖", e.TargetPath, AppSidecarID),
		}, false, nil
	}

	var out []byte
	if len(e.OrigSidecarRaw) > 0 {
		out, err = SetJSONMember(curBytes, []string{"sidecars", AppSidecarID}, json.RawMessage(e.OrigSidecarRaw))
	} else {
		out, err = DeleteJSONMember(curBytes, []string{"sidecars", AppSidecarID}, !e.SidecarsParentExist)
	}
	if err != nil {
		return RestoreResult{
			Target:  e.ID,
			Path:    e.TargetPath,
			Action:  "skipped_modified",
			Warning: fmt.Sprintf("%s 局部还原失败（%v），跳过以防覆盖", e.TargetPath, err),
		}, false, nil
	}

	mode := os.FileMode(e.OrigMode)
	if mode == 0 {
		mode = curMode
	}
	if err := writeFileAtomicFollowSymlink(e.TargetPath, out, mode); err != nil {
		return RestoreResult{}, true, err
	}
	if e.BackupFile != "" {
		_ = os.Remove(filepath.Join(backupsDir(layout), e.BackupFile))
	}
	return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: "restored_partial"}, false, nil
}

func restorePluginEntry(layout config.Layout, e BackupEntry) (RestoreResult, bool, error) {
	effectiveDir, isLink, err := resolveWriteTarget(e.TargetPath)
	if err != nil {
		return RestoreResult{}, true, err
	}
	var skipped []string
	for rel, wantHash := range e.PluginFiles {
		full := filepath.Join(effectiveDir, filepath.FromSlash(rel))
		target, existedTarget, _, _, serr := statFollowSymlink(full)
		if serr != nil {
			return RestoreResult{}, true, serr
		}
		if !existedTarget {
			continue
		}
		cur, err := os.ReadFile(target)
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
			if err := writeFileAtomicFollowSymlink(full, orig, 0o644); err != nil {
				return RestoreResult{}, true, err
			}
			_ = os.Remove(filepath.Join(backupsDir(layout), bakName))
		} else {
			_ = removeFileFollowSymlink(full)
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

	_ = os.Remove(filepath.Join(effectiveDir, "sidecars", "quota"))
	_ = os.Remove(filepath.Join(effectiveDir, "sidecars"))
	// 若插件目录原本不存在且不是符号链接，才清理空目录；绝不删除符号链接本身。
	if !e.Existed && !isLink {
		_ = os.Remove(effectiveDir)
	}
	action := "removed"
	if e.Existed || isLink {
		action = "restored"
	}
	return RestoreResult{Target: e.ID, Path: e.TargetPath, Action: action}, false, nil
}

func isTokshareSidecarEnabledObj(raw []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	if len(m) != 1 {
		return false
	}
	v, ok := m["enabled"].(bool)
	return ok && v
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
	if strings.Contains(cmd, "hook statusline") && strings.Contains(cmd, string(client)) {
		return true
	}
	return client == model.ClientAntigravityCLI && strings.Contains(strings.ToLower(cmd), "hook-agy.cmd")
}

// IsStatusLineIntegrated 只读检查指定客户端是否已由 install 接入 statusLine 且当前仍有效。
// 绝不修改第三方配置文件。
func IsStatusLineIntegrated(layout config.Layout, client model.Client) (bool, string) {
	var targetID string
	switch client {
	case model.ClientAntigravityCLI:
		targetID = TargetAntigravityCLIStatusLine
	case model.ClientClaudeCode:
		targetID = TargetClaudeCodeStatusLine
	default:
		return false, "该客户端不支持 statusLine"
	}

	manifest, err := loadBackupManifest(layout)
	if err != nil {
		return false, fmt.Sprintf("读取安装清单失败: %v", err)
	}
	entry := manifest.find(targetID)
	if entry == nil || entry.TargetPath == "" {
		return false, "尚未通过 install 接入 statusLine"
	}

	targetFile, existed, _, _, err := statFollowSymlink(entry.TargetPath)
	if err != nil {
		return false, fmt.Sprintf("读取 settings.json 状态失败: %v", err)
	}
	if !existed {
		return false, "settings.json 不存在"
	}
	raw, err := os.ReadFile(targetFile)
	if err != nil {
		return false, fmt.Sprintf("读取 settings.json 失败: %v", err)
	}
	curSLRaw, found, err := GetJSONMemberRaw(raw, []string{"statusLine"})
	if err != nil || !found || strings.TrimSpace(string(curSLRaw)) == "null" {
		return false, "settings.json 中缺少 statusLine 配置"
	}
	var sl map[string]any
	if err := json.Unmarshal(curSLRaw, &sl); err != nil {
		return false, "settings.json 中 statusLine 格式无效"
	}
	if en, ok := sl["enabled"].(bool); ok && !en {
		return false, "statusLine 已被禁用"
	}
	cmd, _ := sl["command"].(string)
	if cmd == "" || (cmd != entry.WrittenCommand && !isTokshareHookCmd(cmd, client)) {
		return false, "statusLine 命令未指向 tokshare"
	}
	return true, ""
}

// IsAppPluginIntegrated 检查 Antigravity App 插件是否由 install 接入且文件仍在。
// 第二个返回值为 false 时说明原因；install 时未发现 App 也视为未接入。
func IsAppPluginIntegrated(layout config.Layout) (bool, string) {
	manifest, err := loadBackupManifest(layout)
	if err != nil {
		return false, fmt.Sprintf("读取安装清单失败: %v", err)
	}
	entry := manifest.find(TargetAntigravityAppPlugin)
	if entry == nil || entry.TargetPath == "" {
		return false, "尚未通过 install 接入 App 插件"
	}
	sidecar := filepath.Join(entry.TargetPath, "sidecars", "quota", "sidecar.json")
	if _, err := os.Stat(sidecar); err != nil {
		return false, "App 插件文件缺失"
	}
	if manifest.find(TargetAntigravityAppSidecarConfig) == nil {
		return false, "App 配置中未启用 tokshare sidecar"
	}
	return true, ""
}
