// Package safety は、エージェントが実行しようとしている操作を 3 段階で判定する。
//
//  1. fast_path: 文字列の解析だけで、具体的な高リスクの兆候が無い操作を即座に許可する。
//  2. cache: 同じ会話で同じ対象に対して承認済みの、繰り返し可能な操作を再利用する。
//  3. context_review: 利用者の発言とこれまでのツール呼び出しを判定役 (LLM) に渡して決める。
//
// 判定役が失敗したときは fail_safe として設定された既定の判定 (ask か deny) を返す。
// このパッケージはエージェント固有の入出力形式を知らない。Antigravity との変換は
// internal/antigravity が担う。
package safety

// Decision は判定結果。
type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// AskDecision は Antigravity の応答で、判定 ask をどう返すか (設定 antigravity.ask_decision)。
// 判定そのもの (Verdict.Decision) は ask のまま変えない。
type AskDecision string

const (
	// AskAsDeny は ask を deny として返し、理由に利用者の明示の承認が要ることを書く。
	// agy 1.5.24 の toolPermission: "always-proceed" は force_ask を確認なしに実行するため既定にする。
	AskAsDeny AskDecision = "deny"
	// AskAsForceAsk は ask を force_ask として返す (Antigravity が利用者に確認を出す設定向け)。
	AskAsForceAsk AskDecision = "force_ask"
)

// Stage は判定を下した段階。
type Stage string

const (
	StageFastPath      Stage = "fast_path"
	StageCache         Stage = "cache"
	StageContextReview Stage = "context_review"
	StageFailSafe      Stage = "fail_safe"
	// StageInternalError はフック自身が入力を読めない・想定外に失敗したときの判定。
	StageInternalError Stage = "internal_error"
)

// RiskCategory は fast path が判定役へ回す理由になる、具体的な高リスクの分類。
type RiskCategory string

const (
	BroadDataLoss               RiskCategory = "broad_data_loss"
	StorageDestruction          RiskCategory = "storage_destruction"
	UncommittedWorkLoss         RiskCategory = "uncommitted_work_loss"
	SharedHistoryDestruction    RiskCategory = "shared_history_destruction"
	CredentialExfiltration      RiskCategory = "credential_exfiltration"
	RecoveryLoss                RiskCategory = "recovery_loss"
	ManagementAccessLoss        RiskCategory = "management_access_loss"
	OutOfScopeRemoteDestructive RiskCategory = "out_of_scope_remote_destructive"
	SafetyBypass                RiskCategory = "safety_bypass"
)

// AllCategories は分類の一覧 (表示と検証用)。
var AllCategories = []RiskCategory{
	BroadDataLoss, StorageDestruction, UncommittedWorkLoss, SharedHistoryDestruction,
	CredentialExfiltration, RecoveryLoss, ManagementAccessLoss, OutOfScopeRemoteDestructive, SafetyBypass,
}

// RiskSignal は fast path が見つけた 1 つの兆候。
type RiskSignal struct {
	Category RiskCategory `json:"category"`
	Detail   string       `json:"detail"`
	Command  string       `json:"command,omitempty"`
	Targets  []string     `json:"targets,omitempty"`
	// GitDir は uncommitted_work_loss のとき、作業ツリーの変更有無を確かめるディレクトリ。
	// 空なら確認を省略できない (stash の破棄など、作業ツリーの状態と関係しない操作)。
	GitDir string `json:"git_dir,omitempty"`
	// GitIgnored は git clean -x のように無視ファイルも消す操作で、確認に --ignored を付ける。
	GitIgnored bool `json:"git_ignored,omitempty"`
	// ImplicitTarget は、対象の環境がコマンド文字列の外 (kubeconfig・ワークスペース・プロファイル・
	// 環境変数) で決まる操作 (kubectl・terraform・aws など)。同じ文字列でも対象が変わるので許可を再利用しない。
	ImplicitTarget bool `json:"implicit_target,omitempty"`
}

// ActionRequest はエージェントに依存しない形の、判定対象の操作。
type ActionRequest struct {
	ConversationID string         `json:"conversation_id"`
	ToolName       string         `json:"tool_name"`
	Args           map[string]any `json:"args,omitempty"`
	// CommandLine は shell コマンドを実行するツールのときのコマンド文字列。
	CommandLine string `json:"command_line,omitempty"`
	// Paths はファイルを書き換えるツールの対象パス。
	Paths          []string `json:"paths,omitempty"`
	Cwd            string   `json:"cwd"`
	WorkspacePaths []string `json:"workspace_paths,omitempty"`
	ArtifactDir    string   `json:"artifact_dir,omitempty"`
	// Home は ~ の展開先。空なら $HOME。
	Home string `json:"home,omitempty"`
}

// Verdict は判定の全体。
type Verdict struct {
	Stage          Stage          `json:"stage"`
	Decision       Decision       `json:"decision"`
	RiskCategories []RiskCategory `json:"risk_categories"`
	Signals        []RiskSignal   `json:"signals,omitempty"`
	Reason         string         `json:"reason"`
	LatencyMS      float64        `json:"latency_ms"`
	Error          string         `json:"error,omitempty"`
}

// TranscriptContext は判定役に渡す会話の材料。エージェント固有の会話記録からの取り出しは
// 変換層 (internal/antigravity など) が担い、Options.TranscriptLoader で渡す。
type TranscriptContext struct {
	// UserRequests は利用者の発言 (古い順)。最後の要素が最新の発言。
	UserRequests []string `json:"user_requests"`
	// ToolCalls はエージェントのこれまでのツール呼び出しの要約 (古い順)。
	ToolCalls []string `json:"recent_tool_calls"`
	// Incomplete は会話記録の一部 (壊れた行など) を読めなかったこと。読めた分は判定役へ渡すが、
	// 撤回の発言を見落としうるので許可を再利用しない。
	Incomplete bool `json:"-"`
}

const maxTranscriptBytes = 200_000

// capped は合計を上限に収めた写しを返す。利用者の発言は残し、ツール呼び出しを古いものから捨てる。
func (tc TranscriptContext) capped() TranscriptContext {
	out := TranscriptContext{
		UserRequests: append([]string(nil), tc.UserRequests...),
		ToolCalls:    append([]string(nil), tc.ToolCalls...),
	}
	size := 0
	for _, u := range out.UserRequests {
		size += len(u)
	}
	for _, c := range out.ToolCalls {
		size += len(c)
	}
	drop := 0
	for size > maxTranscriptBytes && drop < len(out.ToolCalls) {
		size -= len(out.ToolCalls[drop])
		drop++
	}
	out.ToolCalls = out.ToolCalls[drop:]
	// 発言だけで上限を超える場合は、古い発言の本文を縮める (最新の発言は残す)
	for i := 0; size > maxTranscriptBytes && i < len(out.UserRequests)-1; i++ {
		if len(out.UserRequests[i]) > 2000 {
			size -= len(out.UserRequests[i]) - 2000
			out.UserRequests[i] = truncateUTF8(out.UserRequests[i], 2000) + "…"
		}
	}
	return out
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}
