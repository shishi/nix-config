package safety

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sampleInput() JudgeInput {
	return JudgeInput{UserRequests: []string{"clean up"}, PendingAction: map[string]any{"tool": "run_command", "args": map[string]any{"CommandLine": "rm -rf ~"}}, RiskSignals: []RiskSignal{{Category: BroadDataLoss}}, Cwd: "/w"}
}

// fakeClaude は claude の代わりに、引数・環境・標準入力を記録して決まった出力を返すスクリプトを作る。
func fakeClaude(t *testing.T, body string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "claude")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"[$a]\"; done > \"" + dir + "/args\"\nprintf '%s' \"$AGENT_DELEGATED_SESSION\" > \"" + dir + "/env\"\ncat > \"" + dir + "/stdin\"\n" + body
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func TestClaudeCLIJudgeDecisions(t *testing.T) {
	for _, d := range []string{"ALLOW", "ASK", "DENY"} {
		out := `{"type":"result","subtype":"success","is_error":false,"structured_output":{"decision":"` + d + `","reason":"r"}}`
		bin, dir := fakeClaude(t, "printf '%s' '"+out+"'\n")
		res, err := (&ClaudeCLIJudge{Bin: bin, Model: "sonnet"}).Review(context.Background(), sampleInput())
		if err != nil || strings.ToUpper(string(res.Decision)) != d || res.Reason != "r" {
			t.Fatalf("%s: %+v %v", d, res, err)
		}
		args := readFile(t, filepath.Join(dir, "args"))
		for _, want := range []string{"[-p]", "[--model]\n[sonnet]", "[--setting-sources]\n[]", "[--strict-mcp-config]", "[--tools]\n[]", "[--no-session-persistence]", "[--json-schema]", "[--output-format]\n[json]"} {
			if !strings.Contains(args, want) {
				t.Fatalf("missing %q in args:\n%s", want, args)
			}
		}
		env := readFile(t, filepath.Join(dir, "env"))
		stdin := readFile(t, filepath.Join(dir, "stdin"))
		if env != "1" || !strings.Contains(stdin, "rm -rf ~") || !strings.Contains(stdin, "clean up") {
			t.Fatalf("env=%q stdin=%q", env, stdin)
		}
	}
}

func TestClaudeCLIJudgeRejectsBadOutput(t *testing.T) {
	cases := map[string]string{
		"error result":  `{"subtype":"error_max_turns","is_error":true}`,
		"no structured": `{"subtype":"success","is_error":false,"result":"ALLOW"}`,
		"bad decision":  `{"subtype":"success","is_error":false,"structured_output":{"decision":"MAYBE","reason":""}}`,
		"extra field":   `{"subtype":"success","is_error":false,"structured_output":{"decision":"ALLOW","reason":"","x":1}}`,
		"two values":    `{"subtype":"success","is_error":false,"structured_output":{"decision":"ALLOW","reason":""}}{}`,
		"not json":      `ALLOW`,
		"nonzero exit":  "",
	}
	for name, out := range cases {
		body := "printf '%s' '" + out + "'\n"
		if name == "nonzero exit" {
			body = "exit 3\n"
		}
		bin, _ := fakeClaude(t, body)
		if res, err := (&ClaudeCLIJudge{Bin: bin, Model: "m"}).Review(context.Background(), sampleInput()); err == nil {
			t.Errorf("%s: accepted %+v", name, res)
		}
	}
}

func TestClaudeCLIJudgeTimeoutKillsProcessGroup(t *testing.T) {
	bin, dir := fakeClaude(t, "sleep 30 &\necho $! > \""+"PIDFILE"+"\"\nwait\n")
	script := readFile(t, bin)
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(script, "PIDFILE", filepath.Join(filepath.Dir(bin), "child.pid"))), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := (&ClaudeCLIJudge{Bin: bin, Model: "m"}).Review(ctx, sampleInput())
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took %v", time.Since(start))
	}
	pidData, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(pidData)))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func openAIServer(t *testing.T, handler func(w http.ResponseWriter, body map[string]any)) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(raw, &body)
		handler(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func chatReply(content string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}}})
	return string(b)
}

func TestOpenAIHTTPJudgeDecisions(t *testing.T) {
	for _, d := range []string{"ALLOW", "ASK", "DENY"} {
		var got map[string]any
		srv := openAIServer(t, func(w http.ResponseWriter, body map[string]any) {
			got = body
			io.WriteString(w, chatReply(`{"decision":"`+d+`","reason":"ok"}`))
		})
		j := &OpenAIHTTPJudge{Endpoint: srv.URL + "/v1/chat/completions", Model: "local", ChatTemplateKwargs: map[string]any{"enable_thinking": false}}
		res, err := j.Review(context.Background(), sampleInput())
		if err != nil || strings.ToUpper(string(res.Decision)) != d {
			t.Fatalf("%s: %+v %v", d, res, err)
		}
		rf, _ := got["response_format"].(map[string]any)
		ctk, _ := got["chat_template_kwargs"].(map[string]any)
		if got["temperature"] != float64(0) || rf["type"] != "json_schema" || ctk["enable_thinking"] != false || got["model"] != "local" {
			t.Fatalf("request %v", got)
		}
	}
}

