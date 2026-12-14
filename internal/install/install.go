package install

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/model"
	"tokshare/internal/ota"
)

// InstallOptions 配置一次完整安装（三种 --key/--pool 场景、交互勾选共享与最近 7 天确认）。
type InstallOptions struct {
	Layout          config.Layout
	HomeDir         string
	ServerURL       string
	PersonalKey     string
	PoolKey         string
	Nickname        string
	Channel         string // 可选 stable / beta
	Policy          string // 可选 auto / notify / off
	Interactive     bool
	In              io.Reader
	Out             io.Writer
	AccountSources  []collect.AccountSource
	ServerClient    ServerClient
	SkipBinaryCopy  bool
	SelfBin         string // 可选，默认 os.Executable()
	LauncherBin     string // 可选，默认与 SelfBin 同目录的 tokshare-launcher
	SkipAutostart   bool
	Autostart       AutostartConfig
	ClaudeConfigDir string
	OS              string
	Now             func() time.Time
}

// InstallResult 汇总安装结果，便于命令行展示与测试断言。
type InstallResult struct {
	PersonalKey     string
	CreatedPersonal bool
	JoinedPool      *PoolInfo
	SharedAccounts  []model.Account
	Assignments     []AssignmentRequest
	Integrations    []IntegrateResult
	HostID          string
}

// UninstallOptions 配置卸载行为。
type UninstallOptions struct {
	Layout        config.Layout
	HomeDir       string
	Purge         bool
	SkipAutostart bool
	Autostart     AutostartConfig
	Out           io.Writer
}

type UninstallResult struct {
	Restores []RestoreResult
	Purged   bool
}

