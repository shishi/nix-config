package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shishi/nix-config/pkgs/agy-safety-hook/internal/safety"
)

func TestParseRunCommand(t *testing.T) {
	in := `{"artifactDirectoryPath":"/home/a/.gemini/antigravity-cli/brain/c1","conversationId":"c2","rootConversationId":"c1",
"cwd":"/w","hookEventName":"PreToolUse","lastUserInput":"do it","modelName":"m","stepIdx":3,
"toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"\"git status\"","Cwd":"sub","WaitMsBeforeAsync":"5000"}},
"transcriptPath":"/t.jsonl","workspacePaths":["/w","file:///other"]}`
	r, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	req := r.Action
	if req.ToolName != "run_command" || req.CommandLine != "git status" || req.Cwd != "/w/sub" || req.ConversationID != "c1/c2" ||
		r.TranscriptPath != "/t.jsonl" || r.LastUserInput != "do it" || req.ArtifactDir == "" || len(req.WorkspacePaths) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestParseFileTool(t *testing.T) {
	r, err := Parse([]byte(`{"conversationId":"c","cwd":"/w","toolCall":{"name":"write_file","args":{"Path":"/w/a.go","Content":"x"}}}`))
	req := r.Action
	if err != nil || req.CommandLine != "" || len(req.Paths) != 1 || req.Paths[0] != "/w/a.go" || req.ConversationID != "c" {
		t.Fatalf("%+v %v", req, err)
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{``, `{`, `{"toolCall":{}}`, `{"toolCall":{"name":"x","args":[1]}}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestRender(t *testing.T) {
	ask := safety.Verdict{Decision: safety.Ask, Stage: safety.StageContextReview, Reason: "unclear intent", RiskCategories: []safety.RiskCategory{safety.BroadDataLoss}}
	failAsk := safety.Verdict{Decision: safety.Ask, Stage: safety.StageFailSafe, Reason: "judge unavailable; falling back to ask", RiskCategories: []safety.RiskCategory{safety.BroadDataLoss}}
	failDeny := failAsk
	failDeny.Decision = safety.Deny
	internal := safety.Verdict{Decision: safety.Ask, Stage: safety.StageInternalError, Reason: "PreToolUse input is not valid JSON"}
	deny := safety.Verdict{Decision: safety.Deny, Stage: safety.StageContextReview, Reason: "not requested", RiskCategories: []safety.RiskCategory{safety.SharedHistoryDestruction}}
	const denied = `{"decision":"deny","reason":"[agy-safety-hook] not requested (shared_history_destruction; stage context_review)"}` + "\n"
	const askAsDeny = `{"decision":"deny","reason":"[agy-safety-hook] confirmation required (ask user for explicit approval before retrying): unclear intent (broad_data_loss; stage context_review)"}` + "\n"
	// 判定役が使えないときは、承認しても再実行は通らないので承認を求めない
	const failSafeDeny = `{"decision":"deny","reason":"[agy-safety-hook] judge unavailable; blocked safely (do not retry until the judge is restored): judge unavailable; falling back to ask (broad_data_loss; stage fail_safe)"}` + "\n"
	const internalDeny = `{"decision":"deny","reason":"[agy-safety-hook] internal error; blocked safely (do not retry until the hook is fixed): PreToolUse input is not valid JSON"}` + "\n"
	cases := []struct {
		v     safety.Verdict
		askAs safety.AskDecision
		want  string
	}{
		{safety.Verdict{Decision: safety.Allow}, safety.AskAsDeny, `{"decision":"allow"}` + "\n"},
		{safety.Verdict{Decision: safety.Allow}, safety.AskAsForceAsk, `{"decision":"allow"}` + "\n"},
		// 既定 (deny): agy の always-proceed は force_ask を確認なしに実行するため、確認を求める拒否にする
		{ask, safety.AskAsDeny, askAsDeny},
		// 空や未知の値も安全側の deny
		{ask, "", askAsDeny},
		{ask, "bogus", askAsDeny},
		{ask, safety.AskAsForceAsk, `{"decision":"force_ask","reason":"[agy-safety-hook] unclear intent (broad_data_loss; stage context_review)"}` + "\n"},
		{failAsk, safety.AskAsDeny, failSafeDeny},
		{failAsk, "", failSafeDeny},
		{failDeny, safety.AskAsDeny, failSafeDeny},
		{failDeny, safety.AskAsForceAsk, failSafeDeny},
		{failAsk, safety.AskAsForceAsk, `{"decision":"force_ask","reason":"[agy-safety-hook] judge unavailable; falling back to ask (broad_data_loss; stage fail_safe)"}` + "\n"},
		{internal, safety.AskAsDeny, internalDeny},
		{deny, safety.AskAsDeny, denied},
		{deny, safety.AskAsForceAsk, denied},
	}
	for i, c := range cases {
		if got := string(Render(c.v, c.askAs)); got != c.want {
			t.Errorf("case %d askAs=%q got %s want %s", i, c.askAs, got, c.want)
		}
	}
	// 判定そのものは ask のまま (check の出力や他のエージェント向けの変換が本来の判定を見られる)
	if ask.Decision != safety.Ask {
		t.Fatal("Render must not change the verdict")
	}
}

// parseEnvelope は引数全体を JSON 文字列として二重に符号化した形で Parse する。
func parseEnvelope(t *testing.T, tool string, args map[string]any) Request {
	t.Helper()
	inner, _ := json.Marshal(args)
	b, _ := json.Marshal(map[string]any{"conversationId": "c", "cwd": "/w", "workspacePaths": []string{"/w"}, "toolCall": map[string]any{"name": tool, "args": string(inner)}})
	r, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func parseArgs(t *testing.T, tool string, args map[string]any) Request {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"conversationId": "c", "cwd": "/w", "workspacePaths": []string{"/w"}, "toolCall": map[string]any{"name": tool, "args": args}})
	r, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// 書き込む本文・置換の前後は、JSON に見えても数値や空白を変えずにそのまま持つ。
// 違う本文は再利用の鍵も変わる。引数全体が二重に符号化された形では、値ごとの符号化も戻す。
func TestParseKeepsFileContentVerbatim(t *testing.T) {
	bodies := []string{`{"id": 9007199254740992}`, `{"id": 9007199254740993}`, `{"id":9007199254740992}`, "[1,  2]"}
	keys := map[string]string{}
	for _, body := range bodies {
		quoted, _ := json.Marshal(body)
		for _, r := range []Request{
			parseArgs(t, "write_file", map[string]any{"Path": "/w/a.json", "Content": body}),
			parseEnvelope(t, "write_file", map[string]any{"Path": "/w/a.json", "Content": string(quoted)}),
		} {
			if got := r.Action.Args["Content"]; got != body {
				t.Errorf("Content %q decoded to %#v", body, got)
			}
			key := safety.CacheKey(r.Action, "1", nil, safety.CacheState{})
			if prev, ok := keys[key]; ok && prev != body {
				t.Errorf("%q and %q share a cache key", prev, body)
			}
			keys[key] = body
		}
	}
	for _, k := range []string{"CodeContent", "TargetContent", "ReplacementContent", "Target", "Replacement"} {
		r := parseArgs(t, "edit_file", map[string]any{"Path": "/w/a.json", k: `{"n": 1.0}`})
		if got := r.Action.Args[k]; got != `{"n": 1.0}` {
			t.Errorf("%s decoded to %#v", k, got)
		}
	}
	edits := `[{"TargetContent":"a  b","ReplacementContent":"{\"n\": 1.0}"}]`
	r := parseArgs(t, "edit_file", map[string]any{"Path": "/w/a.json", "Edits": edits})
	list, ok := r.Action.Args["Edits"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("Edits %#v", r.Action.Args["Edits"])
	}
	e := list[0].(map[string]any)
	if e["TargetContent"] != "a  b" || e["ReplacementContent"] != `{"n": 1.0}` {
		t.Errorf("edit element %#v", e)
	}
}

// 直接の JSON の引数では、引用符を含む本文 ("ready") を引用符の無い本文 (ready) と区別する。
// 引数全体が JSON 文字列として二重に符号化された形だけを外側で戻す。
func TestParseDirectArgsKeepQuotedContent(t *testing.T) {
	plain := parseArgs(t, "write_file", map[string]any{"Path": "/w/a.txt", "Content": "ready"})
	quoted := parseArgs(t, "write_file", map[string]any{"Path": "/w/a.txt", "Content": `"ready"`})
	if got := quoted.Action.Args["Content"]; got != `"ready"` {
		t.Errorf("quoted content decoded to %#v", got)
	}
	if safety.CacheKey(plain.Action, "1", nil, safety.CacheState{}) == safety.CacheKey(quoted.Action, "1", nil, safety.CacheState{}) {
		t.Error("ready and \"ready\" share a cache key")
	}
	// 二重に符号化された引数全体の中の、値ごとに符号化された本文は戻す
	inner, _ := json.Marshal(map[string]any{"Path": "/w/a.txt", "Content": `"ready"`})
	b, _ := json.Marshal(map[string]any{"conversationId": "c", "cwd": "/w", "toolCall": map[string]any{"name": "write_file", "args": string(inner)}})
	r, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Action.Args["Content"]; got != "ready" {
		t.Errorf("double-encoded envelope content decoded to %#v", got)
	}
}

// 本文を値ごとに JSON 文字列として符号化した write_file (直接の JSON オブジェクトの引数) も、
// 復号した本文の中の秘密 (数値の値・YAML のブロックスカラー) を伏せて判定役へ渡す。
func TestEncodedContentSecretsAreRedactedForJudge(t *testing.T) {
	num := "1234" + "5678"
	line := "yaml-line-" + "secret-9z"
	for name, content := range map[string]string{
		"number":     `{"password": ` + num + `, "other": "keep"}`,
		"yaml block": "password: |\n  " + line + "\nother: keep\n",
	} {
		encoded, _ := json.Marshal(content)
		r := parseArgs(t, "write_file", map[string]any{"TargetFile": "/elsewhere/config.yaml", "CodeContent": string(encoded)})
		if got := r.Action.Args["CodeContent"]; got != string(encoded) {
			t.Fatalf("%s: direct content should stay encoded, got %#v", name, got)
		}
		dir := t.TempDir()
		bin := filepath.Join(dir, "claude")
		script := "#!/bin/sh\ncat > \"" + dir + "/stdin\"\nprintf '%s' '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"structured_output\":{\"decision\":\"DENY\",\"reason\":\"no\"}}'\n"
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := safety.DefaultConfig()
		cfg.Cache.Dir = filepath.Join(dir, "cache")
		cfg.Log.Path = filepath.Join(dir, "events.jsonl")
		cfg.Judge.ClaudeBin = bin
		if v := safety.Evaluate(context.Background(), r.Action, cfg, safety.Options{NoCache: true}); v.Stage != safety.StageContextReview {
			t.Fatalf("%s: judge not reached: %+v", name, v)
		}
		stdin, err := os.ReadFile(filepath.Join(dir, "stdin"))
		if err != nil {
			t.Fatal(err)
		}
		for _, sec := range []string{num, line} {
			if strings.Contains(string(stdin), sec) {
				t.Errorf("%s: judge stdin contains a secret %q: %s", name, sec, stdin)
			}
		}
		if !strings.Contains(string(stdin), "keep") {
			t.Errorf("%s: benign value removed: %s", name, stdin)
		}
	}
}
