package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"tokshare/internal/hook"
	"tokshare/internal/model"
)

// AccountSource 从 Claude Code 的 settings.json（API env）与 .claude.json（oauthAccount）识别当前账号。
type AccountSource struct {
	root string
}

// NewAccountSource 构造 Claude Code 账号来源；root 为空时使用默认目录。
func NewAccountSource(root string) *AccountSource {
	return &AccountSource{root: root}
}

func (s *AccountSource) Client() model.Client { return model.ClientClaudeCode }

type settingsJSON struct {
	Env map[string]string `json:"env"`
}

type claudeStateJSON struct {
	OAuthAccount *struct {
		EmailAddress              string `json:"emailAddress"`
		OrganizationUUID          string `json:"organizationUuid"`
		OrganizationRateLimitTier string `json:"organizationRateLimitTier"`
	} `json:"oauthAccount"`
}

// Current 优先识别 settings.json 中配置的 API 环境变量，其次读取 .claude.json 的 oauthAccount。
// 终端会话级临时环境变量由 statusLine hook 在会话内就地计算，不在后台 agent 可见范围内。
func (s *AccountSource) Current(ctx context.Context) (*model.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := s.root
	if root == "" {
		var err error
		root, err = DefaultDir()
		if err != nil {
			return nil, err
		}
	}

	// 1. settings.json 的 env（若显式设置了 ANTHROPIC_* API 凭据/端点，优先于 OAuth）
	if raw, err := os.ReadFile(filepath.Join(root, "settings.json")); err == nil {
		var cfg settingsJSON
		if json.Unmarshal(raw, &cfg) == nil && len(cfg.Env) > 0 {
			if acc := hook.ClaudeAPIAccountFromEnv(func(k string) string { return cfg.Env[k] }); acc != nil {
				return acc, nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// 2. .claude.json 的 oauthAccount：
	// 自定义 CLAUDE_CONFIG_DIR 时位于 <root>/.claude.json；默认 ~/.claude 时实际位于 ~/.claude.json。
	candidates := []string{filepath.Join(root, ".claude.json")}
	if strings.EqualFold(filepath.Base(root), ".claude") {
		candidates = append(candidates, filepath.Join(filepath.Dir(root), ".claude.json"))
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		var st claudeStateJSON
		if json.Unmarshal(raw, &st) == nil && st.OAuthAccount != nil {
			email := strings.TrimSpace(st.OAuthAccount.EmailAddress)
			if email != "" {
				acc := model.LoginAccount(model.ProviderAnthropic, email, strings.TrimSpace(st.OAuthAccount.OrganizationUUID))
				acc.PlanTier = strings.TrimSpace(st.OAuthAccount.OrganizationRateLimitTier)
				return &acc, nil
			}
		}
	}
	return nil, nil
}
