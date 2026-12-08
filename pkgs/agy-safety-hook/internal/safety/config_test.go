package safety

import (
	"os"
	"path/filepath"
	"testing"
)

func loadFrom(t *testing.T, body string) Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGY_SAFETY_HOOK_CONFIG", path)
	return LoadConfig()
}

// Antigravity への ask の返し方は、設定が無い・省略・壊れているときも deny (確認を求める拒否) にする。
func TestAskDecisionDefaultsToDeny(t *testing.T) {
	for name, body := range map[string]string{
		"missing file":  "",
		"omitted":       `{"judge":{"backend":"disabled","on_error":"ask","timeout_seconds":5}}`,
		"invalid value": `{"antigravity":{"ask_decision":"allow"}}`,
	} {
		cfg := loadFrom(t, body)
		if cfg.Antigravity.AskDecision != AskAsDeny {
			t.Errorf("%s: ask_decision = %q, want deny (load error %q)", name, cfg.Antigravity.AskDecision, cfg.LoadError)
		}
	}
	if cfg := loadFrom(t, `{"antigravity":{"ask_decision":"allow"}}`); cfg.LoadError == "" {
		t.Error("an unknown ask_decision must be reported as a config error")
	}
	if cfg := loadFrom(t, `{"antigravity":{"ask_decision":"force_ask"}}`); cfg.Antigravity.AskDecision != AskAsForceAsk || cfg.LoadError != "" {
		t.Errorf("force_ask: %+v %q", cfg.Antigravity, cfg.LoadError)
	}
}