// Install 执行完整安装流程：
// 1. 校验 --server 与三种 --key/--pool 组合
// 2. 创建个人空间（如需要）并加入拼车池（如指定 --pool）
// 3. 复制程序到 <TOKSHARE_HOME>/bin/
// 4. 写入 config.yaml（保留已有 host_id）
// 5. 接入第三方 statusLine 与 App 插件（先备份）
// 6. 注册用户级自启
// 7. 交互模式下勾选共享账号并确认“最近 7 天”；非交互模式绝不共享任何账号
func Install(ctx context.Context, opts InstallOptions) (*InstallResult, error) {
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.In == nil {
		opts.In = strings.NewReader("")
	}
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
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	serverURL, err := normalizeServerURL(opts.ServerURL)
	if err != nil {
		return nil, err
	}

	hasKey := strings.TrimSpace(opts.PersonalKey) != ""
	hasPool := strings.TrimSpace(opts.PoolKey) != ""
	if !hasKey && !hasPool {
		return nil, errors.New("必须提供 --key（个人 KEY）或 --pool（拼车 KEY）")
	}
	if hasPool && strings.TrimSpace(opts.Nickname) == "" {
		return nil, errors.New("使用 --pool 加入拼车池时必须提供 --name 昵称")
	}

	var personalKey, poolKey string
	if hasKey {
		personalKey, err = model.NormalizeKey(opts.PersonalKey)
		if err != nil {
			return nil, fmt.Errorf("--key 无效: %w", err)
		}
	}
	if hasPool {
		poolKey, err = model.NormalizeKey(opts.PoolKey)
		if err != nil {
			return nil, fmt.Errorf("--pool 无效: %w", err)
		}
	}

	srv := opts.ServerClient
	if srv == nil && hasPool {
		srv, err = NewHTTPServerClient(serverURL, nil)
		if err != nil {
			return nil, err
		}
	}

	res := &InstallResult{}

	// 场景 2 / 3：涉及 --pool 时与服务端建个人空间（若无 --key）并加入池。
	if hasPool {
		if !hasKey {
			newKey, err := srv.CreateUser(ctx)
			if err != nil {
				return nil, fmt.Errorf("自动创建个人空间失败: %w", err)
			}
			personalKey = newKey
			res.CreatedPersonal = true
			fmt.Fprintf(opts.Out, "\n已自动创建个人空间，个人 KEY: %s\n", model.FormatKey(personalKey))
			fmt.Fprintf(opts.Out, "请使用此个人 KEY 登录网页（%s）设置用户名和密码。\n\n", serverURL)
		}
		if kind, err := srv.Login(ctx, personalKey); err != nil {
			return nil, fmt.Errorf("使用个人 KEY 登录服务端失败: %w", err)
		} else if kind != "" && kind != "user" {
			return nil, fmt.Errorf("--key 不是个人 KEY（服务端识别为 %s）", kind)
		}
		poolInfo, err := srv.JoinPool(ctx, poolKey, strings.TrimSpace(opts.Nickname))
		if err != nil {
			return nil, fmt.Errorf("加入拼车池失败: %w", err)
		}
		res.JoinedPool = &poolInfo
		fmt.Fprintf(opts.Out, "已加入拼车池 %s（昵称: %s）\n", firstNonEmpty(poolInfo.Name, poolInfo.ID), strings.TrimSpace(opts.Nickname))
	} else if srv != nil {
		// 场景 1 若显式注入了 ServerClient，也可用于后续 7 天确认登录。
		_, _ = srv.Login(ctx, personalKey)
	}
	res.PersonalKey = personalKey

	// 安装二进制到 <TOKSHARE_HOME>/bin/（确保 hook 与自启路径固定）。
	tokBin := filepath.Join(opts.Layout.Bin(), ota.BinaryName("tokshare", opts.OS))
	launcherBin := filepath.Join(opts.Layout.Bin(), ota.BinaryName("tokshare-launcher", opts.OS))
	if !opts.SkipBinaryCopy {
		if err := installBinaries(opts, tokBin, launcherBin); err != nil {
			return nil, err
		}
	}

	// 读取或新建 config.yaml（重装沿用已有 host_id）。
	cfg, err := config.Load(opts.Layout.Config())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	upsertTarget(cfg, config.Target{Server: serverURL, Key: personalKey})
	if opts.Policy != "" {
		cfg.Update.Policy = opts.Policy
	}
	if opts.Channel != "" {
		cfg.Update.Channel = opts.Channel
	}
	if err := config.Save(opts.Layout.Config(), cfg); err != nil {
		return nil, err
	}
	res.HostID = cfg.HostID
	if hc, ok := srv.(*HTTPServerClient); ok {
		hc.HostID = cfg.HostID
		hc.Channel = cfg.Update.Channel
		if hc.PersonalKey == "" {
			hc.PersonalKey = personalKey
		}
	}

	// 接入第三方 statusLine 与 App 插件。
	integrations, err := IntegrateThirdParty(IntegrateOptions{
		Layout:          opts.Layout,
		HomeDir:         opts.HomeDir,
		TokshareBin:     tokBin,
		DataDir:         cfg.DataDir,
		ClaudeConfigDir: opts.ClaudeConfigDir,
		OS:              opts.OS,
	})
	if err != nil {
		return nil, fmt.Errorf("接入第三方配置失败: %w", err)
	}
	res.Integrations = integrations
	for _, it := range integrations {
		if it.Warning != "" {
			fmt.Fprintf(opts.Out, "警告：%s\n", it.Warning)
		} else if it.Action != "skipped_not_found" {
			fmt.Fprintf(opts.Out, "已接入 %s (%s)\n", it.Target, it.Path)
		}
	}

	// 注册三平台自启。
	if !opts.SkipAutostart {
		autoCfg := opts.Autostart
		if autoCfg.OS == "" {
			autoCfg.OS = opts.OS
		}
		if autoCfg.HomeDir == "" {
			autoCfg.HomeDir = opts.HomeDir
		}
		autoCfg.Layout = opts.Layout
		if autoCfg.LauncherBin == "" {
			autoCfg.LauncherBin = launcherBin
		}
		if err := InstallAutostart(ctx, autoCfg); err != nil {
			return nil, err
		}
		fmt.Fprintln(opts.Out, "已注册用户级自启服务")
	}

	fmt.Fprintf(opts.Out, "自动升级（OTA）默认策略为 %s（通道 %s），可随时用 `tokshare update --policy notify|off` 调整。\n", cfg.Update.Policy, cfg.Update.Channel)

	// 检测本机当前账号。
	detectedByClient, uniqueAccounts := detectAccounts(ctx, opts.AccountSources)

	reader := bufio.NewReader(opts.In)

	// 加入拼车池时的账号共享：非交互模式绝不共享。
	if res.JoinedPool != nil {
		if !opts.Interactive {
			fmt.Fprintln(opts.Out, "当前为非交互安装，未自动共享任何账号。请登录网页勾选要共享的账号。")
		} else if len(uniqueAccounts) == 0 {
			fmt.Fprintln(opts.Out, "暂未检测到本地已登录账号，后续可在网页勾选要共享的账号。")
		} else {
			selected, err := promptAccountShare(reader, opts.Out, uniqueAccounts)
			if err != nil {
				return res, err
			}
			for _, acct := range selected {
				if err := srv.ShareAccount(ctx, res.JoinedPool.ID, acct); err != nil {
					fmt.Fprintf(opts.Out, "警告：共享账号 %s 失败: %v\n", acct.Label, err)
					continue
				}
				res.SharedAccounts = append(res.SharedAccounts, acct)
				fmt.Fprintf(opts.Out, "已共享账号 %s 到拼车池\n", acct.Label)
			}
		}
	}

	// 交互模式下，对除 Antigravity CLI 外的客户端询问“最近 7 天是否一直用当前账号”。
	if opts.Interactive {
		assignments, err := promptRecent7Days(ctx, reader, opts.Out, cfg.HostID, cfg.Update.Channel, detectedByClient, srv, serverURL, personalKey, nowFn())
		if err != nil {
			return res, err
		}
		res.Assignments = assignments
		if len(assignments) > 0 {
			_ = saveInitialAssignments(opts.Layout, assignments)
		}
	}

	return res, nil
}

