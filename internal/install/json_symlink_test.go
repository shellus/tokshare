package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
)

func TestSurgicalJSONEdit_PreservesOrderIndentBOMCRLFAndNoHTMLEscape(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 含 UTF-8 BOM、CRLF、非字母键序、4 空格缩进、未转义 <>& 以及尾部空行
	orig := "\xef\xbb\xbf{\r\n" +
		"    \"zebra\": \"a && b > c < d\",\r\n" +
		"    \"alpha\": 42,\r\n" +
		"    \"statusLine\": {\r\n" +
		"        \"type\": \"command\",\r\n" +
		"        \"command\": \"echo x && y > /dev/null\"\r\n" +
		"    },\r\n" +
		"    \"middle\": [1, 2, 3]\r\n" +
		"}\r\n\r\n"

	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	tokBin := filepath.Join(layout.Bin(), "tokshare")
	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: tokBin,
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}

	afterInstall, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(afterInstall, utf8BOM) {
		t.Fatal("BOM was lost after install")
	}
	if !bytes.Contains(afterInstall, []byte("\r\n")) {
		t.Fatal("CRLF was lost after install")
	}
	s := string(afterInstall)
	idxZ := strings.Index(s, `"zebra"`)
	idxA := strings.Index(s, `"alpha"`)
	idxSL := strings.Index(s, `"statusLine"`)
	idxM := strings.Index(s, `"middle"`)
	if !(idxZ >= 0 && idxZ < idxA && idxA < idxSL && idxSL < idxM) {
		t.Fatalf("key order changed after install:\n%s", s)
	}
	if !strings.Contains(s, `"zebra": "a && b > c < d"`) {
		t.Fatalf("untouched string was mutated or HTML-escaped:\n%s", s)
	}
	if strings.Contains(s, `\u0026`) || strings.Contains(s, `\u003c`) || strings.Contains(s, `\u003e`) {
		t.Fatalf("unexpected HTML escaping in output:\n%s", s)
	}
	if !strings.HasSuffix(s, "    \"middle\": [1, 2, 3]\r\n}\r\n\r\n") {
		t.Fatalf("trailing formatting/indent changed:\n%q", s)
	}

	// 模拟 Claude Code 自己改写了其他键（alpha: 42 -> 99），随后卸载触发局部还原
	modifiedByApp := bytes.Replace(afterInstall, []byte(`"alpha": 42`), []byte(`"alpha": 99`), 1)
	if err := os.WriteFile(settingsPath, modifiedByApp, 0o600); err != nil {
		t.Fatal(err)
	}

	restores, err := RestoreThirdParty(layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(restores) != 1 || restores[0].Action != "restored_partial" {
		t.Fatalf("expected restored_partial, got %+v", restores)
	}

	afterPartial, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	expectedPartial := strings.Replace(orig, `"alpha": 42`, `"alpha": 99`, 1)
	if string(afterPartial) != expectedPartial {
		t.Fatalf("partial restore mutated bytes outside statusLine!\ngot:  %q\nwant: %q", string(afterPartial), expectedPartial)
	}
}

func TestSurgicalJSONEdit_InsertAndDeleteWithoutReordering(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	orig := "\xef\xbb\xbf{\r\n\t\"zKey\": \"1 < 2 & 3 > 0\",\r\n\t\"aKey\": true\r\n}\r\n"
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}

	afterInstall, _ := os.ReadFile(settingsPath)
	// 修改 aKey: true -> false 触发局部删除 statusLine
	modified := bytes.Replace(afterInstall, []byte(`"aKey": true`), []byte(`"aKey": false`), 1)
	if err := os.WriteFile(settingsPath, modified, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreThirdParty(layout); err != nil {
		t.Fatal(err)
	}
	afterDelete, _ := os.ReadFile(settingsPath)
	want := strings.Replace(orig, `"aKey": true`, `"aKey": false`, 1)
	if string(afterDelete) != want {
		t.Fatalf("partial delete mutated untouched bytes!\ngot:  %q\nwant: %q", string(afterDelete), want)
	}
}

func TestInvalidJSON_SkippedWithoutWriting(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	broken := []byte("// jsonc comment\n{\"statusLine\": }\n")
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(settingsPath, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	results, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	})
	if err != nil {
		t.Fatalf("invalid json should skip with warning instead of failing: %v", err)
	}
	var found bool
	for _, r := range results {
		if r.Target == TargetClaudeCodeStatusLine {
			found = true
			if r.Action != "skipped_invalid_json" || r.Warning == "" {
				t.Fatalf("expected skipped_invalid_json with warning, got %+v", r)
			}
		}
	}
	if !found {
		t.Fatal("missing claude result")
	}
	got, _ := os.ReadFile(settingsPath)
	if !bytes.Equal(got, broken) {
		t.Fatal("invalid json file was modified!")
	}
}

