// agy-safety-hook は Antigravity CLI の PreToolUse フック。
//
//	agy-safety-hook [hook]                 標準入力の PreToolUse を判定し、Antigravity の JSON を返す
//	agy-safety-hook check [--file F] [--no-cache] [--fast-only]
//	                                       判定の詳細 (Verdict) を JSON で表示する
//	agy-safety-hook bench [--iterations N] [--json]
//	                                       sh -c 経由で fast path の所要時間を測る
//	agy-safety-hook stats [--log PATH] [--json]
//	                                       判定記録を集計する
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/shishi/nix-config/pkgs/agy-safety-hook/internal/antigravity"
	"github.com/shishi/nix-config/pkgs/agy-safety-hook/internal/safety"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := "hook"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "hook":
		return runHook(stdin, stdout, safety.Options{})
	case "check":
		return runCheck(args, stdin, stdout, stderr)
	case "bench":
		return runBench(args, stdout, stderr)
	case "stats":
		return runStats(args, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n%s\n", cmd, usage)
		return 2
	}
}

const usage = `usage:
  agy-safety-hook [hook]                    read an Antigravity PreToolUse payload on stdin and print the decision
  agy-safety-hook check [--file F] [--no-cache] [--fast-only]
                                            print the full verdict as JSON
  agy-safety-hook bench [--iterations N] [--json]
                                            measure end-to-end fast-path latency via sh -c
  agy-safety-hook stats [--log PATH] [--json]
                                            summarize the event log`

// signalContext は SIGTERM・SIGINT で取り消される context を返す。取り消されると判定役の
// プロセスグループ (claude -p) を止め、HTTP の問い合わせを打ち切ってから応答する。
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
}

// runHook は判定の結果にかかわらず終了コード 0 で応答する。Antigravity は 0 以外を失敗として
// 実行を止めるため、想定外の失敗は設定の on_error (ask か deny) の応答に変える。
func runHook(stdin io.Reader, stdout io.Writer, opt safety.Options) (code int) {
	cfg := safety.LoadConfig()
	logger := safety.Logger{Path: cfg.Log.Path, MaxBytes: cfg.Log.MaxBytes}
	failed := func(reason, errText string) {
		v := safety.Verdict{Stage: safety.StageInternalError, Decision: cfg.OnErrorDecision(), Reason: reason}
		_ = logger.Write(safety.Event{Stage: v.Stage, Decision: v.Decision, Reason: v.Reason, Error: errText})
		stdout.Write(antigravity.Render(v, cfg.Antigravity.AskDecision))
	}
	defer func() {
		if r := recover(); r != nil {
			failed(fmt.Sprintf("internal error: %v", r), fmt.Sprintf("panic: %v", r))
			code = 0
		}
	}()
	data, err := io.ReadAll(stdin)
	if err != nil {
		failed("could not read hook input: "+err.Error(), err.Error())
		return 0
	}
	req, err := antigravity.Parse(data)
	if err != nil {
		failed(err.Error(), err.Error())
		return 0
	}
	ctx, stop := signalContext()
	defer stop()
	if opt.TranscriptLoader == nil {
		opt.TranscriptLoader = req.TranscriptLoader()
	}
	v := safety.Evaluate(ctx, req.Action, cfg, opt)
	stdout.Write(antigravity.Render(v, cfg.Antigravity.AskDecision))
	return 0
}

func runCheck(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "read the PreToolUse payload from this file instead of stdin")
	noCache := fs.Bool("no-cache", false, "do not read or write the decision cache")
	fastOnly := fs.Bool("fast-only", false, "do not call the judge; report what the fast path flags")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var data []byte
	var err error
	if *file != "" {
		data, err = os.ReadFile(*file)
	} else {
		data, err = io.ReadAll(stdin)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	req, err := antigravity.Parse(data)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfg := safety.LoadConfig()
	if cfg.LoadError != "" {
		fmt.Fprintln(stderr, "warning: config:", cfg.LoadError)
	}
	ctx, stop := signalContext()
	defer stop()
	v := safety.Evaluate(ctx, req.Action, cfg, safety.Options{NoCache: *noCache, FastOnly: *fastOnly, NoLog: true, TranscriptLoader: req.TranscriptLoader()})
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return 0
}

