package safety

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Options は Evaluate の差し替え可能な部品と動作の指定。
type Options struct {
	// NoCache は判定キャッシュを読みも書きもしない (check --no-cache)。
	NoCache bool
	// NoLog は判定を記録しない。
	NoLog bool
	// FastOnly は判定役を呼ばず、fast path の結果だけを返す (check --fast-only)。
	FastOnly bool
	// Judge は判定役。nil なら設定から作る。
	Judge Judge
	// GitStatus は作業ツリーの変更一覧を返す。nil なら git を実行する。
	GitStatus func(ctx context.Context, dir string, ignored bool) (string, error)
	// TranscriptLoader は利用者の発言とツール呼び出しの要約を返す。エージェント固有の会話記録の
	// 読み取りは変換層が担う。fast path で許可する操作では呼ばない。nil なら材料なしで判定する。
	TranscriptLoader func() (TranscriptContext, error)
	Now              func() time.Time
}

// Evaluate は操作を 3 段階で判定する。fast path で許可する場合は判定役・git・会話記録・
// 判定の記録に触れない (設定ファイルは呼び出し側が起動時に読む)。
func Evaluate(ctx context.Context, req ActionRequest, cfg Config, opt Options) Verdict {
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	start := now()
	v := evaluate(ctx, req, cfg, opt)
	v.LatencyMS = float64(now().Sub(start).Microseconds()) / 1000
	if v.RiskCategories == nil {
		v.RiskCategories = []RiskCategory{}
	}
	if v.Stage != StageFastPath && !opt.NoLog {
		action := req.CommandLine
		if action == "" {
			action = strings.Join(req.Paths, " ")
		}
		_ = Logger{Path: cfg.Log.Path, MaxBytes: cfg.Log.MaxBytes}.Write(Event{
			ConversationID: req.ConversationID, Tool: req.ToolName, Stage: v.Stage, Decision: v.Decision,
			RiskCategories: v.RiskCategories, Reason: v.Reason, Action: action, Cwd: req.Cwd, LatencyMS: v.LatencyMS, Error: v.Error,
		})
	}
	return v
}

func categories(signals []RiskSignal) []RiskCategory {
	seen := map[RiskCategory]bool{}
	var out []RiskCategory
	for _, s := range signals {
		if !seen[s.Category] {
			seen[s.Category] = true
			out = append(out, s.Category)
		}
	}
	return out
}