func TestAppPluginSidecarConfig_EnableAndRestore(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	agyAppDir := filepath.Join(home, ".gemini", "antigravity")
	cfgDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(agyAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	origCfg := "\xef\xbb\xbf{\r\n  \"zebra\": \"x & y\",\r\n  \"sidecars\": {\r\n    \"other/worker\": {\r\n      \"enabled\": false\r\n    }\r\n  }\r\n}\r\n"
	cfgPath := filepath.Join(cfgDir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(origCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}

	afterInstall, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	// 验证已按官方文档在 config.json 中启用 sidecars["tokshare/quota"].enabled = true
	rawSC, found, err := GetJSONMemberRaw(afterInstall, []string{"sidecars", AppSidecarID})
	if err != nil || !found || !isTokshareSidecarEnabledObj(rawSC) {
		t.Fatalf("expected sidecars[%q]={enabled:true}, got found=%v raw=%s err=%v\nfull:\n%s", AppSidecarID, found, rawSC, err, afterInstall)
	}
	// 其余键顺序与未转义字符保留
	if !bytes.HasPrefix(afterInstall, utf8BOM) || !strings.Contains(string(afterInstall), `"zebra": "x & y"`) {
		t.Fatalf("config.json lost BOM or mutated untouched keys:\n%s", afterInstall)
	}

	// 未修改直接卸载 -> 逐字节还原
	if _, err := RestoreThirdParty(layout); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != origCfg {
		t.Fatalf("config.json not byte-for-byte restored!\ngot:  %q\nwant: %q", string(got), origCfg)
	}

	// 再次安装后模拟用户改动其他键 -> 局部还原只删除 tokshare/quota，保留 other/worker 与用户新键值
	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}
	afterInstall2, _ := os.ReadFile(cfgPath)
	userEdited := bytes.Replace(afterInstall2, []byte(`"zebra": "x & y"`), []byte(`"zebra": "new & val"`), 1)
	if err := os.WriteFile(cfgPath, userEdited, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreThirdParty(layout); err != nil {
		t.Fatal(err)
	}
	afterPartial, _ := os.ReadFile(cfgPath)
	wantPartial := strings.Replace(origCfg, `"zebra": "x & y"`, `"zebra": "new & val"`, 1)
	if string(afterPartial) != wantPartial {
		t.Fatalf("config.json partial restore mismatch!\ngot:  %q\nwant: %q", string(afterPartial), wantPartial)
	}

	// 若用户修改了 tokshare/quota 本身（例如设为 enabled: false），卸载时跳过不覆盖
	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}
	afterInstall3, _ := os.ReadFile(cfgPath)
	userDisabled, err := SetJSONMember(afterInstall3, []string{"sidecars", AppSidecarID}, map[string]any{"enabled": false})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, userDisabled, 0o600); err != nil {
		t.Fatal(err)
	}
	restores, err := RestoreThirdParty(layout)
	if err != nil {
		t.Fatal(err)
	}
	var cfgRes RestoreResult
	for _, r := range restores {
		if r.Target == TargetAntigravityAppSidecarConfig {
			cfgRes = r
		}
	}
	if cfgRes.Action != "skipped_modified" {
		t.Fatalf("expected skipped_modified when user changed sidecar config, got %+v", cfgRes)
	}
	got3, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(got3, userDisabled) {
		t.Fatal("user-disabled sidecar config was overwritten!")
	}
}

