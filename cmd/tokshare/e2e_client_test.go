package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/ota"
)

// TestE2E_RealBinaries_FullClientLifecycle 使用真实编译的 tokshare、tokshare-launcher 与真实 tokshare server 进程，
// 在完全隔离的临时 HOME / TOKSHARE_HOME 与合成夹具中验证整条客户端链路：
// 1. 三种 --key / --pool 安装场景（含新账号自动建档共享与 7 天 manual 规则不重复计入，非交互不共享）
// 2. statusLine hook 转发原命令输出不变 + 配额观测落盘进库并出现在真实服务端
// 3. 改 key / target 切换上报目标
// 4. uninstall 逐字节还原第三方配置并保留 config/state.db
// 5. 真实 launcher + tokshare 的 OTA 旧升新（v1.0.0 -> v1.1.0）与坏版本崩溃回退（v1.2.0 -> v1.1.0）后上报恢复
func TestE2E_RealBinaries_FullClientLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式下跳过真实二进制端到端测试")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)

	binDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	// 编译真实二进制：tokshare v1.0.0、tokshare v1.1.0、tokshare-launcher v1.0.0、坏版本 v1.2.0。
	tokV1 := filepath.Join(binDir, "tokshare-v1.0.0"+ext)
	tokV11 := filepath.Join(binDir, "tokshare-v1.1.0"+ext)
	launcherBin := filepath.Join(binDir, "tokshare-launcher"+ext)
	tokBadV12 := filepath.Join(binDir, "tokshare-v1.2.0-bad"+ext)

	buildGoBin(t, tokV1, ".", fmt.Sprintf("-X tokshare/internal/ota.Version=v1.0.0 -X tokshare/internal/ota.PrimaryKey=%s", pubHex))
	buildGoBin(t, tokV11, ".", fmt.Sprintf("-X tokshare/internal/ota.Version=v1.1.0 -X tokshare/internal/ota.PrimaryKey=%s", pubHex))
	buildGoBin(t, launcherBin, "../tokshare-launcher", "-X tokshare/internal/ota.Version=v1.0.0")
	buildBadAgentBin(t, tokBadV12, "v1.2.0")

	// 验证 tokshare version 与 tokshare-launcher --version 版本号统一。
	if out := strings.TrimSpace(runCmd(t, tokV1, nil, nil, "version")); out != "v1.0.0" {
		t.Fatalf("tokshare version = %q, want v1.0.0", out)
	}
	if out := strings.TrimSpace(runCmd(t, launcherBin, nil, nil, "--version")); out != "v1.0.0" {
		t.Fatalf("tokshare-launcher --version = %q, want v1.0.0", out)
	}

	// 启动真实 tokshare server 进程。
	srvURL := startRealServer(t, tokV1)

	// 在真实服务端创建 2 个个人空间与 1 个拼车池（登录创建，所有者自动加入）。
	user1Key := apiCreateUser(t, srvURL, "SelfUser")
	user3Key := apiCreateUser(t, srvURL, "BobUser")
	poolID, poolKey := apiCreatePool(t, srvURL, user1Key, "E2E拼车池", "Owner")

	// --- 子测试 1：场景 1（--key 自用）+ statusLine 转发不变 & 观测上服务端 + 改 target + uninstall 逐字节还原 ---
	t.Run("scenario1_hook_target_uninstall", func(t *testing.T) {
		home := t.TempDir()
		tokHome := t.TempDir()
		origAgy, origClaude := setupSyntheticHome(t, home)
		env := isolatedEnv(home, tokHome)

		// 1. 场景 1 安装（--key --non-interactive --skip-autostart）。
		runCmd(t, tokV1, env, nil,
			"install", "--server", srvURL, "--key", user1Key, "--non-interactive", "--skip-autostart",
		)

		// 校验已安装二进制存在，并执行 hooked 的 statusLine 命令。
		installedTok := filepath.Join(tokHome, "bin", ota.BinaryName("tokshare", runtime.GOOS))
		if _, err := os.Stat(installedTok); err != nil {
			t.Fatalf("期望已安装二进制 %s: %v", installedTok, err)
		}

		// 2. 已有状态栏不被改动；用户组合的 `-- 下游命令` 输出原样透传 + 配额观测落入 spool。
		resetTS := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
		slPayload := fmt.Sprintf(`{
			"product":"antigravity",
			"conversation_id":"sess-e2e-cli",
			"email":"cli-synth@example.invalid",
			"plan_tier":"pro",
			"quota":{"gemini-5h":{"remaining_fraction":0.62,"reset_time":%q}}
		}`, resetTS)
		slOut := runCmd(t, installedTok, env, strings.NewReader(slPayload), "hook", "statusline", "--client", "antigravity-cli", "--", "echo", "ORIG_AGY_SL_OK")
		if !strings.Contains(slOut, "ORIG_AGY_SL_OK") {
			t.Fatalf("statusLine 原命令输出应原样透传，got %q", slOut)
		}

		// 3. 运行 agent --once：消费 spool + 扫描合成日志 + 上报真实服务端。
		runCmd(t, installedTok, env, nil, "agent", "--once")

		// 验证服务端收到事件、观测、且 agent_version == v1.0.0。
		ov := apiGetOverview(t, srvURL, user1Key)
		if ov.Events < 2 || ov.TotalTokens <= 0 {
			t.Fatalf("场景 1 服务端应收到合成事件，got %+v", ov)
		}
		obsCount := apiGetObservationCount(t, srvURL, user1Key)
		if obsCount < 1 {
			t.Fatalf("statusLine 观测应已落库并出现在真实服务端，got count=%d", obsCount)
		}
		hostVer := apiGetHostVersion(t, srvURL, user1Key)
		if hostVer != "v1.0.0" {
			t.Fatalf("服务端记录的 agent_version = %q, want v1.0.0", hostVer)
		}

		// 4. 改 target/key：移除旧目标，改绑到 user3Key，再运行 agent --once -> user3Key 空间收齐全部历史。
		runCmd(t, installedTok, env, nil, "target", "remove", srvURL)
		runCmd(t, installedTok, env, nil, "target", "add", "--server", srvURL, "--key", user3Key)
		listOut := runCmd(t, installedTok, env, nil, "target", "list")
		if !strings.Contains(listOut, srvURL) || strings.Contains(listOut, user3Key) {
			t.Fatalf("target list 应展示服务器且脱敏 KEY:\n%s", listOut)
		}
		runCmd(t, installedTok, env, nil, "agent", "--once")
		ov3 := apiGetOverview(t, srvURL, user3Key)
		if ov3.Events != ov.Events || ov3.TotalTokens != ov.TotalTokens {
			t.Fatalf("改目标后新空间应收到完整历史: want (%d,%d), got (%d,%d)", ov.Events, ov.TotalTokens, ov3.Events, ov3.TotalTokens)
		}

		// 5. uninstall --skip-autostart：第三方配置必须逐字节还原，且保留 config.yaml 和 state.db。
		runCmd(t, installedTok, env, nil, "uninstall", "--skip-autostart")
		gotAgy, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
		if err != nil || !bytes.Equal(gotAgy, origAgy) {
			t.Fatalf("Antigravity CLI settings.json 未逐字节还原!\ngot:  %q\nwant: %q", gotAgy, origAgy)
		}
		gotClaude, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
		if err != nil || !bytes.Equal(gotClaude, origClaude) {
			t.Fatalf("Claude Code settings.json 未逐字节还原!\ngot:  %q\nwant: %q", gotClaude, origClaude)
		}
		if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "plugins", "tokshare")); !os.IsNotExist(err) {
			t.Fatalf("App 插件目录应在卸载后删除，err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(tokHome, "config.yaml")); err != nil {
			t.Fatalf("默认 uninstall 应保留 config.yaml: %v", err)
		}
		if _, err := os.Stat(filepath.Join(tokHome, "state.db")); err != nil {
			t.Fatalf("默认 uninstall 应保留 state.db: %v", err)
		}
	})

	// --- 子测试 2：场景 2（--pool --name Alice 交互安装：自动建个人空间 + 自动 bootstrap 共享 + 最近 7 天 manual 不重复计） ---
	t.Run("scenario2_pool_interactive_share_and_7day_manual", func(t *testing.T) {
		home := t.TempDir()
		tokHome := t.TempDir()
		setupSyntheticHome(t, home)
		env := isolatedEnv(home, tokHome)

		// 交互输入：选择共享全部账号（all），并对检测到的客户端确认最近 7 天（y）。
		installOut := runCmd(t, tokV1, env, strings.NewReader("all\ny\ny\ny\n"),
			"install", "--server", srvURL, "--pool", poolKey, "--name", "Alice", "--interactive", "--skip-autostart",
		)
		if !strings.Contains(installOut, "已自动创建个人空间") || !strings.Contains(installOut, "设置用户名和密码") || !strings.Contains(installOut, "已共享账号") {
			t.Fatalf("场景 2 输出缺少自动创建、设密提示或共享确认:\n%s", installOut)
		}

		// 读取刚生成的个人 KEY。
		cfg, err := config.Load(filepath.Join(tokHome, "config.yaml"))
		if err != nil || len(cfg.Targets) != 1 {
			t.Fatalf("load config: %+v err=%v", cfg, err)
		}
		aliceKey := cfg.Targets[0].Key

		// 验证服务端已存在活跃共享（新账号尚未运行 agent 也已通过 bootstrap 共享成功！）。
		shares := apiGetSharesCount(t, srvURL, aliceKey)
		if shares < 1 {
			t.Fatalf("场景 2 交互勾选共享后，服务端应已有活跃共享，got %d", shares)
		}
		// 验证服务端已存在最近 7 天 manual assignment。
		assigns := apiGetAssignmentsCount(t, srvURL, aliceKey)
		if assigns < 1 {
			t.Fatalf("场景 2 确认最近 7 天后，服务端应已有 assignment，got %d", assigns)
		}

		// 运行 agent --once 两次：验证本地 manual 规则生效、与服务端口径一致、且绝不重复计两次！
		installedTok := filepath.Join(tokHome, "bin", ota.BinaryName("tokshare", runtime.GOOS))
		runCmd(t, installedTok, env, nil, "agent", "--once")
		ovOnce := apiGetOverview(t, srvURL, aliceKey)
		runCmd(t, installedTok, env, nil, "agent", "--once")
		ovTwice := apiGetOverview(t, srvURL, aliceKey)

		if ovOnce.Events == 0 || ovOnce.Events != ovTwice.Events || ovOnce.TotalTokens != ovTwice.TotalTokens {
			t.Fatalf("重复运行 agent 不得重复计数: once=%+v twice=%+v", ovOnce, ovTwice)
		}

		// 校验 doctor 本机统计与服务端个人空间完全一致。
		docJSON := runCmd(t, installedTok, env, nil, "doctor", "--json")
		var doc statusOutput
		if err := json.Unmarshal([]byte(docJSON), &doc); err != nil {
			t.Fatalf("doctor --json parse: %v\n%s", err, docJSON)
		}
		if doc.Report == nil || doc.Report.TotalEvents != ovOnce.Events || doc.Report.TotalTokens != ovOnce.TotalTokens {
			t.Fatalf("doctor 与服务端合计不一致: doctor=(%d,%d) server=(%d,%d)",
				doc.Report.TotalEvents, doc.Report.TotalTokens, ovOnce.Events, ovOnce.TotalTokens)
		}
		// 校验本地至少有事件被归属为 manual（来自安装期 7 天规则）。
		var manualEvents int64
		for _, cs := range doc.Report.Clients {
			manualEvents += cs.Distribution["manual"]
		}
		if manualEvents == 0 {
			t.Fatalf("安装期确认 7 天后本地应有 manual 归属事件，got %+v", doc.Report.Clients)
		}
		// 追加一条共享后的新事件并上报 -> 校验拼车池可见已共享账号的用量（无 7d 观测时共享起点为共享时刻）。
		appendSyntheticCLIEvent(t, home, "sess-e2e-cli", 2, 400, 100)
		runCmd(t, installedTok, env, nil, "agent", "--once")
		poolOv := apiGetPoolOverview(t, srvURL, poolID, aliceKey)
		if poolOv.Events == 0 {
			t.Fatalf("已共享账号的事件应出现在拼车池总览中，got %+v", poolOv)
		}
	})

	// --- 子测试 3：场景 3（--key + --pool --name Bob 非交互安装 -> 绝不共享任何账号） ---
	t.Run("scenario3_key_and_pool_noninteractive_no_share", func(t *testing.T) {
		home := t.TempDir()
		tokHome := t.TempDir()
		setupSyntheticHome(t, home)
		env := isolatedEnv(home, tokHome)

		out := runCmd(t, tokV1, env, strings.NewReader("all\ny\ny\n"),
			"install", "--server", srvURL, "--key", user3Key, "--pool", poolKey, "--name", "Bob", "--non-interactive", "--skip-autostart",
		)
		if !strings.Contains(out, "非交互") {
			t.Fatalf("非交互安装应提示未共享:\n%s", out)
		}
		if shares := apiGetSharesCount(t, srvURL, user3Key); shares != 0 {
			t.Fatalf("非交互安装绝不得共享任何账号，got shares=%d", shares)
		}
	})

	// --- 子测试 4：真实 launcher + tokshare 的 OTA 旧升新（v1.0.0 -> v1.1.0）与坏版本回退（v1.2.0 -> v1.1.0）后上报恢复 ---
	t.Run("ota_real_process_upgrade_and_bad_version_rollback", func(t *testing.T) {
		home := t.TempDir()
		tokHome := t.TempDir()
		setupSyntheticHome(t, home)

		// 搭建前置代理：/api/v1/* 转发给真实 server（可注入 426 触发立即升级），/download/* 提供签名 OTA 镜像。
		mirrorDir := t.TempDir()
		targetURL, _ := url.Parse(srvURL)
		rp := httputil.NewSingleHostReverseProxy(targetURL)

		var (
			mu        sync.Mutex
			return426 bool
		)
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/download/") {
				http.StripPrefix("/download/", http.FileServer(http.Dir(mirrorDir))).ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/api/v1/ingest" {
				mu.Lock()
				force426 := return426
				mu.Unlock()
				if force426 && r.Header.Get("User-Agent") == "tokshare/v1.0.0" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUpgradeRequired)
					_, _ = w.Write([]byte(`{"code":"upgrade_required","message":"trigger ota"}`))
					return
				}
			}
			rp.ServeHTTP(w, r)
		}))
		defer proxy.Close()

		// 安装 v1.0.0 与 launcher 到隔离目录。
		layout := config.Layout{Root: tokHome}
		if err := os.MkdirAll(layout.Bin(), 0o700); err != nil {
			t.Fatal(err)
		}
		copyFileExec(t, tokV1, filepath.Join(layout.Bin(), ota.BinaryName("tokshare", runtime.GOOS)))
		copyFileExec(t, launcherBin, filepath.Join(layout.Bin(), ota.BinaryName("tokshare-launcher", runtime.GOOS)))

		// 使用新个人空间（复用 user1Key 会有既有事件，新建或改用独立 server 均可；这里用带独立 client 数据的 temp server 保持干净）。
		otaSrvURL := startRealServer(t, tokV1)
		otaUserKey := apiCreateUser(t, otaSrvURL, "OTAUser")
		otaTargetURL, _ := url.Parse(otaSrvURL)
		rp = httputil.NewSingleHostReverseProxy(otaTargetURL)

		cfg := &config.Config{
			Version: 1,
			HostID:  "ota-e2e-host-0001",
			Targets: []config.Target{{Server: proxy.URL, Key: otaUserKey}},
			Update:  config.Update{Policy: "auto", Channel: "stable"},
		}
		if err := config.Save(layout.Config(), cfg); err != nil {
			t.Fatal(err)
		}

		// 启动真实 tokshare-launcher 进程，它拉起 bin/tokshare agent。
		lCmd := exec.Command(filepath.Join(layout.Bin(), ota.BinaryName("tokshare-launcher", runtime.GOOS)), "--home", tokHome)
		lCmd.Env = isolatedEnv(home, tokHome)
		if err := lCmd.Start(); err != nil {
			t.Fatalf("启动真实 launcher 失败: %v", err)
		}
		t.Cleanup(func() {
			killProcessTree(lCmd)
			_ = lCmd.Wait()
		})

		// 1. 等待 v1.0.0 正常启动、写健康标记并完成首轮上报。
		waitCondition(t, 20*time.Second, func() bool {
			return apiGetHostVersion(t, otaSrvURL, otaUserKey) == "v1.0.0" &&
				apiGetOverview(t, otaSrvURL, otaUserKey).Events >= 2
		}, "v1.0.0 应上线并上报初始事件")
		baseEvents := apiGetOverview(t, otaSrvURL, otaUserKey).Events

		// 2. 发布已签名的 v1.1.0 到 /download 并让代理返回 426，追加新事件等待 30s 上报节流周期命中 426 立即自动升级。
		publishSignedRelease(t, mirrorDir, "v1.1.0", "stable", tokV11, launcherBin, priv)
		mu.Lock()
		return426 = true
		mu.Unlock()
		appendSyntheticCLIEvent(t, home, "sess-e2e-cli", 10, 500, 100)

		waitCondition(t, 50*time.Second, func() bool {
			hm, err := ota.LoadHealthMarker(layout)
			return err == nil && hm.Version == "v1.1.0"
		}, "v1.0.0 收到 426 后应自动下载验签升级到 v1.1.0 并写入健康标记")

		mu.Lock()
		return426 = false
		mu.Unlock()

		// 确认新版 v1.1.0 正常上报到服务端（含刚刚追加的新事件）。
		waitCondition(t, 45*time.Second, func() bool {
			return apiGetHostVersion(t, otaSrvURL, otaUserKey) == "v1.1.0" &&
				apiGetOverview(t, otaSrvURL, otaUserKey).Events == baseEvents+1
		}, "升级到 v1.1.0 后应向服务端上报新版号并送达新事件")

		// 3. 发布坏版本 v1.2.0（通过 version 自检但启动 agent 立刻崩溃退出），触发升级 -> launcher 崩溃 3 次后自动回退到 v1.1.0！
		publishSignedRelease(t, mirrorDir, "v1.2.0", "stable", tokBadV12, launcherBin, priv)
		env := isolatedEnv(home, tokHome)
		runCmd(t, filepath.Join(layout.Bin(), ota.BinaryName("tokshare", runtime.GOOS)), env, nil, "update")

		waitCondition(t, 30*time.Second, func() bool {
			st, err := ota.LoadState(layout)
			return err == nil && st.Pending == nil && st.IsBlacklisted("v1.2.0") && strings.Contains(st.LastStatus, "rollback:v1.2.0->v1.1.0")
		}, "坏版本 v1.2.0 连续崩溃 3 次后 launcher 应自动回退到 v1.1.0 并加入黑名单")

		// 回退后追加一条新事件 -> 确认 v1.1.0 恢复上报且服务端收到事件与回退状态！
		appendSyntheticCLIEvent(t, home, "sess-e2e-cli", 11, 700, 200)
		waitCondition(t, 45*time.Second, func() bool {
			ver, status := apiGetHostVersionAndStatus(t, otaSrvURL, otaUserKey)
			ov := apiGetOverview(t, otaSrvURL, otaUserKey)
			return ver == "v1.1.0" && strings.Contains(status, "rollback:v1.2.0->v1.1.0") && ov.Events == baseEvents+2
		}, "回退到 v1.1.0 后应恢复上报新事件并在主机心跳上报回退原因")
	})
}