// Uninstall 停止并移除自启，还原第三方配置。默认保留 config.yaml 与 state.db；仅 --purge 删除全部数据。
func Uninstall(ctx context.Context, opts UninstallOptions) (*UninstallResult, error) {
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	res := &UninstallResult{}

	if !opts.SkipAutostart {
		autoCfg := opts.Autostart
		if autoCfg.HomeDir == "" && opts.HomeDir != "" {
			autoCfg.HomeDir = opts.HomeDir
		}
		autoCfg.Layout = opts.Layout
		if err := UninstallAutostart(ctx, autoCfg); err != nil {
			return nil, err
		}
		fmt.Fprintln(opts.Out, "已移除用户级自启服务")
	}

	restores, err := RestoreThirdParty(opts.Layout)
	if err != nil {
		return nil, err
	}
	res.Restores = restores
	for _, r := range restores {
		if r.Warning != "" {
			fmt.Fprintf(opts.Out, "警告：%s\n", r.Warning)
		} else {
			fmt.Fprintf(opts.Out, "已处理 %s: %s (%s)\n", r.Target, r.Action, r.Path)
		}
	}

	if opts.Purge {
		if err := purgeDirectory(opts.Layout.Root); err != nil {
			return res, fmt.Errorf("清理目录 %s 失败: %w", opts.Layout.Root, err)
		}
		res.Purged = true
		fmt.Fprintf(opts.Out, "已彻底清除 %s\n", opts.Layout.Root)
	} else {
		fmt.Fprintf(opts.Out, "已保留配置与本地状态库（%s）；如需彻底删除请使用 --purge。\n", opts.Layout.Root)
	}
	return res, nil
}

func installBinaries(opts InstallOptions, tokDst, launcherDst string) error {
	selfBin := opts.SelfBin
	if selfBin == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		selfBin = exe
	}
	if !samePath(selfBin, tokDst) {
		if err := ota.ReplaceBinary(selfBin, tokDst); err != nil {
			return fmt.Errorf("安装主程序到 %s 失败: %w", tokDst, err)
		}
	}
	launcherSrc := opts.LauncherBin
	if launcherSrc == "" {
		cand := filepath.Join(filepath.Dir(selfBin), ota.BinaryName("tokshare-launcher", opts.OS))
		if _, err := os.Stat(cand); err == nil {
			launcherSrc = cand
		}
	}
	if launcherSrc != "" && !samePath(launcherSrc, launcherDst) {
		if err := ota.ReplaceBinary(launcherSrc, launcherDst); err != nil {
			return fmt.Errorf("安装 launcher 到 %s 失败: %w", launcherDst, err)
		}
	}
	return nil
}

func detectAccounts(ctx context.Context, sources []collect.AccountSource) (map[model.Client]model.Account, []model.Account) {
	byClient := map[model.Client]model.Account{}
	seenKey := map[string]bool{}
	var unique []model.Account
	for _, src := range sources {
		if src == nil {
			continue
		}
		acct, err := src.Current(ctx)
		if err != nil || acct == nil || acct.Key == "" {
			continue
		}
		byClient[src.Client()] = *acct
		if !seenKey[acct.Key] {
			seenKey[acct.Key] = true
			unique = append(unique, *acct)
		}
	}
	return byClient, unique
}