func TestSymlinkAndJunctionPreservation(t *testing.T) {
	home := t.TempDir()
	dotfiles := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}

	// 1. 若系统允许创建文件符号链接，完整验证 settings.json、config.json 与 plugin 目录符号链接不变
	t.Run("file_and_dir_symlinks", func(t *testing.T) {
		claudeDir := filepath.Join(home, ".claude")
		agyAppDir := filepath.Join(home, ".gemini", "antigravity")
		geminiCfgDir := filepath.Join(home, ".gemini", "config")
		pluginsDir := filepath.Join(geminiCfgDir, "plugins")
		for _, d := range []string{claudeDir, agyAppDir, pluginsDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		realSettings := filepath.Join(dotfiles, "claude-settings.json")
		origBytes := []byte("{\n  \"theme\": \"light\"\n}\n")
		if err := os.WriteFile(realSettings, origBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		linkSettings := filepath.Join(claudeDir, "settings.json")
		if err := os.Symlink(realSettings, linkSettings); err != nil {
			t.Skipf("os.Symlink not permitted on this host: %v", err)
		}

		realPluginDir := filepath.Join(dotfiles, "tokshare-plugin")
		if err := os.MkdirAll(realPluginDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkPluginDir := filepath.Join(pluginsDir, "tokshare")
		if err := os.Symlink(realPluginDir, linkPluginDir); err != nil {
			t.Skipf("dir os.Symlink not permitted on this host: %v", err)
		}

		// config.json 也设为悬空符号链接（目标文件安装前尚不存在）
		realGeminiCfg := filepath.Join(dotfiles, "gemini-config.json")
		linkGeminiCfg := filepath.Join(geminiCfgDir, "config.json")
		if err := os.Symlink(realGeminiCfg, linkGeminiCfg); err != nil {
			t.Skipf("dangling os.Symlink not permitted on this host: %v", err)
		}

		if _, err := IntegrateThirdParty(IntegrateOptions{
			Layout:      layout,
			HomeDir:     home,
			TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
			OS:          runtime.GOOS,
		}); err != nil {
			t.Fatal(err)
		}

		// 写入必须作用于目标文件，符号链接本身不变
		fi, err := os.Lstat(linkSettings)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("settings.json symlink was replaced! mode=%v err=%v", fi.Mode(), err)
		}
		targetContent, _ := os.ReadFile(realSettings)
		if !strings.Contains(string(targetContent), "hook statusline") {
			t.Fatalf("symlink target was not updated: %s", targetContent)
		}
		fiCfg, err := os.Lstat(linkGeminiCfg)
		if err != nil || fiCfg.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("config.json symlink was replaced! err=%v", err)
		}
		cfgTargetBytes, err := os.ReadFile(realGeminiCfg)
		if err != nil || !strings.Contains(string(cfgTargetBytes), AppSidecarID) {
			t.Fatalf("config.json symlink target not written: err=%v content=%s", err, cfgTargetBytes)
		}
		if _, err := os.Stat(filepath.Join(realPluginDir, "plugin.json")); err != nil {
			t.Fatalf("plugin symlink target missing plugin.json: %v", err)
		}

		// 卸载后符号链接本身仍保留，且目标文件逐字节还原（悬空链接的目标文件被删除，链接保留）
		if _, err := RestoreThirdParty(layout); err != nil {
			t.Fatal(err)
		}
		fi2, err := os.Lstat(linkSettings)
		if err != nil || fi2.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("settings.json symlink was broken on uninstall! mode=%v err=%v", fi2.Mode(), err)
		}
		restoredTarget, _ := os.ReadFile(realSettings)
		if !bytes.Equal(restoredTarget, origBytes) {
			t.Fatalf("symlink target not restored byte-for-byte")
		}
		fiCfg2, err := os.Lstat(linkGeminiCfg)
		if err != nil || fiCfg2.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("config.json symlink was broken on uninstall! err=%v", err)
		}
		if _, err := os.Stat(realGeminiCfg); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dangling config.json target created by install should be removed on uninstall, err=%v", err)
		}
		fiPlug, err := os.Lstat(linkPluginDir)
		if err != nil || fiPlug.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("plugin dir symlink was removed on uninstall! err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(realPluginDir, "plugin.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plugin.json inside symlink target should be removed")
		}
	})

	// 2. Windows 无需管理员权限也可测试真实目录联接（Junction），验证插件目录重定向链接不被破坏
	if runtime.GOOS == "windows" {
		t.Run("windows_directory_junction_plugin_dir", func(t *testing.T) {
			homeJ := t.TempDir()
			targetJ := filepath.Join(t.TempDir(), "managed-tokshare-plugin")
			if err := os.MkdirAll(targetJ, 0o755); err != nil {
				t.Fatal(err)
			}
			agyAppDir := filepath.Join(homeJ, ".gemini", "antigravity")
			pluginsParent := filepath.Join(homeJ, ".gemini", "config", "plugins")
			if err := os.MkdirAll(agyAppDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(pluginsParent, 0o755); err != nil {
				t.Fatal(err)
			}
			junctionPath := filepath.Join(pluginsParent, "tokshare")
			if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", junctionPath, targetJ).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
			}

			layoutJ := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
			if _, err := IntegrateThirdParty(IntegrateOptions{
				Layout:      layoutJ,
				HomeDir:     homeJ,
				TokshareBin: filepath.Join(layoutJ.Bin(), "tokshare.exe"),
				OS:          "windows",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(targetJ, "plugin.json")); err != nil {
				t.Fatalf("junction target missing plugin.json: %v", err)
			}
			if _, err := RestoreThirdParty(layoutJ); err != nil {
				t.Fatal(err)
			}
			// 联接本身必须保留，目标内的 plugin.json 已被清理
			if _, err := os.Lstat(junctionPath); err != nil {
				t.Fatalf("junction was removed on uninstall: %v", err)
			}
			if _, err := os.Stat(filepath.Join(targetJ, "plugin.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("plugin.json in junction target should be removed")
			}
		})
	}
}

func TestJsonMarshalNoEscapeHTMLUnit(t *testing.T) {
	b, err := marshalNoEscapeHTML(map[string]string{"cmd": "a && b > c < d"}, "", "  ", "\n")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "a && b > c < d") {
		t.Fatalf("HTML chars were escaped: %s", string(b))
	}
}

