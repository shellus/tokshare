package codex

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"tokshare/internal/model"
)

const defaultOpenAIBaseURL = "https://api.openai.com/v1"

// AccountSource 从 Codex 的 auth.json（内存解码 ID token 声明）与 config.toml 识别当前账号。
type AccountSource struct {
	root string
}

// NewAccountSource 构造 Codex 账号来源；root 为空时使用默认目录。
func NewAccountSource(root string) *AccountSource {
	return &AccountSource{root: root}
}

func (s *AccountSource) Client() model.Client { return model.ClientCodex }

type authJSON struct {
	OpenAIAPIKey string `json:"OPENAI_API_KEY"`
	AuthMode     string `json:"auth_mode"`
	Tokens       *struct {
		AccountID string `json:"account_id"`
		IDToken   string `json:"id_token"`
	} `json:"tokens"`
}

type idTokenClaims struct {
	Email string `json:"email"`
	Auth  *struct {
		ChatGPTAccountID string `json:"chatgpt_account_id"`
		ChatGPTPlanType  string `json:"chatgpt_plan_type"`
	} `json:"https://api.openai.com/auth"`
}

// Current 只读解析 auth.json 与 config.toml，仅在内存提取脱敏账号，绝不保留或输出凭据。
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

	cfg := parseConfigTOML(filepath.Join(root, "config.toml"))

	// 若 config.toml 明确指向自定义 model_provider 且带 base_url，先备好 API base_url
	customBase := ""
	if cfg != nil && cfg.ModelProvider != "" && !strings.EqualFold(cfg.ModelProvider, "openai") {
		if p, ok := cfg.Providers[cfg.ModelProvider]; ok {
			customBase = model.NormalizeBaseURL(p.BaseURL)
		}
	}

	raw, err := os.ReadFile(filepath.Join(root, "auth.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(raw) > 0 {
		var a authJSON
		if json.Unmarshal(raw, &a) == nil {
			// 登录模式：内存解码 id_token JWT payload
			if a.Tokens != nil && a.Tokens.IDToken != "" && !strings.EqualFold(a.AuthMode, "apikey") && customBase == "" {
				if claims, ok := decodeJWTClaims(a.Tokens.IDToken); ok && strings.TrimSpace(claims.Email) != "" {
					wsID := strings.TrimSpace(a.Tokens.AccountID)
					planTier := ""
					if claims.Auth != nil {
						if strings.TrimSpace(claims.Auth.ChatGPTAccountID) != "" {
							wsID = strings.TrimSpace(claims.Auth.ChatGPTAccountID)
						}
						planTier = strings.TrimSpace(claims.Auth.ChatGPTPlanType)
					}
					acc := model.LoginAccount(model.ProviderOpenAI, claims.Email, wsID)
					acc.PlanTier = planTier
					return &acc, nil
				}
			}
			// API KEY 模式
			if apiKey := strings.TrimSpace(a.OpenAIAPIKey); apiKey != "" {
				base := customBase
				if base == "" {
					base = defaultOpenAIBaseURL
				}
				acc := model.APIAccount(model.ProviderOpenAI, base, apiKey)
				return &acc, nil
			}
		}
	}

	// KEY 仅在环境变量时，自定义 provider 只返回 base_url 构成的 API 账号
	if customBase != "" {
		acc := model.APIAccount(model.ProviderOpenAI, customBase, "")
		return &acc, nil
	}
	return nil, nil
}

func decodeJWTClaims(tok string) (idTokenClaims, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[1] == "" {
		return idTokenClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return idTokenClaims{}, false
		}
	}
	var c idTokenClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return idTokenClaims{}, false
	}
	return c, true
}

type codexConfig struct {
	ModelProvider string
	Providers     map[string]providerConfig
}

type providerConfig struct {
	BaseURL string
	EnvKey  string
}

// parseConfigTOML 是轻量级只读解析器，仅提取顶层 model_provider 与 [model_providers.<name>] 的 base_url/env_key。
func parseConfigTOML(path string) *codexConfig {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	cfg := &codexConfig{Providers: make(map[string]providerConfig)}
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(stripTOMLComment(sc.Text()))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		k, v, ok := splitTOMLKV(line)
		if !ok {
			continue
		}
		if section == "" {
			if k == "model_provider" {
				cfg.ModelProvider = v
			}
			continue
		}
		if name, ok := parseProviderSection(section); ok {
			p := cfg.Providers[name]
			switch k {
			case "base_url":
				p.BaseURL = v
			case "env_key":
				p.EnvKey = v
			}
			cfg.Providers[name] = p
		}
	}
	return cfg
}

func parseProviderSection(sec string) (string, bool) {
	const prefix = "model_providers."
	if !strings.HasPrefix(sec, prefix) {
		return "", false
	}
	rest := strings.TrimSpace(sec[len(prefix):])
	if rest == "" || strings.Contains(rest, ".") {
		return "", false
	}
	return unquoteTOML(rest), true
}

func stripTOMLComment(line string) string {
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble && ch == '\\' {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}

func splitTOMLKV(line string) (string, string, bool) {
	idx := strings.IndexByte(line, '=')
	if idx <= 0 {
		return "", "", false
	}
	k := strings.TrimSpace(line[:idx])
	v := unquoteTOML(strings.TrimSpace(line[idx+1:]))
	return k, v, true
}

func unquoteTOML(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var out string
		if err := json.Unmarshal([]byte(s), &out); err == nil {
			return out
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}