func promptAccountShare(r *bufio.Reader, w io.Writer, accounts []model.Account) ([]model.Account, error) {
	fmt.Fprintln(w, "检测到以下本地账号（未勾选的默认不共享）：")
	for i, a := range accounts {
		fmt.Fprintf(w, "  [%d] %s (%s / %s)\n", i+1, a.Label, a.Provider, a.Kind)
	}
	fmt.Fprint(w, "请输入要共享到拼车池的编号（逗号分隔，输入 all 全选，直接回车跳过）: ")
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}
	if strings.EqualFold(line, "all") || strings.EqualFold(line, "a") {
		return append([]model.Account(nil), accounts...), nil
	}
	picked := map[int]bool{}
	var out []model.Account
	for _, tok := range strings.FieldsFunc(line, func(c rune) bool { return c == ',' || c == ' ' || c == '，' }) {
		idx, err := strconv.Atoi(tok)
		if err != nil || idx < 1 || idx > len(accounts) || picked[idx] {
			continue
		}
		picked[idx] = true
		out = append(out, accounts[idx-1])
	}
	return out, nil
}

func promptRecent7Days(ctx context.Context, r *bufio.Reader, w io.Writer, hostID, channel string, byClient map[model.Client]model.Account, srv ServerClient, serverURL, personalKey string, now time.Time) ([]AssignmentRequest, error) {
	// Antigravity CLI 可从日志确定历史账号，因此仅询问其余三个客户端。
	clients := []model.Client{model.ClientAntigravityApp, model.ClientCodex, model.ClientClaudeCode}
	var confirmed []AssignmentRequest
	toMS := now.UTC().UnixMilli()
	fromMS := now.UTC().Add(-7 * 24 * time.Hour).UnixMilli()

	for _, c := range clients {
		acct, ok := byClient[c]
		if !ok {
			continue
		}
		fmt.Fprintf(w, "最近 7 天 %s 是否一直使用当前账号 %s？确认后将把该时段历史标记为 manual [y/N]: ", c, acct.Label)
		line, err := r.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return confirmed, err
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			continue
		}
		req := AssignmentRequest{
			HostID:  hostID,
			Client:  c,
			From:    fromMS,
			To:      toMS,
			Account: acct,
		}
		if srv == nil && serverURL != "" && personalKey != "" {
			if hc, err := NewHTTPServerClient(serverURL, nil); err == nil {
				hc.HostID = hostID
				hc.Channel = channel
				if _, err := hc.Login(ctx, personalKey); err == nil {
					srv = hc
				}
			}
		}
		if srv != nil {
			if err := srv.AssignAccount(ctx, req); err != nil {
				fmt.Fprintf(w, "提示：提交 %s 最近 7 天归属失败（已保存在本地待补提）: %v\n", c, err)
			}
		}
		confirmed = append(confirmed, req)
	}
	return confirmed, nil
}

func saveInitialAssignments(layout config.Layout, items []AssignmentRequest) error {
	b, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return config.WriteFileAtomic(filepath.Join(layout.Install(), "initial_assignments.json"), b, 0o600)
}

func upsertTarget(cfg *config.Config, t config.Target) {
	for i := range cfg.Targets {
		if strings.EqualFold(strings.TrimRight(cfg.Targets[i].Server, "/"), strings.TrimRight(t.Server, "/")) {
			cfg.Targets[i].Key = t.Key
			cfg.Targets[i].Server = t.Server
			return
		}
	}
	cfg.Targets = append(cfg.Targets, t)
}

func normalizeServerURL(raw string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return "", errors.New("缺少 --server 地址")
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("--server 地址非法: %q", raw)
	}
	return s, nil
}

func samePath(a, b string) bool {
	pa, err1 := filepath.Abs(a)
	pb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(pa, pb)
	}
	return pa == pb
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func canonicalPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	p = strings.TrimPrefix(p, `\\?\`)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func isPathWithinDir(target, dir string) bool {
	t := canonicalPath(target)
	d := canonicalPath(dir)
	if t == "" || d == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		tl := strings.ToLower(t)
		dl := strings.ToLower(d)
		if tl == dl {
			return true
		}
		if !strings.HasSuffix(dl, `\`) {
			dl += `\`
		}
		return strings.HasPrefix(tl, dl)
	}
	if t == d {
		return true
	}
	if !strings.HasSuffix(d, string(filepath.Separator)) {
		d += string(filepath.Separator)
	}
	return strings.HasPrefix(t, d)
}
