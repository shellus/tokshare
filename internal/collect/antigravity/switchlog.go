package antigravity

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

// glog 行头示例：I1124 14:50:51.220404      64 server_oauth.go:221] applyAuthResult: email=user@example.com, authMethod=consumer, quotaProject=
var (
	reFileDate   = regexp.MustCompile(`(\d{4})(\d{2})(\d{2})_`)
	reGlogHeader = regexp.MustCompile(`^[IWEF](\d{2})(\d{2}) (\d{2}):(\d{2}):(\d{2})\.(\d+)`)
	reAuthEmail  = regexp.MustCompile(`applyAuthResult:[^\r\n]*?\bemail=([^\s,]+)`)
	reEmptyEmail = regexp.MustCompile(`applyAuthResult:[^\r\n]*?\bemail=(?:,|\s|$)`)
)

// CLISwitchLog 从 Antigravity CLI 的 log/*.log 解析 applyAuthResult 切换记录。
type CLISwitchLog struct {
	root string
	loc  *time.Location // 默认 time.Local，测试可注入固定时区
}

// NewCLISwitchLog 构造 Antigravity CLI 切换日志读取器；root 为空时使用默认目录。
func NewCLISwitchLog(root string) *CLISwitchLog {
	return &CLISwitchLog{root: root, loc: time.Local}
}

func (l *CLISwitchLog) Client() model.Client { return model.ClientAntigravityCLI }

func (l *CLISwitchLog) resolveRoot() (string, error) {
	if l.root != "" {
		return l.root, nil
	}
	return DefaultCLIDir()
}

// Switches 返回自 since（UTC 毫秒，含）以来的账号切换事件，按时间升序排列并折叠相邻同账号记录。
func (l *CLISwitchLog) Switches(ctx context.Context, since int64) ([]collect.AccountSwitch, error) {
	root, err := l.resolveRoot()
	if err != nil {
		return nil, err
	}
	logDir := filepath.Join(root, "log")
	entries, err := os.ReadDir(logDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	loc := l.loc
	if loc == nil {
		loc = time.Local
	}

	var all []collect.AccountSwitch
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".log") {
			continue
		}
		p := filepath.Join(logDir, e.Name())
		fi, err := e.Info()
		if err != nil {
			continue
		}
		baseYear, baseMonth := inferFileYearMonth(e.Name(), fi.ModTime().In(loc))
		recs, err := parseLogFile(ctx, p, baseYear, baseMonth, loc)
		if err != nil {
			continue
		}
		all = append(all, recs...)
	}

	sort.Slice(all, func(i, j int) bool { return all[i].At < all[j].At })

	// 折叠连续相同账号，保留状态变化点与 since 之后的首条记录
	var out []collect.AccountSwitch
	var lastKey string
	var hasLast bool
	for _, sw := range all {
		if sw.At < since {
			continue
		}
		key := ""
		if sw.Account != nil {
			key = sw.Account.Key
		}
		if hasLast && key == lastKey {
			continue
		}
		out = append(out, sw)
		lastKey = key
		hasLast = true
	}
	return out, nil
}

func inferFileYearMonth(name string, mod time.Time) (int, time.Month) {
	if m := reFileDate.FindStringSubmatch(name); len(m) == 4 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if y >= 2000 && mo >= 1 && mo <= 12 {
			return y, time.Month(mo)
		}
	}
	return mod.Year(), mod.Month()
}

func parseLogFile(ctx context.Context, path string, baseYear int, baseMonth time.Month, loc *time.Location) ([]collect.AccountSwitch, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []collect.AccountSwitch
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		line := sc.Text()
		if !strings.Contains(line, "applyAuthResult:") {
			continue
		}
		ts, ok := parseGlogTime(line, baseYear, baseMonth, loc)
		if !ok {
			continue
		}
		if m := reAuthEmail.FindStringSubmatch(line); len(m) == 2 {
			email := strings.TrimSpace(m[1])
			if email != "" && strings.Contains(email, "@") {
				acc := model.LoginAccount(model.ProviderGoogle, email, "")
				out = append(out, collect.AccountSwitch{At: ts, Account: &acc})
			}
		} else if reEmptyEmail.MatchString(line) {
			out = append(out, collect.AccountSwitch{At: ts, Account: nil})
		}
	}
	return out, sc.Err()
}

func parseGlogTime(line string, baseYear int, baseMonth time.Month, loc *time.Location) (int64, bool) {
	m := reGlogHeader.FindStringSubmatch(line)
	if len(m) != 7 {
		return 0, false
	}
	mo, _ := strconv.Atoi(m[1])
	day, _ := strconv.Atoi(m[2])
	hr, _ := strconv.Atoi(m[3])
	min, _ := strconv.Atoi(m[4])
	sec, _ := strconv.Atoi(m[5])
	frac := m[6]
	for len(frac) < 9 {
		frac += "0"
	}
	if len(frac) > 9 {
		frac = frac[:9]
	}
	nsec, _ := strconv.Atoi(frac)

	year := baseYear
	if baseMonth == time.December && time.Month(mo) == time.January {
		year++
	} else if baseMonth == time.January && time.Month(mo) == time.December {
		year--
	}
	t := time.Date(year, time.Month(mo), day, hr, min, sec, nsec, loc)
	return t.UTC().UnixMilli(), true
}

// CLIAccountSource 通过只读 CLI 日志中最近一次 applyAuthResult 推断当前账号（不读任何凭据文件）。
type CLIAccountSource struct {
	sw *CLISwitchLog
}

// NewCLIAccountSource 构造 Antigravity CLI 账号来源。
func NewCLIAccountSource(root string) *CLIAccountSource {
	return &CLIAccountSource{sw: NewCLISwitchLog(root)}
}

func (s *CLIAccountSource) Client() model.Client { return model.ClientAntigravityCLI }

func (s *CLIAccountSource) Current(ctx context.Context) (*model.Account, error) {
	sws, err := s.sw.Switches(ctx, 0)
	if err != nil || len(sws) == 0 {
		return nil, err
	}
	last := sws[len(sws)-1]
	if last.Account == nil {
		return nil, nil
	}
	acc := *last.Account
	return &acc, nil
}

// AppAccountSource 是 Antigravity App 的账号来源占位实现。
// 遵循不读取 Antigravity 凭据/内存/CSRF 的硬约束，App 账号由插件观测或归属规则提供。
type AppAccountSource struct {
	root string
}

// NewAppAccountSource 构造 Antigravity App 账号来源。
func NewAppAccountSource(root string) *AppAccountSource {
	return &AppAccountSource{root: root}
}

func (s *AppAccountSource) Client() model.Client { return model.ClientAntigravityApp }

func (s *AppAccountSource) Current(ctx context.Context) (*model.Account, error) {
	return nil, nil
}