// --- E2E 辅助函数 ---

func buildGoBin(t *testing.T, outPath, pkgDir, ldflags string) {
	t.Helper()
	args := []string{"build"}
	if ldflags != "" {
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, "-o", outPath, pkgDir)
	cmd := exec.Command("go", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %v failed: %v\n%s", args, err, string(out))
	}
}

func buildBadAgentBin(t *testing.T, outPath, ver string) {
	t.Helper()
	srcDir := t.TempDir()
	src := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(%q)
		return
	}
	os.Exit(2)
}
`, ver)
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", outPath, srcFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build bad bin failed: %v\n%s", err, string(out))
	}
}

func startRealServer(t *testing.T, tokBin string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srvDir := t.TempDir()
	cfgPath := filepath.Join(srvDir, "server.yaml")
	cfgYAML := fmt.Sprintf(`version: 1
listen: %q
data_dir: %q
self_register: true
trusted_proxies:
  - "127.0.0.1/32"
`, addr, filepath.Join(srvDir, "data"))
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, tokBin, "server", "--config", cfgPath)
	var logBuf bytes.Buffer
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("启动 tokshare server 失败: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	baseURL := "http://" + addr
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/api/v1/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return baseURL
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("tokshare server 未在超时内就绪，日志:\n%s", logBuf.String())
	return ""
}

func isolatedEnv(homeDir, tokHome string) []string {
	drop := map[string]bool{
		"HOME": true, "USERPROFILE": true, "TOKSHARE_HOME": true,
		"CODEX_HOME": true, "CLAUDE_CONFIG_DIR": true,
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if drop[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"HOME="+homeDir,
		"USERPROFILE="+homeDir,
		"TOKSHARE_HOME="+tokHome,
	)
	return out
}

func runCmd(t *testing.T, bin string, env []string, stdin io.Reader, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("执行 %s %v 失败: %v\nstdout:\n%s\nstderr:\n%s", filepath.Base(bin), args, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func setupSyntheticHome(t *testing.T, home string) (origAgySettings, origClaudeSettings []byte) {
	t.Helper()
	now := time.Now().UTC()
	recentTS := now.Add(-2 * time.Hour).Format(time.RFC3339)

	// 1. Antigravity CLI 目录 + 原 settings.json + 日志 + transcript.jsonl
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	agySessDir := filepath.Join(agyDir, "brain", "sess-e2e-cli", ".system_generated", "logs")
	agyLogDir := filepath.Join(agyDir, "log")
	for _, d := range []string{agySessDir, agyLogDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	origAgySettings = []byte("{\n    \"theme\": \"dark\",\n    \"statusLine\": { \"type\": \"command\", \"command\": \"echo ORIG_AGY_SL_OK\", \"padding\": 1 }\n}\n\n")
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), origAgySettings, 0o600); err != nil {
		t.Fatal(err)
	}
	logName := fmt.Sprintf("cli-%s.log", now.Format("20060102_150405"))
	logLine := fmt.Sprintf("I%s %s.100000 100 server_oauth.go:221] applyAuthResult: email=cli-synth@example.invalid, authMethod=consumer, quotaProject=\n",
		now.Add(-3*time.Hour).Format("0102"), now.Add(-3*time.Hour).Format("15:04:05"))
	if err := os.WriteFile(filepath.Join(agyLogDir, logName), []byte(logLine), 0o600); err != nil {
		t.Fatal(err)
	}
	cliTranscript := fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"model":"gemini-4-neon-high","input_tokens":1000,"cache_read_tokens":2000,"output_tokens":300}`+"\n", recentTS)
	if err := os.WriteFile(filepath.Join(agySessDir, "transcript.jsonl"), []byte(cliTranscript), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Antigravity App 空目录（用于测试插件接入与卸载还原）
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 3. Claude Code 目录 + settings.json + .claude.json + 合成历史会话（在 7 天内，用于验证安装期 7 天 manual 规则）
	claudeDir := filepath.Join(home, ".claude")
	claudeProj := filepath.Join(claudeDir, "projects", "proj-synth")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	origClaudeSettings = []byte("{\n\t\"model\": \"sonnet\",\n\t\"statusLine\": {\"type\": \"command\", \"command\": \"echo ORIG_CLAUDE_SL_OK\"}\n}\n")
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), origClaudeSettings, 0o600); err != nil {
		t.Fatal(err)
	}
	claudeState := `{"oauthAccount":{"emailAddress":"claude-synth@example.invalid","organizationUuid":"org-synth-1"}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeState), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeHist := fmt.Sprintf(`{"type":"assistant","uuid":"u-synth-1","sessionId":"claude-sess-1","timestamp":%q,"message":{"id":"msg-synth-1","model":"claude-sonnet-4-5","usage":{"input_tokens":500,"cache_read_input_tokens":100,"output_tokens":200}}}`+"\n", recentTS)
	if err := os.WriteFile(filepath.Join(claudeProj, "sess-1.jsonl"), []byte(claudeHist), 0o600); err != nil {
		t.Fatal(err)
	}

	return origAgySettings, origClaudeSettings
}

func appendSyntheticCLIEvent(t *testing.T, home, sessID string, step int, inTok, outTok int64) {
	t.Helper()
	p := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessID, ".system_generated", "logs", "transcript.jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(`{"step_index":%d,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"model":"gemini-4-neon-high","input_tokens":%d,"cache_read_tokens":0,"output_tokens":%d}`+"\n",
		step, time.Now().UTC().Add(2*time.Second).Format(time.RFC3339Nano), inTok, outTok)
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
}

func publishSignedRelease(t *testing.T, dir, ver, channel, tokPath, launcherPath string, priv ed25519.PrivateKey) {
	t.Helper()
	ext := ""
	archiveExt := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".exe"
		archiveExt = ".zip"
	}
	archiveName := fmt.Sprintf("tokshare_%s_%s_%s%s", ver, runtime.GOOS, runtime.GOARCH, archiveExt)
	archivePath := filepath.Join(dir, archiveName)

	files := map[string]string{
		"tokshare" + ext:          tokPath,
		"tokshare-launcher" + ext: launcherPath,
	}
	if runtime.GOOS == "windows" {
		writeZipArchive(t, archivePath, files)
	} else {
		writeTarGzArchive(t, archivePath, files)
	}
	b, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	m := ota.ReleaseManifest{
		SchemaVersion: ota.ManifestSchemaVersion,
		Version:       ver,
		Channel:       channel,
		PublishedAt:   time.Now().UTC().UnixMilli(),
		Artifacts: []ota.ReleaseArtifact{{
			OS:     runtime.GOOS,
			Arch:   runtime.GOARCH,
			File:   archiveName,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(b)),
		}},
	}
	raw, err := ota.SignManifest(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ota.ManifestFilename(channel)), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeZipArchive(t *testing.T, dst string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, src := range files {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTarGzArchive(t *testing.T, dst string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, src := range files {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(data))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func copyFileExec(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	time.Sleep(100 * time.Millisecond)
	_ = cmd.Process.Kill()
}

func waitCondition(t *testing.T, timeout time.Duration, fn func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", desc)
}

// --- 真实服务端 HTTP API 查询辅助 ---

type apiOverviewSummary struct {
	Events      int64 `json:"events"`
	TotalTokens int64 `json:"total_tokens"`
}

func apiCreateUser(t *testing.T, baseURL, name string) string {
	t.Helper()
	var resp struct {
		Key string `json:"key"`
	}
	apiDoJSON(t, http.MethodPost, baseURL+"/api/v1/users", "", map[string]string{"name": name}, &resp)
	return resp.Key
}

func apiCreatePool(t *testing.T, baseURL, ownerKey, name, nickname string) (id, key string) {
	t.Helper()
	var resp struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	apiDoJSON(t, http.MethodPost, baseURL+"/api/v1/pools", ownerKey, map[string]string{
		"name":     name,
		"nickname": nickname,
		"provider": "google",
	}, &resp)
	return resp.ID, resp.Key
}

func apiGetOverview(t *testing.T, baseURL, personalKey string) apiOverviewSummary {
	t.Helper()
	var resp struct {
		Summary apiOverviewSummary `json:"summary"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/me/overview", personalKey, nil, &resp)
	return resp.Summary
}

