// Package antigravity は Antigravity CLI の PreToolUse フックの入出力を、
// エージェントに依存しない safety.ActionRequest / safety.Verdict と相互に変換する。
package antigravity

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/shishi/nix-config/pkgs/agy-safety-hook/internal/safety"
)

// PreToolUse は Antigravity が標準入力へ渡す JSON (agy 1.5.24 で確認した鍵)。
type PreToolUse struct {
	ArtifactDirectoryPath string   `json:"artifactDirectoryPath"`
	ConversationID        string   `json:"conversationId"`
	RootConversationID    string   `json:"rootConversationId"`
	Cwd                   string   `json:"cwd"`
	HookEventName         string   `json:"hookEventName"`
	LastUserInput         string   `json:"lastUserInput"`
	ModelName             string   `json:"modelName"`
	StepIdx               int      `json:"stepIdx"`
	TranscriptPath        string   `json:"transcriptPath"`
	WorkspacePaths        []string `json:"workspacePaths"`
	ToolCall              struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"toolCall"`
}

var commandKeys = []string{"CommandLine", "commandLine", "command_line", "Command", "command", "cmd"}
var pathKeys = []string{"Path", "path", "TargetFile", "target_file", "AbsolutePath", "absolute_path", "FilePath", "file_path", "Destination", "destination"}

// Request は PreToolUse から取り出した、判定の対象と会話記録の場所。
type Request struct {
	Action safety.ActionRequest
	// TranscriptPath と LastUserInput は、判定役に回すときだけ TranscriptLoader で読む。
	TranscriptPath string
	LastUserInput  string
}

// TranscriptLoader は safety.Options.TranscriptLoader に渡す関数を返す。
func (r Request) TranscriptLoader() func() (safety.TranscriptContext, error) {
	return TranscriptLoader(r.TranscriptPath, r.LastUserInput)
}

// Parse は PreToolUse の JSON を Request にする。
func Parse(data []byte) (Request, error) {
	var p PreToolUse
	if err := json.Unmarshal(data, &p); err != nil {
		return Request{}, fmt.Errorf("PreToolUse input is not valid JSON: %w", err)
	}
	if p.ToolCall.Name == "" {
		return Request{}, fmt.Errorf("PreToolUse input has no toolCall.name")
	}
	args, err := decodeToolArgs(p.ToolCall.Args)
	if err != nil {
		return Request{}, fmt.Errorf("toolCall.args is not a JSON object: %w", err)
	}
	conv := p.RootConversationID
	if conv == "" {
		conv = p.ConversationID
	} else if p.ConversationID != "" && p.ConversationID != conv {
		conv = conv + "/" + p.ConversationID
	}
	req := safety.ActionRequest{
		ConversationID: conv,
		ToolName:       p.ToolCall.Name,
		Args:           args,
		Cwd:            p.Cwd,
		WorkspacePaths: p.WorkspacePaths,
		ArtifactDir:    p.ArtifactDirectoryPath,
	}
	for _, k := range commandKeys {
		if s, ok := args[k].(string); ok && s != "" {
			req.CommandLine = s
			break
		}
	}
	if req.CommandLine != "" {
		for _, k := range []string{"Cwd", "cwd", "WorkingDirectory", "working_directory"} {
			if s, ok := args[k].(string); ok && s != "" {
				if !filepath.IsAbs(s) && req.Cwd != "" {
					s = filepath.Join(req.Cwd, s)
				}
				req.Cwd = s
				break
			}
		}
	}
	for _, k := range pathKeys {
		if s, ok := args[k].(string); ok && s != "" {
			req.Paths = append(req.Paths, strings.TrimPrefix(s, "file://"))
		}
	}
	return Request{Action: req, TranscriptPath: p.TranscriptPath, LastUserInput: p.LastUserInput}, nil
}

// decodeToolArgs はツール呼び出しの引数を読む。フックの入力 (Parse) と会話記録 (ReadTranscript) で同じ規則を使う。
// 引数全体が JSON 文字列として二重に符号化された形 (と、その中で値ごとに符号化した古い形) だけ、
// 本文の引数の引用符の包みも外す。直接の JSON オブジェクトでは本文を文字列のまま持ち、
// 引用符を含む本文 ("ready") を引用符の無い本文 (ready) と区別する。
func decodeToolArgs(raw json.RawMessage) (map[string]any, error) {
	args := map[string]any{}
	if len(raw) == 0 || string(raw) == "null" {
		return args, nil
	}
	envelope := false
	if err := json.Unmarshal(raw, &args); err != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil || json.Unmarshal([]byte(s), &args) != nil {
			return nil, err
		}
		envelope = true
	}
	if args == nil {
		args = map[string]any{}
	}
	for k, v := range args {
		if !envelope && isContentArg(k) {
			continue
		}
		args[k] = decodeArg(k, v)
	}
	return args, nil
}

// Response は Antigravity が受け取る判定の JSON。
type Response struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// Render は Verdict を Antigravity の応答にする。ask の返し方は askAs で決める。
//   - safety.AskAsDeny (既定): deny とし、理由に利用者の明示の承認が要ることを書く。
//     agy 1.5.24 は toolPermission: "always-proceed" のとき force_ask を確認なしに実行するため。
//   - safety.AskAsForceAsk: force_ask (Antigravity が利用者に確認を出す)。
//
// 空や未知の値は安全側の deny とみなす。判定役が使えない (fail_safe)・フック自身が失敗した
// (internal_error) ときの拒否は、利用者が承認しても再実行は通らないので、承認を求めず
// 直すまで再実行しないよう理由で伝える。
func Render(v safety.Verdict, askAs safety.AskDecision) []byte {
	var r Response
	switch {
	case v.Decision == safety.Allow:
		r.Decision = "allow"
	case v.Decision != safety.Deny && askAs == safety.AskAsForceAsk:
		r.Decision = "force_ask"
		r.Reason = reason(v, "")
	default:
		r.Decision = "deny"
		r.Reason = reason(v, denyPrefix(v))
	}
	b, _ := json.Marshal(r)
	return append(b, '\n')
}

const (
	// confirmationPrefix は ask を deny で返すときに、エージェントへ利用者の承認を求めるよう伝える前置き。
	confirmationPrefix = "confirmation required (ask user for explicit approval before retrying): "
	// failSafePrefix は判定役が使えずに止めたときの前置き。承認では通らないことを伝える。
	failSafePrefix = "judge unavailable; blocked safely (do not retry until the judge is restored): "
	// internalErrorPrefix はフック自身の失敗で止めたときの前置き。
	internalErrorPrefix = "internal error; blocked safely (do not retry until the hook is fixed): "
)

func denyPrefix(v safety.Verdict) string {
	switch {
	case v.Stage == safety.StageFailSafe:
		return failSafePrefix
	case v.Stage == safety.StageInternalError:
		return internalErrorPrefix
	case v.Decision != safety.Deny:
		return confirmationPrefix
	}
	return ""
}

func reason(v safety.Verdict, prefix string) string {
	cats := make([]string, 0, len(v.RiskCategories))
	for _, c := range v.RiskCategories {
		cats = append(cats, string(c))
	}
	s := "[agy-safety-hook] " + prefix + v.Reason
	if len(cats) > 0 {
		s += " (" + strings.Join(cats, ", ") + "; stage " + string(v.Stage) + ")"
	}
	return s
}