// benchPayloads は fast path で許可される代表的な操作。
func benchPayloads(dir string) []string {
	mk := func(tool string, args map[string]any) string {
		b, _ := json.Marshal(map[string]any{
			"conversationId": "bench", "rootConversationId": "bench", "cwd": dir, "hookEventName": "PreToolUse",
			"workspacePaths": []string{dir}, "transcriptPath": "", "lastUserInput": "", "stepIdx": 1,
			"toolCall": map[string]any{"id": "bench", "name": tool, "args": args},
		})
		return string(b)
	}
	return []string{
		mk("run_command", map[string]any{"CommandLine": "git status && git diff --stat", "Cwd": dir}),
		mk("run_command", map[string]any{"CommandLine": "nix build .#agy-safety-hook && ./result/bin/agy-safety-hook --help", "Cwd": dir}),
		mk("run_command", map[string]any{"CommandLine": "curl -s -X DELETE http://127.0.0.1:3000/api/items/1 | jq .", "Cwd": dir}),
		mk("run_command", map[string]any{"CommandLine": "sudo systemctl restart nginx && rm -rf ./dist", "Cwd": dir}),
		mk("write_file", map[string]any{"Path": filepath.Join(dir, "src", "main.go")}),
		mk("read_file", map[string]any{"Path": filepath.Join(dir, "README.md")}),
	}
}

func runBench(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	n := fs.Int("iterations", 200, "number of hook invocations")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *n <= 0 {
		fmt.Fprintln(stderr, "--iterations must be positive")
		return 2
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	dir, err := os.MkdirTemp("", "agy-safety-bench-")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	payloads := benchPayloads(dir)
	files := make([]string, len(payloads))
	for i, p := range payloads {
		files[i] = filepath.Join(dir, fmt.Sprintf("payload-%d.json", i))
		if err := os.WriteFile(files[i], []byte(p), 0o600); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	var lat []float64
	for i := 0; i < *n; i++ {
		f := files[i%len(files)]
		c := exec.Command("sh", "-c", `exec "$0" hook < "$1"`, exe, f)
		var out bytes.Buffer
		c.Stdout = &out
		start := time.Now()
		if err := c.Run(); err != nil {
			fmt.Fprintf(stderr, "iteration %d failed: %v\n", i, err)
			return 1
		}
		lat = append(lat, float64(time.Since(start).Microseconds())/1000)
		if strings.TrimSpace(out.String()) != `{"decision":"allow"}` {
			fmt.Fprintf(stderr, "iteration %d: benign payload was not allowed: %s\n", i, out.String())
			return 1
		}
	}
	s := safety.Summarize(lat)
	sort.Float64s(lat)
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"iterations": *n, "median_ms": s.Median, "p95_ms": s.P95, "min_ms": lat[0], "max_ms": s.Max})
		return 0
	}
	fmt.Fprintf(stdout, "iterations: %d (sh -c, %d benign fast-path payloads)\nmedian: %.2f ms\np95: %.2f ms\nmin: %.2f ms\nmax: %.2f ms\n", *n, len(files), s.Median, s.P95, lat[0], s.Max)
	return 0
}

func runStats(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("stats", flag.ContinueOnError)
	flags.SetOutput(stderr)
	logPath := flags.String("log", "", "event log path (default: configured log.path)")
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	path := *logPath
	if path == "" {
		path = safety.LoadConfig().Log.Path
	}
	st, err := safety.ReadStats(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// 記録はあるのに読めない。件数 0 と区別できるよう失敗にする
		fmt.Fprintf(stderr, "cannot read event log: %v\n", err)
		return 1
	}
	if err != nil && !*asJSON {
		fmt.Fprintf(stdout, "no events recorded at %s (fast-path allows are not logged)\n", path)
		return 0
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	}
	fmt.Fprintf(stdout, "events: %d (fast-path allows are not logged)\nerrors: %d\n", st.Events, st.Errors)
	printMap := func(title string, m map[string]int) {
		fmt.Fprintln(stdout, title+":")
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(stdout, "  %-34s %d\n", k, m[k])
		}
	}
	conv := func(m any) map[string]int {
		out := map[string]int{}
		b, _ := json.Marshal(m)
		_ = json.Unmarshal(b, &out)
		return out
	}
	printMap("by stage", conv(st.ByStage))
	printMap("by decision", conv(st.ByDecision))
	printMap("by risk category", conv(st.ByCategory))
	fmt.Fprintln(stdout, "latency by stage (ms):")
	stages := make([]string, 0, len(st.Latency))
	for k := range st.Latency {
		stages = append(stages, string(k))
	}
	sort.Strings(stages)
	for _, k := range stages {
		l := st.Latency[safety.Stage(k)]
		fmt.Fprintf(stdout, "  %-16s n=%d median=%.1f p95=%.1f max=%.1f\n", k, l.Count, l.Median, l.P95, l.Max)
	}
	return 0
}