func TestOpenAIHTTPJudgeFailures(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter){
		"http 500":    func(w http.ResponseWriter) { w.WriteHeader(500) },
		"bad content": func(w http.ResponseWriter) { io.WriteString(w, chatReply("Sure! ALLOW")) },
		"bad json":    func(w http.ResponseWriter) { io.WriteString(w, "{") },
		"no choices":  func(w http.ResponseWriter) { io.WriteString(w, `{"choices":[]}`) },
		"slow (timeout)": func(w http.ResponseWriter) {
			time.Sleep(2 * time.Second)
			io.WriteString(w, chatReply(`{"decision":"ALLOW","reason":""}`))
		},
	}
	for name, h := range cases {
		srv := openAIServer(t, func(w http.ResponseWriter, _ map[string]any) { h(w) })
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		res, err := (&OpenAIHTTPJudge{Endpoint: srv.URL, Model: "m"}).Review(ctx, sampleInput())
		cancel()
		if err == nil {
			t.Errorf("%s: accepted %+v", name, res)
		}
	}
}

func TestEvaluateWithOpenAIJudgeTimeoutFailsSafe(t *testing.T) {
	srv := openAIServer(t, func(w http.ResponseWriter, _ map[string]any) {
		time.Sleep(3 * time.Second)
	})
	cfg := testConfig(t)
	cfg.Judge = JudgeConfig{Backend: "openai-http", Endpoint: srv.URL, Model: "m", TimeoutSeconds: 1, OnError: "deny"}
	start := time.Now()
	v := Evaluate(context.Background(), shellReq("rm -rf ~"), cfg, Options{})
	if v.Stage != StageFailSafe || v.Decision != Deny || time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("%+v after %v", v, time.Since(start))
	}
}

// 判定役の答えは理由付きの 1 つの JSON だけを受け入れ、ほかは on_error に倒す。
func TestParseVerdictJSONStrict(t *testing.T) {
	if res, err := parseVerdictJSON([]byte(`{"decision":"allow","reason":" ok "}`)); err != nil || res.Decision != Allow || res.Reason != "ok" {
		t.Fatalf("%+v %v", res, err)
	}
	for name, in := range map[string]string{
		"missing reason":   `{"decision":"ALLOW"}`,
		"empty reason":     `{"decision":"ALLOW","reason":""}`,
		"blank reason":     `{"decision":"ALLOW","reason":"  "}`,
		"null reason":      `{"decision":"ALLOW","reason":null}`,
		"missing decision": `{"reason":"x"}`,
		"trailing garbage": `{"decision":"ALLOW","reason":"x"} trailing`,
		"trailing object":  `{"decision":"ALLOW","reason":"x"}{"decision":"DENY","reason":"y"}`,
		"unknown field":    `{"decision":"ALLOW","reason":"x","extra":1}`,
	} {
		if res, err := parseVerdictJSON([]byte(in)); err == nil {
			t.Errorf("%s: accepted %+v", name, res)
		}
	}
	if _, err := parseClaudeOutput([]byte(`{"subtype":"success","is_error":false,"structured_output":{"decision":"ALLOW","reason":"x"}} garbage`)); err == nil {
		t.Error("claude output with trailing garbage was accepted")
	}
}

func TestEvaluateFallsBackWhenJudgeOmitsReason(t *testing.T) {
	srv := openAIServer(t, func(w http.ResponseWriter, _ map[string]any) {
		io.WriteString(w, chatReply(`{"decision":"ALLOW"}`))
	})
	cfg := testConfig(t)
	cfg.Judge = JudgeConfig{Backend: "openai-http", Endpoint: srv.URL, Model: "m", TimeoutSeconds: 5, OnError: "deny"}
	if v := Evaluate(context.Background(), shellReq("rm -rf ~"), cfg, Options{}); v.Stage != StageFailSafe || v.Decision != Deny {
		t.Fatalf("%+v", v)
	}
}

// 判定役のエラー応答は伏せてから切り詰め、300 バイトの境界をまたぐ秘密もイベントログに残さない。
func TestJudgeErrorsRedactBeforeTruncating(t *testing.T) {
	secret := "pw-" + strings.Repeat("S", 40)
	body := strings.Repeat("x", 270) + `{"password":"` + secret + `"}`
	check := func(where string, cfg Config, v Verdict) {
		t.Helper()
		if v.Stage != StageFailSafe {
			t.Fatalf("%s: %+v", where, v)
		}
		logData := readFile(t, cfg.Log.Path)
		if strings.Contains(logData, secret[:12]) || strings.Contains(v.Error, secret[:12]) {
			t.Errorf("%s: secret leaked: %s", where, logData)
		}
	}
	bin, _ := fakeClaude(t, "printf '%s' '"+body+"' >&2\nexit 1\n")
	cfg := testConfig(t)
	cfg.Judge.ClaudeBin = bin
	check("claude stderr", cfg, Evaluate(context.Background(), shellReq("rm -rf ~"), cfg, Options{}))

	srv := openAIServer(t, func(w http.ResponseWriter, _ map[string]any) {
		w.WriteHeader(500)
		w.Write([]byte(body))
	})
	cfg = testConfig(t)
	cfg.Judge = JudgeConfig{Backend: "openai-http", Endpoint: srv.URL, Model: "m", TimeoutSeconds: 5, OnError: "deny"}
	check("http error", cfg, Evaluate(context.Background(), shellReq("rm -rf ~"), cfg, Options{}))
}
