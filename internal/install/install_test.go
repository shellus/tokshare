package install

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

type fakeAccountSource struct {
	client model.Client
	acct   *model.Account
}

func (f fakeAccountSource) Client() model.Client { return f.client }
func (f fakeAccountSource) Current(context.Context) (*model.Account, error) {
	return f.acct, nil
}

type recordRunner struct {
	calls [][]string
}

func (r *recordRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	return nil, nil
}

func TestThirdParty_ByteForByteRestoreAndUserModificationProtection(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	tokBin := filepath.Join(layout.Bin(), "tokshare")

	// 准备三个合成第三方目录
	agyCLIDir := filepath.Join(home, ".gemini", "antigravity-cli")
	claudeDir := filepath.Join(home, ".claude")
	agyAppDir := filepath.Join(home, ".gemini", "antigravity")
	for _, d := range []string{agyCLIDir, claudeDir, agyAppDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 故意使用非标准缩进、保留键顺序和尾部空行，以严格测试逐字节还原！
	// 已有 statusLine 命令时 tokshare 不改动（见 existing_statusline_is_never_modified），此处只测无命令时的接入与还原。
	origAgyBytes := []byte("{\n    \"theme\": \"dark\",\n    \"statusLine\": { \"padding\": 1 }\n}\n\n")
	origClaudeBytes := []byte("{\n\t\"model\": \"sonnet\"\n}\n")

	agySettings := filepath.Join(agyCLIDir, "settings.json")
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(agySettings, origAgyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeSettings, origClaudeBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	opts := IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: tokBin,
		OS:          "linux",
	}

	// 连续接入两次，验证幂等性不破坏原始备份。
	if _, err := IntegrateThirdParty(opts); err != nil {
		t.Fatalf("first IntegrateThirdParty failed: %v", err)
	}
	if _, err := IntegrateThirdParty(opts); err != nil {
		t.Fatalf("second IntegrateThirdParty failed: %v", err)
	}

	// 原本没有命令：hook 无需转发。
	savedAgy, err := hook.LoadSavedStatusLine(layout, model.ClientAntigravityCLI)
	if err != nil || savedAgy.ActiveOriginalCommand() != "" {
		t.Fatalf("saved agy statusline = %+v, err=%v", savedAgy, err)
	}

	// 检查 App 插件已写入符合官方 plugin.json / sidecars 文档的正确结构。
	pluginDir := filepath.Join(home, ".gemini", "config", "plugins", "tokshare")
	pluginBytes, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil {
		t.Fatalf("missing plugin.json: %v", err)
	}
	var pluginDoc map[string]any
	if err := json.Unmarshal(pluginBytes, &pluginDoc); err != nil {
		t.Fatalf("invalid plugin.json: %v", err)
	}
	if pluginDoc["name"] != "tokshare" || pluginDoc["version"] != "1.0.0" {
		t.Fatalf("unexpected plugin.json: %s", string(pluginBytes))
	}
	sidecarBytes, err := os.ReadFile(filepath.Join(pluginDir, "sidecars", "quota", "sidecar.json"))
	if err != nil {
		t.Fatalf("missing sidecar.json: %v", err)
	}
	var sidecarDoc map[string]any
	if err := json.Unmarshal(sidecarBytes, &sidecarDoc); err != nil {
		t.Fatalf("invalid sidecar.json: %v", err)
	}
	if sidecarDoc["command"] != tokBin || sidecarDoc["restart_policy"] != "on-failure" || !strings.Contains(string(sidecarBytes), `"hook"`) || !strings.Contains(string(sidecarBytes), `"plugin"`) {
		t.Fatalf("unexpected sidecar.json: %s", string(sidecarBytes))
	}

	// 卸载还原 -> 必须与安装前逐字节完全一致！
	restores, err := RestoreThirdParty(layout)
	if err != nil {
		t.Fatalf("RestoreThirdParty failed: %v", err)
	}
	for _, r := range restores {
		if r.Warning != "" {
			t.Fatalf("unexpected restore warning: %+v", r)
		}
	}

	gotAgy, err := os.ReadFile(agySettings)
	if err != nil || !bytes.Equal(gotAgy, origAgyBytes) {
		t.Fatalf("antigravity settings not byte-for-byte restored!\ngot:  %q\nwant: %q", gotAgy, origAgyBytes)
	}
	gotClaude, err := os.ReadFile(claudeSettings)
	if err != nil || !bytes.Equal(gotClaude, origClaudeBytes) {
		t.Fatalf("claude settings not byte-for-byte restored!\ngot:  %q\nwant: %q", gotClaude, origClaudeBytes)
	}
	if _, err := os.Stat(pluginDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plugin dir should be removed, stat err=%v", err)
	}

	// ---- 子测试：无原 statusLine 时设置 stack_with_default=true，且新建文件卸载后删除 ----
	t.Run("no_original_sets_stack_with_default_and_removes_created_file", func(t *testing.T) {
		home2 := t.TempDir()
		layout2 := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		cliDir2 := filepath.Join(home2, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(cliDir2, 0o755); err != nil {
			t.Fatal(err)
		}
		settings2 := filepath.Join(cliDir2, "settings.json")

		if _, err := IntegrateThirdParty(IntegrateOptions{
			Layout:      layout2,
			HomeDir:     home2,
			TokshareBin: filepath.Join(layout2.Bin(), "tokshare"),
			OS:          "linux",
		}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(settings2)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["statusLine"]["stack_with_default"] != true {
			t.Fatalf("expected stack_with_default=true when no original command, got %+v", doc["statusLine"])
		}
		if _, err := RestoreThirdParty(layout2); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(settings2); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("newly created settings.json should be deleted on uninstall, err=%v", err)
		}
	})

	// ---- 子测试：用户手动修改 statusLine 与插件后，uninstall 不得覆盖 ----
	t.Run("user_modified_files_not_overwritten", func(t *testing.T) {
		if _, err := IntegrateThirdParty(opts); err != nil {
			t.Fatal(err)
		}

		// 用户把 Antigravity CLI 的 statusLine 改成了自己的新脚本
		userModifiedAgy := []byte(`{"theme":"dark","statusLine":{"type":"command","command":"my-custom-bar"}}` + "\n")
		if err := os.WriteFile(agySettings, userModifiedAgy, 0o600); err != nil {
			t.Fatal(err)
		}

		// 用户修改了 Claude Code 的其他字段（未改 statusLine）
		curClaude, err := os.ReadFile(claudeSettings)
		if err != nil {
			t.Fatal(err)
		}
		var cdoc map[string]any
		if err := json.Unmarshal(curClaude, &cdoc); err != nil {
			t.Fatal(err)
		}
		cdoc["userAddedKey"] = "keep-me"
		modClaude, _ := json.MarshalIndent(cdoc, "", "  ")
		if err := os.WriteFile(claudeSettings, modClaude, 0o600); err != nil {
			t.Fatal(err)
		}

		// 用户修改了 App 插件的 sidecar.json
		userSidecar := []byte(`{"command":"custom","args":["x"]}` + "\n")
		sidecarPath := filepath.Join(pluginDir, "sidecars", "quota", "sidecar.json")
		if err := os.WriteFile(sidecarPath, userSidecar, 0o644); err != nil {
			t.Fatal(err)
		}

		results, err := RestoreThirdParty(layout)
		if err != nil {
			t.Fatal(err)
		}
		byTarget := map[string]RestoreResult{}
		for _, r := range results {
			byTarget[r.Target] = r
		}

		if byTarget[TargetAntigravityCLIStatusLine].Action != "skipped_modified" {
			t.Fatalf("agy expected skipped_modified, got %+v", byTarget[TargetAntigravityCLIStatusLine])
		}
		gotAgy2, _ := os.ReadFile(agySettings)
		if !bytes.Equal(gotAgy2, userModifiedAgy) {
			t.Fatalf("user modified agy settings was overwritten!")
		}

		if byTarget[TargetClaudeCodeStatusLine].Action != "restored_partial" {
			t.Fatalf("claude expected restored_partial, got %+v", byTarget[TargetClaudeCodeStatusLine])
		}
		gotClaude2, _ := os.ReadFile(claudeSettings)
		if !strings.Contains(string(gotClaude2), `"keep-me"`) || strings.Contains(string(gotClaude2), "statusLine") {
			t.Fatalf("claude partial restore lost user key or original statusLine: %s", string(gotClaude2))
		}

		if byTarget[TargetAntigravityAppPlugin].Action != "skipped_modified" {
			t.Fatalf("plugin expected skipped_modified, got %+v", byTarget[TargetAntigravityAppPlugin])
		}
		gotSidecar, _ := os.ReadFile(sidecarPath)
		if !bytes.Equal(gotSidecar, userSidecar) {
			t.Fatalf("user modified sidecar.json was overwritten!")
		}
	})
}

func TestInstallScenariosAndInteractiveSharing(t *testing.T) {
	// 搭建符合 docs/dev-spec/api.md 的模拟服务端（users / session / ingest / me/accounts / me/pools / me/shares / me/assignments）
	var (
		createdUsers int
		joinedPools  []string
		sharedKeys   []string
		assignments  []AssignmentRequest
		nextAccID    int64 = 1
		accIDToModel       = map[int64]model.Account{}
		accKeyToID         = map[string]int64{}
	)
	const (
		generatedPersonalKey = "ABCD1234EFGH"
		existingPersonalKey  = "23456789ABCD"
		validPoolKey         = "ZZZZ9999XXXX"
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/users", func(w http.ResponseWriter, r *http.Request) {
		createdUsers++
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"key": generatedPersonalKey})
	})
	mux.HandleFunc("/api/v1/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "tokshare_session", Value: "ok", Path: "/"})
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "user"})
	})
	mux.HandleFunc("/api/v1/ingest", func(w http.ResponseWriter, r *http.Request) {
		gr, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "bad gzip", http.StatusBadRequest)
			return
		}
		defer gr.Close()
		var req protocol.IngestRequest
		if err := json.NewDecoder(gr).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		for _, a := range req.Accounts {
			if _, ok := accKeyToID[a.Key]; !ok {
				id := nextAccID
				nextAccID++
				accKeyToID[a.Key] = id
				accIDToModel[id] = a
			}
		}
		_ = json.NewEncoder(w).Encode(protocol.IngestResponse{ServerTime: time.Now().UnixMilli()})
	})
	mux.HandleFunc("/api/v1/me/accounts", func(w http.ResponseWriter, r *http.Request) {
		type accItem struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		}
		out := make([]accItem, 0, len(accKeyToID))
		for k, id := range accKeyToID {
			out = append(out, accItem{ID: id, Key: k})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"accounts": out})
	})
	mux.HandleFunc("/api/v1/me/pools", func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("tokshare_session"); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		joinedPools = append(joinedPools, req["pool_key"]+":"+req["nickname"])
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"pool_id": "pool-1", "pool_name": "TeamPool"})
	})
	mux.HandleFunc("/api/v1/me/shares", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PoolID    string `json:"pool_id"`
			AccountID int64  `json:"account_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		acct, ok := accIDToModel[req.AccountID]
		if !ok {
			http.Error(w, "account not found", http.StatusNotFound)
			return
		}
		sharedKeys = append(sharedKeys, req.PoolID+":"+acct.Key)
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("/api/v1/me/assignments", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			HostID    string       `json:"host_id"`
			Client    model.Client `json:"client"`
			ValidFrom int64        `json:"valid_from"`
			ValidTo   int64        `json:"valid_to"`
			AccountID int64        `json:"account_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		acct, ok := accIDToModel[req.AccountID]
		if !ok {
			http.Error(w, "account not found", http.StatusNotFound)
			return
		}
		assignments = append(assignments, AssignmentRequest{
			HostID:  req.HostID,
			Client:  req.Client,
			From:    req.ValidFrom,
			To:      req.ValidTo,
			Account: acct,
		})
		w.WriteHeader(http.StatusCreated)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	acctGoogle := model.LoginAccount(model.ProviderGoogle, "alice@example.com", "ws1")
	acctOpenAI := model.LoginAccount(model.ProviderOpenAI, "alice-codex@example.com", "org1")
	acctClaude := model.LoginAccount(model.ProviderAnthropic, "alice-claude@example.com", "org2")
	sources := []collect.AccountSource{
		fakeAccountSource{client: model.ClientAntigravityCLI, acct: &acctGoogle},
		fakeAccountSource{client: model.ClientCodex, acct: &acctOpenAI},
		fakeAccountSource{client: model.ClientClaudeCode, acct: &acctClaude},
	}

	// 场景 1：自用、已有个人 KEY
	t.Run("scenario1_self_use_key_only", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		home := t.TempDir()
		var out bytes.Buffer
		res, err := Install(context.Background(), InstallOptions{
			Layout:         layout,
			HomeDir:        home,
			ServerURL:      srv.URL,
			PersonalKey:    "2345-6789-abcd", // 验证大小写与连字符容错
			SkipBinaryCopy: true,
			SkipAutostart:  true,
			Out:            &out,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.PersonalKey != existingPersonalKey || res.CreatedPersonal || res.JoinedPool != nil {
			t.Fatalf("unexpected scenario1 result: %+v", res)
		}
		cfg, err := config.Load(layout.Config())
		if err != nil || len(cfg.Targets) != 1 || cfg.Targets[0].Key != existingPersonalKey {
			t.Fatalf("unexpected config: %+v, err=%v", cfg, err)
		}

		// 默认 uninstall 保留 config.yaml（host_id）和 state.db
		if err := os.WriteFile(layout.StateDB(), []byte("fake-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Uninstall(context.Background(), UninstallOptions{
			Layout:        layout,
			HomeDir:       home,
			Purge:         false,
			SkipAutostart: true,
		}); err != nil {
			t.Fatal(err)
		}
		cfg2, err := config.Load(layout.Config())
		if err != nil || cfg2.HostID != cfg.HostID {
			t.Fatalf("uninstall without --purge must preserve host_id")
		}
		if _, err := os.Stat(layout.StateDB()); err != nil {
			t.Fatalf("uninstall without --purge must preserve state.db")
		}

		// --purge 彻底删除目录
		if _, err := Uninstall(context.Background(), UninstallOptions{
			Layout:        layout,
			HomeDir:       home,
			Purge:         true,
			SkipAutostart: true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(layout.Root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("--purge should delete TOKSHARE_HOME, err=%v", err)
		}
	})

	// 场景 2：被邀请、无个人 KEY，交互勾选账号 [1,3] + Codex 最近 7 天确认 y、Claude n
	t.Run("scenario2_pool_only_interactive", func(t *testing.T) {
		createdUsers = 0
		joinedPools = nil
		sharedKeys = nil
		assignments = nil

		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		var out bytes.Buffer
		fixedNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

		res, err := Install(context.Background(), InstallOptions{
			Layout:         layout,
			HomeDir:        t.TempDir(),
			ServerURL:      srv.URL,
			PoolKey:        "zzzz-9999-xxxx",
			Nickname:       "Alice",
			Interactive:    true,
			In:             strings.NewReader("1,3\ny\nn\n"),
			Out:            &out,
			AccountSources: sources,
			SkipBinaryCopy: true,
			SkipAutostart:  true,
			Now:            func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatal(err)
		}
		if createdUsers != 1 || !res.CreatedPersonal || res.PersonalKey != generatedPersonalKey {
			t.Fatalf("expected auto-created personal user, got count=%d res=%+v", createdUsers, res)
		}
		if !strings.Contains(out.String(), model.FormatKey(generatedPersonalKey)) {
			t.Fatalf("output should display formatted personal key:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "设置用户名和密码") || !strings.Contains(out.String(), srv.URL) {
			t.Fatalf("output should prompt user to login web UI to set username and password:\n%s", out.String())
		}
		if len(joinedPools) != 1 || joinedPools[0] != validPoolKey+":Alice" {
			t.Fatalf("joinedPools = %v", joinedPools)
		}
		if len(sharedKeys) != 2 || sharedKeys[0] != "pool-1:"+acctGoogle.Key || sharedKeys[1] != "pool-1:"+acctClaude.Key {
			t.Fatalf("sharedKeys = %v", sharedKeys)
		}
		if len(assignments) != 1 || assignments[0].Client != model.ClientCodex || assignments[0].Account.Key != acctOpenAI.Key {
			t.Fatalf("assignments = %+v", assignments)
		}
		if assignments[0].To-assignments[0].From != int64(7*24*time.Hour/time.Millisecond) {
			t.Fatalf("assignment window != 7 days: %+v", assignments[0])
		}
	})

	// 场景 3：被邀请、已有个人 KEY，非交互模式 -> 绝不共享任何账号！
	t.Run("scenario3_key_and_pool_noninteractive_shares_nothing", func(t *testing.T) {
		createdUsers = 0
		joinedPools = nil
		sharedKeys = nil
		assignments = nil

		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		var out bytes.Buffer
		res, err := Install(context.Background(), InstallOptions{
			Layout:         layout,
			HomeDir:        t.TempDir(),
			ServerURL:      srv.URL,
			PersonalKey:    existingPersonalKey,
			PoolKey:        validPoolKey,
			Nickname:       "Bob",
			Interactive:    false,
			In:             strings.NewReader("all\ny\ny\n"), // 即使 stdin 有输入，非交互也不得共享
			Out:            &out,
			AccountSources: sources,
			SkipBinaryCopy: true,
			SkipAutostart:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if createdUsers != 0 || res.CreatedPersonal {
			t.Fatalf("scenario3 must reuse existing personal key")
		}
		if len(joinedPools) != 1 || joinedPools[0] != validPoolKey+":Bob" {
			t.Fatalf("joinedPools = %v", joinedPools)
		}
		if len(sharedKeys) != 0 || len(res.SharedAccounts) != 0 {
			t.Fatalf("non-interactive install must NOT share any account, got %v", sharedKeys)
		}
		if len(assignments) != 0 {
			t.Fatalf("non-interactive install must NOT create 7d assignments, got %v", assignments)
		}
		if !strings.Contains(out.String(), "非交互") {
			t.Fatalf("expected non-interactive notice in output:\n%s", out.String())
		}
	})
}

func TestAutostart_ThreePlatformsUnit(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}

	t.Run("windows_mock", func(t *testing.T) {
		rr := &recordRunner{}
		cfg := AutostartConfig{
			OS:         "windows",
			HomeDir:    home,
			Layout:     layout,
			TaskName:   "tokshare-unit-test",
			CustomHome: true,
			Runner:     rr,
			StartNow:   true,
		}
		xmlStr, err := RenderWindowsTaskXML(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"LeastPrivilege", "InteractiveToken", "PT0S", "<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>", "tokshare-launcher.exe"} {
			if !strings.Contains(xmlStr, want) {
				t.Fatalf("windows XML missing %q:\n%s", want, xmlStr)
			}
		}
		if err := InstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		if len(rr.calls) != 2 || rr.calls[0][0] != "schtasks" || rr.calls[0][1] != "/Create" || rr.calls[1][1] != "/Run" {
			t.Fatalf("unexpected windows calls: %v", rr.calls)
		}
		rr.calls = nil
		if err := UninstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		if len(rr.calls) < 2 || rr.calls[0][1] != "/End" || rr.calls[1][1] != "/Delete" {
			t.Fatalf("unexpected windows uninstall calls: %v", rr.calls)
		}
	})

	t.Run("darwin_mock", func(t *testing.T) {
		rr := &recordRunner{}
		cfg := AutostartConfig{
			OS:         "darwin",
			HomeDir:    home,
			Layout:     layout,
			UID:        "501",
			CustomHome: true,
			Runner:     rr,
		}
		if err := InstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		plistPath := LaunchAgentPath(cfg)
		b, err := os.ReadFile(plistPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "io.tokshare.agent") || !strings.Contains(string(b), "TOKSHARE_HOME") {
			t.Fatalf("unexpected plist:\n%s", string(b))
		}
		if err := UninstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(plistPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plist should be removed")
		}
	})

	t.Run("linux_mock", func(t *testing.T) {
		rr := &recordRunner{}
		cfg := AutostartConfig{
			OS:            "linux",
			HomeDir:       home,
			XDGConfigHome: filepath.Join(home, ".config"),
			Layout:        layout,
			CustomHome:    true,
			Runner:        rr,
		}
		if err := InstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		unitPath := SystemdUnitPath(cfg)
		b, err := os.ReadFile(unitPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "ExecStart=") || !strings.Contains(string(b), "Restart=always") {
			t.Fatalf("unexpected systemd unit:\n%s", string(b))
		}
		if err := UninstallAutostart(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(unitPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unit file should be removed")
		}
	})
}

func TestAutostart_WindowsRealScheduledTaskCreateAndDelete(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only scheduled task integration test")
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatal(err)
	}
	taskName := "tokshare-test-" + hex.EncodeToString(rnd[:])
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	cfg := AutostartConfig{
		OS:          "windows",
		HomeDir:     t.TempDir(),
		Layout:      layout,
		LauncherBin: filepath.Join(layout.Bin(), "tokshare-launcher.exe"),
		TaskName:    taskName,
		CustomHome:  true,
		StartNow:    false, // 仅验证注册与删除，不执行不存在的占位路径
	}

	defer func() {
		_ = UninstallAutostart(context.Background(), cfg)
	}()

	if err := InstallAutostart(context.Background(), cfg); err != nil {
		t.Fatalf("real Windows task create failed: %v", err)
	}
	exists, err := QueryWindowsTask(context.Background(), cfg)
	if err != nil || !exists {
		t.Fatalf("expected task %s to exist, exists=%v err=%v", taskName, exists, err)
	}
	if err := UninstallAutostart(context.Background(), cfg); err != nil {
		t.Fatalf("real Windows task delete failed: %v", err)
	}
	existsAfter, _ := QueryWindowsTask(context.Background(), cfg)
	if existsAfter {
		t.Fatalf("task %s still exists after uninstall", taskName)
	}
}

func TestIsStatusLineIntegrated(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(agyDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte("{\"theme\": \"dark\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 安装前：未接入
	if ok, reason := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); ok || reason == "" {
		t.Fatalf("before install: expected not integrated, got ok=%v reason=%q", ok, reason)
	}

	// 2. 安装后：已接入
	_, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, reason := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); !ok || reason != "" {
		t.Fatalf("after install: expected integrated, got ok=%v reason=%q", ok, reason)
	}

	// 3. 用户手动禁用 statusLine：检测为未就绪
	disabledJSON := `{"theme":"dark","statusLine":{"type":"command","command":"` + filepath.ToSlash(filepath.Join(layout.Bin(), "tokshare")) + ` hook statusline --client antigravity-cli","enabled":false}}`
	if err := os.WriteFile(settingsPath, []byte(disabledJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, reason := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); ok || !strings.Contains(reason, "禁用") {
		t.Fatalf("disabled statusLine: expected false, got ok=%v reason=%q", ok, reason)
	}

	// 4. 用户把命令改成别的程序：检测为未就绪
	otherCmdJSON := `{"theme":"dark","statusLine":{"type":"command","command":"my-custom-status","enabled":true}}`
	if err := os.WriteFile(settingsPath, []byte(otherCmdJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, reason := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); ok || !strings.Contains(reason, "tokshare") {
		t.Fatalf("replaced statusLine: expected false, got ok=%v reason=%q", ok, reason)
	}

	// 5. 还原安装后再卸载：检测为未接入
	if _, err := IntegrateThirdParty(IntegrateOptions{
		Layout:      layout,
		HomeDir:     home,
		TokshareBin: filepath.Join(layout.Bin(), "tokshare"),
		OS:          "linux",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreThirdParty(layout); err != nil {
		t.Fatal(err)
	}
	if ok, _ := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); ok {
		t.Fatal("after restore: expected not integrated")
	}
}

func TestIsPathWithinDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".tokshare")
	sibling := root + "2"

	cases := []struct {
		name   string
		target string
		dir    string
		want   bool
	}{
		{"inside_bin", filepath.Join(root, "bin", "tokshare.exe"), root, true},
		{"inside_prev", filepath.Join(root, "bin", "tokshare-launcher.exe.prev"), root, true},
		{"exact_dir", root, root, true},
		{"sibling_prefix", filepath.Join(sibling, "bin", "tokshare.exe"), root, false},
		{"unrelated", filepath.Join(t.TempDir(), "other", "tokshare.exe"), root, false},
		{"empty_dir", filepath.Join(root, "bin", "tokshare.exe"), "", false},
		{"empty_target", "", root, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPathWithinDir(tc.target, tc.dir); got != tc.want {
				t.Fatalf("isPathWithinDir(%q, %q) = %v, want %v", tc.target, tc.dir, got, tc.want)
			}
		})
	}
	if runtime.GOOS == "windows" {
		upper := strings.ToUpper(filepath.Join(root, "bin", "tokshare.exe"))
		if !isPathWithinDir(upper, root) {
			t.Fatalf("expected case-insensitive match on Windows for %q in %q", upper, root)
		}
	}
}

type failDeleteMissingTaskRunner struct {
	calls [][]string
}

func (r *failDeleteMissingTaskRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	if len(args) > 0 && (args[0] == "/Delete" || args[0] == "/Query") {
		return []byte("ERROR: The system cannot find the file specified."), errors.New("not found")
	}
	return nil, nil
}

func TestUninstallWindowsTask_StopsProcessesEvenWhenTaskMissing(t *testing.T) {
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	runner := &failDeleteMissingTaskRunner{}
	var stoppedRoot string
	cfg := AutostartConfig{
		OS:       "windows",
		HomeDir:  t.TempDir(),
		Layout:   layout,
		TaskName: "tokshare-missing-task",
		Runner:   runner,
		StopProcesses: func(_ context.Context, installRoot string) error {
			stoppedRoot = installRoot
			return nil
		},
	}
	if err := UninstallAutostart(context.Background(), cfg); err != nil {
		t.Fatalf("UninstallAutostart failed: %v", err)
	}
	if stoppedRoot != layout.Root {
		t.Fatalf("StopProcesses called with %q, want %q", stoppedRoot, layout.Root)
	}
}

func TestThirdParty_ExistingStatusLineIsNeverModified(t *testing.T) {
	home := t.TempDir()
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	tokBin := filepath.Join(layout.Bin(), "tokshare")
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	claudeDir := filepath.Join(home, ".claude")
	for _, d := range []string{agyDir, claudeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	hookAgy := HookStatusLineCommand(tokBin, model.ClientAntigravityCLI, "linux")
	agyBytes := []byte("{\n  \"statusLine\": {\"type\": \"command\", \"command\": \"example-bar\"}\n}\n")
	composed, _ := json.Marshal(hookAgyFor(tokBin) + " -- example-bar")
	claudeBytes := []byte(`{"statusLine": {"type": "command", "command": ` + string(composed) + `}}` + "\n")
	agySettings := filepath.Join(agyDir, "settings.json")
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(agySettings, agyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeSettings, claudeBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	opts := IntegrateOptions{Layout: layout, HomeDir: home, TokshareBin: tokBin, OS: "linux"}
	for i := 0; i < 2; i++ {
		results, err := IntegrateThirdParty(opts)
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]IntegrateResult{}
		for _, r := range results {
			by[r.Target] = r
		}
		agy := by[TargetAntigravityCLIStatusLine]
		if agy.Action != "skipped_existing" || !strings.Contains(agy.Warning, hookAgy+" -- example-bar") {
			t.Fatalf("agy expected skipped_existing with composed hint, got %+v", agy)
		}
		if by[TargetClaudeCodeStatusLine].Action != "skipped_external" {
			t.Fatalf("claude expected skipped_external, got %+v", by[TargetClaudeCodeStatusLine])
		}
	}
	for path, want := range map[string][]byte{agySettings: agyBytes, claudeSettings: claudeBytes} {
		if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
			t.Fatalf("%s was modified: %q", path, got)
		}
	}
	if ok, _ := IsStatusLineIntegrated(layout, model.ClientAntigravityCLI); ok {
		t.Fatal("agy with a foreign command must not count as integrated")
	}
	if ok, reason := IsStatusLineIntegrated(layout, model.ClientClaudeCode); !ok {
		t.Fatalf("externally composed claude command should count as integrated: %s", reason)
	}
	results, err := RestoreThirdParty(layout)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Target == TargetClaudeCodeStatusLine && r.Action != "skipped_external" {
			t.Fatalf("external entry must not be restored: %+v", r)
		}
	}
	for path, want := range map[string][]byte{agySettings: agyBytes, claudeSettings: claudeBytes} {
		if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
			t.Fatalf("%s was modified by uninstall: %q", path, got)
		}
	}
}

func hookAgyFor(tokBin string) string {
	return HookStatusLineCommand(tokBin, model.ClientClaudeCode, "linux")
}