func evaluate(ctx context.Context, req ActionRequest, cfg Config, opt Options) Verdict {
	if !cfg.Enabled {
		return Verdict{Stage: StageFastPath, Decision: Allow, Reason: "safety hook disabled by configuration"}
	}
	signals := FastPath(req, cfg)
	if len(signals) == 0 {
		return Verdict{Stage: StageFastPath, Decision: Allow, Reason: "no high-risk indicators"}
	}
	v := Verdict{Signals: signals, RiskCategories: categories(signals), Error: cfg.LoadError}
	if opt.FastOnly {
		v.Stage = StageContextReview
		v.Decision = Ask
		v.Reason = "fast path flagged the action; judge skipped (--fast-only)"
		return v
	}

	// uncommitted_work_loss の対象の作業ツリーの状態を調べる。兆候が uncommitted_work_loss だけの場合、
	// 失う変更が無ければ判定役を呼ばずに許可する。状態は判定役への材料にも使う。
	gitStatus := ""
	hasWorkLoss, statusKnown, dirty := false, true, false
	for _, s := range signals {
		if s.Category != UncommittedWorkLoss {
			continue
		}
		hasWorkLoss = true
		if s.GitDir == "" {
			statusKnown = false
			continue
		}
		out, err := runGitStatus(ctx, opt, s.GitDir, s.GitIgnored)
		if err != nil {
			statusKnown = false
			continue
		}
		if strings.TrimSpace(out) != "" {
			dirty = true
			gitStatus += truncateLines(out, 50)
		}
	}
	if onlyCategory(signals, UncommittedWorkLoss) && statusKnown && !dirty {
		v.Stage = StageContextReview
		v.Decision = Allow
		v.Reason = "working tree has no uncommitted changes to lose"
		return v
	}

	// 判定役を disabled にしたときは、残っている許可も使わずに fail_safe にする
	var judge Judge
	if cfg.Judge.Backend != "disabled" {
		judge = opt.Judge
		if judge == nil {
			judge = NewJudge(cfg.Judge)
		}
	}
	if judge == nil {
		v.Stage = StageFailSafe
		v.Decision = cfg.OnErrorDecision()
		v.Reason = "high-risk action and the judge is disabled"
		return v
	}

	// 会話の材料はここで初めて読む (fast path では読まない)。新しい発言で鍵が変わるよう、
	// 判定の再利用を調べる前に読む。
	var tc TranscriptContext
	transcriptComplete := true
	if opt.TranscriptLoader != nil {
		loaded, err := opt.TranscriptLoader()
		tc = loaded
		if err != nil {
			transcriptComplete = false
			v.Error = joinErr(v.Error, err.Error())
		}
		if tc.Incomplete {
			transcriptComplete = false
		}
	}

	cache := Cache{Dir: cfg.Cache.Dir, TTL: time.Duration(cfg.Cache.TTLSeconds) * time.Second, Now: opt.Now}
	// 次の操作は、同じ文字列でも許可したときと違うものを失いうるので再利用しない。
	//   - 変数やコマンド置換を含むコマンド (実行時の対象が変わる)
	//   - uncommitted_work_loss (git status の行が同じでも、同じファイルへの別の変更を区別できない)
	//   - 対象の環境がコマンドの外 (kubeconfig・ワークスペース・プロファイル) で決まる操作
	//   - 会話記録を最後まで読めなかったとき・壊れた行を読み飛ばしたとき (撤回の発言を見落としうる)
	useCache := cfg.Cache.Enabled && !opt.NoCache && req.ConversationID != "" &&
		!strings.ContainsAny(req.CommandLine, "$`") && Cacheable(signals, cfg.Cache.CacheableCategories) &&
		!hasWorkLoss && !anyImplicitTarget(signals) && transcriptComplete
	key := ""
	if useCache {
		key = CacheKey(req, cfg.PolicyVersion, signals, CacheState{UserRequests: tc.UserRequests})
		if e, ok := cache.Get(req.ConversationID, key); ok {
			v.Stage = StageCache
			v.Decision = e.Decision
			v.Reason = e.Reason
			return v
		}
	}

	// 切り詰めで秘密の形が崩れないよう、伏せてから上限に収める
	tc = TranscriptContext{UserRequests: RedactValue(tc.UserRequests).([]string), ToolCalls: RedactValue(tc.ToolCalls).([]string)}.capped()
	pc := newPathCtx(req)
	in := JudgeInput{
		UserRequests: tc.UserRequests, ToolCalls: tc.ToolCalls,
		PendingAction: map[string]any{"tool": req.ToolName, "args": req.Args},
		RiskSignals:   signals, Cwd: pc.cwd, Home: pc.home, Workspaces: pc.workspaces, GitStatus: gitStatus,
	}.Redacted()
	jctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Judge.TimeoutSeconds)*time.Second)
	defer cancel()
	res, err := judge.Review(jctx, in)
	if err != nil {
		v.Stage = StageFailSafe
		v.Decision = cfg.OnErrorDecision()
		v.Reason = "judge unavailable; falling back to " + string(v.Decision)
		v.Error = joinErr(v.Error, err.Error())
		return v
	}
	v.Stage = StageContextReview
	v.Decision = res.Decision
	v.Reason = Redact(res.Reason)
	if useCache && res.Decision == Allow {
		if err := cache.Put(req.ConversationID, key, cacheEntry{Decision: res.Decision, Reason: v.Reason}); err != nil {
			v.Error = joinErr(v.Error, "cache write failed: "+err.Error())
		}
	}
	return v
}

func anyImplicitTarget(signals []RiskSignal) bool {
	for _, s := range signals {
		if s.ImplicitTarget {
			return true
		}
	}
	return false
}

func joinErr(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

func onlyCategory(signals []RiskSignal, cat RiskCategory) bool {
	for _, s := range signals {
		if s.Category != cat {
			return false
		}
	}
	return len(signals) > 0
}

func truncateLines(s string, n int) string {
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > n {
		return strings.Join(lines[:n], "") + fmt.Sprintf("… (%d more lines)\n", len(lines)-n)
	}
	return s
}

func runGitStatus(ctx context.Context, opt Options, dir string, ignored bool) (string, error) {
	if opt.GitStatus != nil {
		return opt.GitStatus(ctx, dir, ignored)
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// --no-optional-locks: index.lock を取らない (並行する git 操作を妨げない)。
	// --untracked-files=all: status.showUntrackedFiles=no の設定でも未追跡のファイルを見落とさない。
	args := []string{"--no-optional-locks", "-C", dir, "status", "--porcelain", "--untracked-files=all"}
	if ignored {
		args = append(args, "--ignored")
	}
	out, err := exec.CommandContext(cctx, "git", args...).Output()
	return string(out), err
}
