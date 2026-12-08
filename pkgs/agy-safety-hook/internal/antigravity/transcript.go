package antigravity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shishi/nix-config/pkgs/agy-safety-hook/internal/safety"
)

// Antigravity の会話記録 (JSONL) から、判定役に渡す材料だけを取り出す。
//   - USER_INPUT: 利用者の発言。承認と撤回は会話のどこにあっても有効なので全部残す。
//   - PLANNER_RESPONSE の tool_calls: エージェントのこれまでの呼び出しの要約。
//
// ツールの結果 (GENERIC)、アシスタントの文章、SYSTEM_MESSAGE は渡さない。
// ツールの結果に紛れ込んだ指示で判定役が操られないようにするため。

const maxToolCallBytes = 500

type transcriptLine struct {
	Type      string          `json:"type"`
	Source    string          `json:"source"`
	Content   json.RawMessage `json:"content"`
	ToolCalls json.RawMessage `json:"tool_calls"`
}

type toolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// ReadTranscript は会話記録を読み、最後に lastUserInput (フックに渡された最新の発言) を足す。
// 会話記録への書き込みはフックの呼び出しより遅れることがあるため、最新の発言が記録の最後と
// 違えば必ず足す (新しい承認や撤回を見落とさないため)。読み取りの失敗は err で返し、
// それまでに読めた分と lastUserInput は返す。
func ReadTranscript(path, lastUserInput string) (safety.TranscriptContext, error) {
	var tc safety.TranscriptContext
	var err error
	if path != "" {
		f, openErr := os.Open(path)
		if openErr != nil {
			err = fmt.Errorf("read transcript: %w", openErr)
		} else {
			tc, err = parseTranscript(f)
			f.Close()
		}
	}
	if last := CleanUserInput(lastUserInput); last != "" {
		if n := len(tc.UserRequests); n == 0 || tc.UserRequests[n-1] != last {
			tc.UserRequests = append(tc.UserRequests, last)
		}
	}
	return tc, err
}

// TranscriptLoader は safety.Options.TranscriptLoader に渡す、必要になったときだけ読む関数。
func TranscriptLoader(path, lastUserInput string) func() (safety.TranscriptContext, error) {
	return func() (safety.TranscriptContext, error) { return ReadTranscript(path, lastUserInput) }
}

func parseTranscript(r io.Reader) (safety.TranscriptContext, error) {
	var tc safety.TranscriptContext
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	for sc.Scan() {
		var l transcriptLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			// 書き込み途中・壊れた行で以降を失わないよう読み続け、撤回の発言を見落としうることは
			// Incomplete で伝える (許可を再利用しない)
			if len(strings.TrimSpace(sc.Text())) > 0 {
				tc.Incomplete = true
			}
			continue
		}
		switch l.Type {
		case "USER_INPUT":
			if l.Source != "" && !strings.HasPrefix(l.Source, "USER") {
				continue
			}
			if s := CleanUserInput(rawString(l.Content)); s != "" {
				tc.UserRequests = append(tc.UserRequests, s)
			}
		case "PLANNER_RESPONSE":
			tc.ToolCalls = append(tc.ToolCalls, summarizeToolCalls(l.ToolCalls)...)
		}
	}
	if err := sc.Err(); err != nil {
		return tc, fmt.Errorf("read transcript: %w", err)
	}
	return tc, nil
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// CleanUserInput は <USER_REQUEST> の包みを外し、付随する <ADDITIONAL_METADATA> などを除く。
func CleanUserInput(s string) string {
	if i := strings.Index(s, "<USER_REQUEST>"); i >= 0 {
		rest := s[i+len("<USER_REQUEST>"):]
		if j := strings.LastIndex(rest, "</USER_REQUEST>"); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimSpace(rest)
	}
	for _, tag := range []string{"ADDITIONAL_METADATA", "EPHEMERAL_MESSAGE", "SYSTEM_REMINDER"} {
		for {
			open := strings.Index(s, "<"+tag+">")
			if open < 0 {
				break
			}
			close := strings.Index(s[open:], "</"+tag+">")
			if close < 0 {
				s = s[:open]
				break
			}
			s = s[:open] + s[open+close+len(tag)+3:]
		}
	}
	return strings.TrimSpace(s)
}

func summarizeToolCalls(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var calls []toolCall
	if err := json.Unmarshal(raw, &calls); err != nil {
		// 文字列として二重に符号化されている場合
		var s string
		if json.Unmarshal(raw, &s) != nil || json.Unmarshal([]byte(s), &calls) != nil {
			return nil
		}
	}
	var out []string
	for _, c := range calls {
		// 本文の中の秘密 ("password": "...") は、JSON に埋め込んで引用符を符号化する前に伏せる
		args, _ := decodeToolArgs(c.Args)
		b, _ := json.Marshal(safety.RedactValue(args))
		// 切り詰めで秘密の形 (秘密鍵の END 行など) が崩れないよう、伏せてから切り詰める
		line := safety.Redact(c.Name + " " + string(b))
		if len(line) > maxToolCallBytes {
			line = truncateUTF8(line, maxToolCallBytes) + "…"
		}
		out = append(out, line)
	}
	return out
}

// contentArgs は書き込む本文・置換の前後の引数。JSON に見えても中身は解かず、文字列のまま持つ
// (数値の精度や空白を変えると、違う本文が同じ再利用の鍵になる)。
var contentArgs = map[string]bool{
	"codecontent": true, "content": true, "targetcontent": true, "replacementcontent": true, "target": true, "replacement": true,
}

func isContentArg(key string) bool {
	return contentArgs[strings.ToLower(strings.ReplaceAll(key, "_", ""))]
}

// decodeArg は引数 key の値 v の二重の符号化を戻す。本文の引数は JSON 文字列の包みだけを外す。
func decodeArg(key string, v any) any {
	if isContentArg(key) {
		if s, ok := v.(string); ok && len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			var inner string
			if json.Unmarshal([]byte(s), &inner) == nil {
				return inner
			}
		}
		return v
	}
	return DecodeNested(v)
}

// DecodeNested は "\"...\"" のように JSON 文字列として符号化された値を戻す。
func DecodeNested(v any) any {
	s, ok := v.(string)
	if !ok || len(s) < 2 {
		return v
	}
	if s[0] == '"' && s[len(s)-1] == '"' {
		var inner string
		if json.Unmarshal([]byte(s), &inner) == nil {
			return inner
		}
	}
	if (s[0] == '[' && s[len(s)-1] == ']') || (s[0] == '{' && s[len(s)-1] == '}') {
		var inner any
		if json.Unmarshal([]byte(s), &inner) == nil {
			return inner
		}
	}
	return v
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
