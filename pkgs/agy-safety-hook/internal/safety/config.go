package safety

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// JudgeConfig は context_review の判定役の設定。
type JudgeConfig struct {
	// Backend は claude-cli | openai-http | disabled。
	Backend        string `json:"backend"`
	Model          string `json:"model"`
	ClaudeBin      string `json:"claude_bin"`
	Endpoint       string `json:"endpoint"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	// OnError は判定役が失敗したときの判定 (ask | deny)。
	OnError string `json:"on_error"`
	// APIKeyEnv は openai-http で Bearer トークンを読む環境変数名。空なら送らない。
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// ChatTemplateKwargs は openai-http の要求にそのまま入れる (思考の切り替えなど)。
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

// CacheConfig は判定の再利用の設定。
type CacheConfig struct {
	Enabled    bool   `json:"enabled"`
	TTLSeconds int    `json:"ttl_seconds"`
	Dir        string `json:"dir"`
	// CacheableCategories は承認済みの判定を再利用してよい分類。
	// 取り返しのつかない分類は、ここに明示しない限り再利用しない。
	CacheableCategories []RiskCategory `json:"cacheable_categories"`
}

// LogConfig は判定記録の設定。
type LogConfig struct {
	Path     string `json:"path"`
	MaxBytes int64  `json:"max_bytes"`
}

// AntigravityConfig は Antigravity への応答の設定。
type AntigravityConfig struct {
	// AskDecision は判定 ask の返し方 (deny | force_ask)。
	AskDecision AskDecision `json:"ask_decision"`
}

// Config はフック全体の設定。
type Config struct {
	Enabled        bool              `json:"enabled"`
	PolicyVersion  string            `json:"policy_version"`
	Judge          JudgeConfig       `json:"judge"`
	Cache          CacheConfig       `json:"cache"`
	Log            LogConfig         `json:"log"`
	ProtectedPaths []string          `json:"protected_paths"`
	Antigravity    AntigravityConfig `json:"antigravity"`

	// 以下は読み込み時に決まる値で、設定ファイルには書かない。
	SourcePath string `json:"-"`
	LoadError  string `json:"-"`
}

// DefaultCacheableCategories は既定で再利用を認める分類。uncommitted_work_loss は指定しても再利用しない。
var DefaultCacheableCategories = []RiskCategory{ManagementAccessLoss, OutOfScopeRemoteDestructive}

// DefaultConfig は設定ファイルが無いときの安全側の既定値。
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		PolicyVersion: "1",
		Judge: JudgeConfig{
			Backend:        "claude-cli",
			Model:          "sonnet",
			ClaudeBin:      "claude",
			Endpoint:       "http://127.0.0.1:8179/v1/chat/completions",
			TimeoutSeconds: 75,
			OnError:        "ask",
		},
		Cache: CacheConfig{
			Enabled:             true,
			TTLSeconds:          3600,
			CacheableCategories: append([]RiskCategory(nil), DefaultCacheableCategories...),
		},
		Log:         LogConfig{MaxBytes: 5 << 20},
		Antigravity: AntigravityConfig{AskDecision: AskAsDeny},
	}
}

// ConfigPath は読む設定ファイルの場所。
func ConfigPath() string {
	if p := os.Getenv("AGY_SAFETY_HOOK_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "agy-safety-hook", "config.json")
}

func xdgDir(env, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}

// StateDir はキャッシュと記録の既定の置き場所。
func StateDir() string {
	return filepath.Join(xdgDir("XDG_STATE_HOME", filepath.Join(".local", "state")), "agy-safety-hook")
}

// LoadConfig は設定を読む。ファイルが無ければ既定値を返す。壊れた設定は既定値で動かし、
// LoadError に理由を残す (fast path を止めないため)。判定役の失敗時は必ず ask 以上にする。
func LoadConfig() Config {
	path := ConfigPath()
	cfg := DefaultConfig()
	cfg.SourcePath = path
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			cfg.LoadError = err.Error()
		}
		return cfg.finish()
	}
	loaded := DefaultConfig()
	if err := json.Unmarshal(data, &loaded); err != nil {
		cfg.LoadError = fmt.Sprintf("parse %s: %v", path, err)
		return cfg.finish()
	}
	if err := loaded.validate(); err != nil {
		cfg.LoadError = fmt.Sprintf("invalid %s: %v", path, err)
		return cfg.finish()
	}
	loaded.SourcePath = path
	return loaded.finish()
}

func (c Config) validate() error {
	switch c.Judge.Backend {
	case "claude-cli", "openai-http", "disabled":
	default:
		return fmt.Errorf("judge.backend %q is not one of claude-cli, openai-http, disabled", c.Judge.Backend)
	}
	switch c.Judge.OnError {
	case "ask", "deny":
	default:
		return fmt.Errorf("judge.on_error %q is not one of ask, deny", c.Judge.OnError)
	}
	switch c.Antigravity.AskDecision {
	case AskAsDeny, AskAsForceAsk:
	default:
		return fmt.Errorf("antigravity.ask_decision %q is not one of deny, force_ask", c.Antigravity.AskDecision)
	}
	if c.Judge.TimeoutSeconds <= 0 {
		return fmt.Errorf("judge.timeout_seconds must be positive")
	}
	if c.PolicyVersion == "" {
		return fmt.Errorf("policy_version must not be empty")
	}
	known := map[RiskCategory]bool{}
	for _, k := range AllCategories {
		known[k] = true
	}
	for _, k := range c.Cache.CacheableCategories {
		if !known[k] {
			return fmt.Errorf("cache.cacheable_categories has unknown category %q", k)
		}
	}
	return nil
}

func (c Config) finish() Config {
	if c.Cache.Dir == "" {
		c.Cache.Dir = filepath.Join(StateDir(), "cache")
	}
	if c.Log.Path == "" {
		c.Log.Path = filepath.Join(StateDir(), "events.jsonl")
	}
	if c.Log.MaxBytes <= 0 {
		c.Log.MaxBytes = 5 << 20
	}
	c.Cache.Dir = expandHome(c.Cache.Dir)
	c.Log.Path = expandHome(c.Log.Path)
	return c
}

// OnErrorDecision は判定役の失敗時の判定。
func (c Config) OnErrorDecision() Decision {
	if c.Judge.OnError == "deny" {
		return Deny
	}
	return Ask
}

func expandHome(p string) string {
	if p == "~" || len(p) > 1 && p[:2] == "~/" {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}