func apiGetPoolOverview(t *testing.T, baseURL, poolID, personalKey string) apiOverviewSummary {
	t.Helper()
	var resp struct {
		Summary apiOverviewSummary `json:"summary"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/pools/"+poolID+"/overview", personalKey, nil, &resp)
	return resp.Summary
}

func apiGetObservationCount(t *testing.T, baseURL, personalKey string) int {
	t.Helper()
	var resp struct {
		Observations []json.RawMessage `json:"observations"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/me/observations", personalKey, nil, &resp)
	return len(resp.Observations)
}

func apiGetSharesCount(t *testing.T, baseURL, personalKey string) int {
	t.Helper()
	var resp struct {
		Shares []json.RawMessage `json:"shares"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/me/shares?active_only=true", personalKey, nil, &resp)
	return len(resp.Shares)
}

func apiGetAssignmentsCount(t *testing.T, baseURL, personalKey string) int {
	t.Helper()
	var resp struct {
		Assignments []json.RawMessage `json:"assignments"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/me/assignments", personalKey, nil, &resp)
	return len(resp.Assignments)
}

func apiGetHostVersion(t *testing.T, baseURL, personalKey string) string {
	v, _ := apiGetHostVersionAndStatus(t, baseURL, personalKey)
	return v
}

func apiGetHostVersionAndStatus(t *testing.T, baseURL, personalKey string) (ver, status string) {
	t.Helper()
	var resp struct {
		Hosts []struct {
			AgentVersion string `json:"agent_version"`
			UpdateStatus string `json:"update_status"`
		} `json:"hosts"`
	}
	apiDoJSON(t, http.MethodGet, baseURL+"/api/v1/me/hosts", personalKey, nil, &resp)
	if len(resp.Hosts) == 0 {
		return "", ""
	}
	return resp.Hosts[0].AgentVersion, resp.Hosts[0].UpdateStatus
}

func apiDoJSON(t *testing.T, method, fullURL, bearer string, body any, out any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fullURL, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	u, _ := url.Parse(fullURL)
	req.Header.Set("Origin", u.Scheme+"://"+u.Host)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, fullURL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("%s %s -> HTTP %d: %s", method, fullURL, resp.StatusCode, string(b))
	}
	if out != nil && len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("decode %s: %v\n%s", fullURL, err, string(b))
		}
	}
}