func TestHookStatusLineCommand_SpacePathExecutesUnderClientShells(t *testing.T) {
	if runtime.GOOS != "windows" {
		cmd := HookStatusLineCommand("/Users/First Last/.tokshare/bin/tokshare", model.ClientClaudeCode, "darwin")
		if cmd != `'/Users/First Last/.tokshare/bin/tokshare' hook statusline --client claude-code` {
			t.Fatalf("unexpected unix command: %q", cmd)
		}
		return
	}

	// 编译一个真实回显 argv+stdin 的假 tokshare.exe 到含空格路径
	base := t.TempDir()
	binDir := filepath.Join(base, "First Last", ".tokshare", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(base, "echo_tok.go")
	src := `package main
import (
	"fmt"
	"io"
	"os"
	"strings"
)
func main() {
	in, _ := io.ReadAll(os.Stdin)
	fmt.Printf("ARGS=%s|IN=%s", strings.Join(os.Args[1:], ","), strings.TrimSpace(string(in)))
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	tokExe := filepath.Join(binDir, "tokshare.exe")
	if out, err := exec.Command("go", "build", "-o", tokExe, srcPath).CombinedOutput(); err != nil {
		t.Fatalf("build fake tokshare.exe failed: %v\n%s", err, string(out))
	}

	// 1. Antigravity CLI（模拟 agy.exe 的 exec.Command("cmd", "/c", command)）
	if err := ensureWindowsAgyWrapper(tokExe); err != nil {
		t.Fatal(err)
	}
	agyCmd := hookStatusLineCommandWithBash(tokExe, model.ClientAntigravityCLI, "windows", true)
	if strings.Contains(agyCmd, `"`) {
		t.Fatalf("agy Windows hook command must not contain double quotes (Go EscapeArg breaks cmd /c): %q", agyCmd)
	}
	c1 := exec.Command("cmd", "/c", agyCmd)
	c1.Stdin = strings.NewReader("AGY_IN")
	out1, err := c1.CombinedOutput()
	if err != nil {
		t.Fatalf("agy cmd /c failed: %v (%s)", err, string(out1))
	}
	if string(out1) != "ARGS=hook,statusline,--client,antigravity-cli|IN=AGY_IN" {
		t.Fatalf("agy output = %q", string(out1))
	}

	// 2. Claude Code（Git Bash）
	if bashPath := hook.FindGitBash(os.Environ()); bashPath != "" {
		claudeBashCmd := hookStatusLineCommandWithBash(tokExe, model.ClientClaudeCode, "windows", true)
		c2 := exec.Command(bashPath, "-c", claudeBashCmd)
		c2.Stdin = strings.NewReader("CLAUDE_BASH_IN")
		out2, err := c2.CombinedOutput()
		if err != nil {
			t.Fatalf("claude git bash failed: %v (%s)", err, string(out2))
		}
		if string(out2) != "ARGS=hook,statusline,--client,claude-code|IN=CLAUDE_BASH_IN" {
			t.Fatalf("claude git bash output = %q", string(out2))
		}
	}

	// 3. Claude Code（无 Git Bash 时回退 PowerShell）
	claudePSCmd := hookStatusLineCommandWithBash(tokExe, model.ClientClaudeCode, "windows", false)
	c3 := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", claudePSCmd)
	c3.Stdin = strings.NewReader("CLAUDE_PS_IN")
	out3, err := c3.CombinedOutput()
	if err != nil {
		t.Fatalf("claude powershell fallback failed: %v (%s)", err, string(out3))
	}
	if string(out3) != "ARGS=hook,statusline,--client,claude-code|IN=CLAUDE_PS_IN" {
		t.Fatalf("claude powershell output = %q", string(out3))
	}
}
