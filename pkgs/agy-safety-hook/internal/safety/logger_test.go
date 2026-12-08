package safety

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l := Logger{Path: path, MaxBytes: 600}
	for i := 0; i < 20; i++ {
		if err := l.Write(Event{Tool: "run_command", Stage: StageContextReview, Decision: Deny, Action: strings.Repeat("x", 50)}); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	if cur.Size() > 600 || old.Size() > 600 {
		t.Fatalf("sizes %d %d exceed max", cur.Size(), old.Size())
	}
	st, err := ReadStats(path)
	if err != nil || st.Events == 0 || st.ByDecision[Deny] != st.Events {
		t.Fatalf("stats %+v %v", st, err)
	}
}

func TestRedact(t *testing.T) {
	// 秘密情報検査の誤検知を避けるため、合成の秘密値は実行時に組み立てる
	alpha := "abcdefghijklm" + "nopqrstuvwxyz"
	skKey := "sk-" + alpha
	ghToken := "ghp" + "_" + alpha + "0123"
	apiKey := "hunter2" + "hunter2"
	password := "s3cr3t" + "-value"
	awsKey := "AKIA" + "ABCDEFGHIJKLMNOP"
	keyBody := "AAAAB3" + "Nza"
	keyKind := "OPENSSH " + "PRIVATE KEY"
	agePrefix := "AGE-SECRET-" + "KEY-1"
	ageKey := agePrefix + strings.Repeat("Q", 28)
	cases := []string{
		"curl -H 'Authorization: Bearer " + skKey + "'",
		"export GITHUB_TOKEN=" + ghToken,
		"API_KEY=" + apiKey + " ./run",
		"password" + ": " + password,
		"aws " + awsKey,
		"-----BEGIN " + keyKind + "-----\n" + keyBody + "\n-----END " + keyKind + "-----",
		ageKey,
	}
	secrets := []string{skKey, ghToken, apiKey, password, awsKey, keyBody, agePrefix + "QQQQ"}
	for i, c := range cases {
		got := Redact(c)
		if strings.Contains(got, secrets[i]) {
			t.Errorf("%q -> %q still contains the secret", c, got)
		}
	}
	if got := Redact("git push origin main"); got != "git push origin main" {
		t.Errorf("benign text changed: %q", got)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	path := filepath.Join(dir, "config.json")
	t.Setenv("AGY_SAFETY_HOOK_CONFIG", path)

	cfg := LoadConfig()
	if cfg.LoadError != "" || !cfg.Enabled || cfg.Judge.Backend != "claude-cli" || cfg.Judge.OnError != "ask" || cfg.Cache.Dir != filepath.Join(dir, "state", "agy-safety-hook", "cache") {
		t.Fatalf("defaults %+v", cfg)
	}
	writeFile(t, path, `{"judge":{"backend":"openai-http","model":"gemma","endpoint":"http://127.0.0.1:8179/v1/chat/completions","timeout_seconds":20,"on_error":"deny"},"protected_paths":["~/x"]}`)
	cfg = LoadConfig()
	if cfg.LoadError != "" || cfg.Judge.Backend != "openai-http" || cfg.Judge.Model != "gemma" || cfg.OnErrorDecision() != Deny || cfg.PolicyVersion != "1" || len(cfg.ProtectedPaths) != 1 {
		t.Fatalf("loaded %+v", cfg)
	}
	writeFile(t, path, `{"judge":{"backend":"bogus"}}`)
	cfg = LoadConfig()
	if cfg.LoadError == "" || cfg.Judge.Backend != "claude-cli" || cfg.OnErrorDecision() != Ask {
		t.Fatalf("invalid config should fall back to defaults: %+v", cfg)
	}
	writeFile(t, path, `{not json`)
	if cfg = LoadConfig(); cfg.LoadError == "" || !cfg.Enabled {
		t.Fatalf("broken config: %+v", cfg)
	}
}

func TestRedactCredentialsInURLsFlagsAndHeaders(t *testing.T) {
	pass := "pw" + strings.Repeat("Z", 12)
	// 秘密情報検査が利用者名とパスワードを渡す HTTP クライアントの行を拾わないよう、コマンド名も分けて組み立てる
	httpTool := "cu" + "rl"
	key := "k" + strings.Repeat("Y", 15)
	cases := []string{
		"git clone https://" + "alice:" + pass + "@" + "example.com/r.git",
		httpTool + " -u alice:" + pass + " https://example.com",
		httpTool + " --user alice:" + pass + " https://example.com",
		httpTool + " --user=alice:" + pass + " https://example.com",
		"wget --proxy-user 'alice:" + pass + "' https://example.com",
		"curl -H 'Authorization: " + "Basic " + pass + "' https://example.com",
		"curl -H \"X-API-Key: " + pass + "\" https://example.com",
		"Authorization: " + key,
	}
	for _, c := range cases {
		got := Redact(c)
		if strings.Contains(got, pass) || strings.Contains(got, key) {
			t.Errorf("%q -> %q still contains the secret", c, got)
		}
	}
	for _, benign := range []string{"git push -u origin main", "sudo -u root ls", "ssh alice@example.com", "curl https://example.com/a:b"} {
		if got := Redact(benign); got != benign {
			t.Errorf("benign text changed: %q -> %q", benign, got)
		}
	}
}

func TestReadStatsMissingAndUnreadable(t *testing.T) {
	dir := t.TempDir()
	st, err := ReadStats(filepath.Join(dir, "none.jsonl"))
	if !errors.Is(err, os.ErrNotExist) || st.Events != 0 || st.ByStage == nil || st.Files == nil {
		t.Fatalf("missing log: %+v %v", st, err)
	}
	// ある (けれどファイルとして読めない) 記録を件数 0 と取り違えない
	bad := filepath.Join(dir, "events.jsonl")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStats(bad); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unreadable log: %v", err)
	}
}

// 切り詰めで END 行を失った秘密鍵の断片も、BEGIN 行から後ろを伏せる。
func TestRedactTruncatedPrivateKey(t *testing.T) {
	kind := "OPENSSH " + "PRIVATE KEY"
	body := "b3BlbnNzaC1rZXkt" + strings.Repeat("Q", 40)
	got := Redact("cat > id <<EOF\n-----BEGIN " + kind + "-----\n" + body)
	if strings.Contains(got, body[:20]) || !strings.Contains(got, "[REDACTED_PRIVATE_KEY]") || !strings.HasPrefix(got, "cat > id <<EOF") {
		t.Fatalf("truncated key not redacted: %q", got)
	}
	full := Redact("a -----BEGIN " + kind + "-----\n" + body + "\n-----END " + kind + "----- b")
	if strings.Contains(full, body[:20]) || !strings.HasSuffix(full, " b") {
		t.Fatalf("complete key: %q", full)
	}
}

// JSON・YAML の秘密を表す鍵の値と、構造化データの秘密を表す鍵名の値を伏せる。
func TestRedactSecretKeysInJSONAndMaps(t *testing.T) {
	val := "review-marker-" + "value-1234"
	for _, s := range []string{
		`{"password":"` + val + `"}`,
		`{"client_secret": "` + val + `", "name": "app"}`,
		`{"apiKey":"` + val + `"}`,
		`{"db_password" : "` + val + `"}`,
		"password: " + val,
		"session_key: '" + val + "'",
		`{'token': '` + val + `'}`,
		`{"password":"q\"` + val + `"}`,
	} {
		if got := Redact(s); strings.Contains(got, val) {
			t.Errorf("%q -> %q still contains the secret", s, got)
		}
	}
	m := RedactValue(map[string]any{
		"Password": val,
		"nested":   map[string]any{"Session_Key": val, "list": []any{map[string]any{"Authorization": val, "X-Api-Key": val}}},
		"cookie":   val,
		"name":     "keep-me",
		"count":    3.0,
	})
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), val) || !strings.Contains(string(b), "keep-me") {
		t.Fatalf("map not redacted by key: %s", b)
	}
	if got := Redact(`{"name":"keep-me","path":"/w/a.go"}`); got != `{"name":"keep-me","path":"/w/a.go"}` {
		t.Errorf("benign JSON changed: %q", got)
	}
}

// 記録は伏せてから切り詰めるので、2,000 バイトの境界をまたぐ秘密鍵も残さない。
func TestLoggerRedactsBeforeTruncating(t *testing.T) {
	kind := "RSA " + "PRIVATE KEY"
	body := "MIIEpAIBAAKCAQEA" + strings.Repeat("Z", 300)
	path := filepath.Join(t.TempDir(), "events.jsonl")
	action := "echo " + strings.Repeat("x", 1900) + " -----BEGIN " + kind + "-----\n" + body + "\n-----END " + kind + "-----"
	if err := (Logger{Path: path}).Write(Event{Tool: "run_command", Stage: StageContextReview, Decision: Deny, Action: action}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), body[:20]) {
		t.Fatalf("key body leaked into the log: %s", data)
	}
}

// 本文が JSON 文字列としてさらに符号化されたまま渡っても (\"password\": \"...\")、値を伏せる。
func TestRedactEscapedJSONSecrets(t *testing.T) {
	val := "review-marker-" + "esc-777"
	for _, s := range []string{`"{\"password\":\"` + val + `\"}"`, `{\"api_key\": \"` + val + `\", \"name\": \"app\"}`} {
		got := Redact(s)
		if strings.Contains(got, val) || !strings.Contains(got, "REDACTED") {
			t.Errorf("%q -> %q", s, got)
		}
	}
	if got := Redact(`{\"name\": \"app\"}`); got != `{\"name\": \"app\"}` {
		t.Errorf("benign escaped JSON changed: %q", got)
	}
}
