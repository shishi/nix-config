package safety

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 判定の記録は fast path 以外 (cache・context_review・fail_safe・ask・deny・エラー) だけを
// JSONL で残す。fast path ではディスクに触れない (待ち時間を増やさないため)。
// max_bytes を超えたら <path>.1 へ回して新しいファイルに書く。

// Event は記録 1 件。
type Event struct {
	Time           string         `json:"time"`
	ConversationID string         `json:"conversation_id,omitempty"`
	Tool           string         `json:"tool"`
	Stage          Stage          `json:"stage"`
	Decision       Decision       `json:"decision"`
	RiskCategories []RiskCategory `json:"risk_categories,omitempty"`
	Reason         string         `json:"reason,omitempty"`
	Action         string         `json:"action,omitempty"`
	Cwd            string         `json:"cwd,omitempty"`
	LatencyMS      float64        `json:"latency_ms"`
	Error          string         `json:"error,omitempty"`
}

type redactRule struct {
	re   *regexp.Regexp
	repl string
}

var (
	redactOnce  sync.Once
	redactRules []redactRule
)

func initRedact() {
	for _, r := range []struct{ pattern, repl string }{
		// 秘密鍵。切り詰めで END 行を失った断片は、BEGIN 行から後ろをすべて伏せる
		{`-----BEGIN [A-Z ]*PRIVATE KEY-----(?:[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----|[\s\S]*)`, "[REDACTED_PRIVATE_KEY]"},
		// 引用符で囲んだ鍵の値 ("password": {...}・'token': '...') は redactQuotedKeyValues が構造をたどって伏せる。
		// ここでは JSON 文字列の中にさらに符号化した JSON の秘密 (\"password\": \"...\") だけを扱う
		{`(?i)(\\["']` + secretKeyPattern + `\\["']\s*:\s*)(\\"(?:[^\\]|\\[^"])*\\")`, `${1}\"[REDACTED]\"`},
		// URL に埋め込んだ認証情報 (scheme://user:pass@host)
		{`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s:@'"]+:[^/\s@'"]+@`, "${1}[REDACTED]@"},
		// curl・wget などの -u user:pass・--user user:pass・--user=user:pass
		{`(^|\s)(-u|--user|--proxy-user)(\s+|=)(['"]?)[^\s:'"]*:[^\s'"]+`, "${1}${2}${3}${4}[REDACTED]"},
		// Authorization・X-API-Key などの HTTP ヘッダー
		{`(?i)\b((?:proxy-)?authorization|x-api-key|api-key|x-auth-token|private-token|cookie)\s*:\s*(?:(?:bearer|basic|token|digest|negotiate)\s+)?[^\s'"]+`, "${1}: [REDACTED]"},
		{`(?i)\b(bearer|token|basic)\s+[A-Za-z0-9._~+/=-]{8,}`, "[REDACTED]"},
		// 引用符の無い値は、JSON に埋め込んだ文字列の改行・タブ・引用符の符号 (\n・\t・\") の手前で止める
		// (次の行の鍵まで伏せない)
		{`(?i)\b(` + secretKeyPattern + `)\s*[=:]\s*("[^"]*"|'[^']*'|(?:[^\s"'\\]|\\[^nrt"])+)`, "${1}=[REDACTED]"},
		{`\bsk-[A-Za-z0-9_-]{16,}`, "[REDACTED]"},
		{`\bgh[pousr]_[A-Za-z0-9]{20,}`, "[REDACTED]"},
		{`\bgithub_pat_[A-Za-z0-9_]{20,}`, "[REDACTED]"},
		{`\bxox[abprs]-[A-Za-z0-9-]{10,}`, "[REDACTED]"},
		{`\bAKIA[0-9A-Z]{16}\b`, "[REDACTED]"},
		{`\bAGE-SECRET-KEY-1[0-9A-Z]{20,}`, "[REDACTED]"},
		{`\bglpat-[A-Za-z0-9_-]{20,}`, "[REDACTED]"},
	} {
		redactRules = append(redactRules, redactRule{regexp.MustCompile(r.pattern), r.repl})
	}
}

// secretKeyPattern は、値が秘密になる鍵・変数の名前 (DB_PASSWORD・client_secret・apiKey など)。
const secretKeyPattern = `[A-Za-z0-9_-]*(?:api[_-]?key|access[_-]?key|private[_-]?key|session[_-]?key|token|secret|password|passwd|pwd|credential|authorization|cookie)[A-Za-z0-9_-]*`

// secretKeyName は構造化データの鍵の名前が秘密を表すかを判定する。
var secretKeyName = regexp.MustCompile(`(?i)^` + secretKeyPattern + `$`)

// Redact は判定役・記録・キャッシュへ渡す文字列から、よくある秘密の形を伏せる。
// 文字列全体が前後の空白を除いて JSON 文字列リテラル ("{\"password\": 1}" のように本文を符号化したもの) なら、
// 復号した本文を伏せてから符号化し直す (符号化したままでは改行や引用符の形が規則に合わない)。
func Redact(s string) string {
	if inner, ok := decodeJSONStringLiteral(s); ok {
		if red := Redact(inner); red != inner {
			return encodeJSONString(red)
		}
		return s
	}
	redactOnce.Do(initRedact)
	s = redactYAMLBlocks(s)
	s = redactQuotedKeyValues(s, '"')
	s = redactQuotedKeyValues(s, '\'')
	for _, r := range redactRules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// decodeJSONStringLiteral は s 全体が前後の空白 (json.Encoder が付ける末尾の改行など) を除いて
// 1 つの JSON 文字列リテラルなら、その中身を返す。
func decodeJSONStringLiteral(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	var inner string
	if json.Unmarshal([]byte(s), &inner) != nil {
		return "", false
	}
	return inner, true
}

func encodeJSONString(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

const redactedValue = `"[REDACTED]"`

// redactQuotedKeyValues は、引用符 quote で囲んだ秘密を表す鍵 ("password"・'token' など) に続く値を、
// 型 (文字列・数値・真偽値・null・配列・オブジェクト) と入れ子の深さを問わず丸ごと伏せる。
// 文字列リテラルとエスケープを読み飛ばしながら前から走査するので、値の文字列の中の ] や } で止まらない。
// 引用符の種類ごとに走査を分け、もう一方の引用符 (英文の ' など) で文字列の境界を見誤らないようにする。
func redactQuotedKeyValues(s string, quote byte) string {
	if !strings.ContainsRune(s, rune(quote)) {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		switch s[i] {
		case '\\':
			// 文字列の外のエスケープ (\" など) は引用符として数えない
			i += 2
			continue
		case quote:
		default:
			i++
			continue
		}
		end, ok := quotedEnd(s, i, quote, true)
		if !ok {
			i++
			continue
		}
		colon := skipSpaces(s, end)
		if colon >= len(s) || s[colon] != ':' || !secretKeyName.MatchString(s[i+1:end-1]) {
			i = end
			continue
		}
		start := skipSpaces(s, colon+1)
		stop := valueEnd(s, start, quote)
		if stop == start {
			i = end
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(redactedValue)
		last, i = stop, stop
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// quotedEnd は s[i] の引用符で始まる文字列リテラルの、閉じ引用符の次の位置を返す。
// singleLine なら改行の前に閉じない引用符はリテラルとみなさない (英文の ' や切り詰めた断片)。
func quotedEnd(s string, i int, quote byte, singleLine bool) (int, bool) {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case quote:
			return j + 1, true
		case '\n':
			if singleLine {
				return 0, false
			}
		}
	}
	return 0, false
}

func skipSpaces(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

// valueEnd は s[start] から始まる値の終わりの位置を返す。配列・オブジェクトは文字列リテラルを読み飛ばしながら
// 括弧の対応をたどり、閉じていなければ (切り詰めた断片) 末尾までを値とする。
func valueEnd(s string, start int, quote byte) int {
	if start >= len(s) {
		return start
	}
	switch s[start] {
	case quote:
		if end, ok := quotedEnd(s, start, quote, false); ok {
			return end
		}
		return len(s)
	case '{', '[':
		depth := 0
		for j := start; j < len(s); j++ {
			switch s[j] {
			case quote:
				end, ok := quotedEnd(s, j, quote, false)
				if !ok {
					return len(s)
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1
				}
			}
		}
		return len(s)
	}
	j := start
	for j < len(s) && !strings.ContainsRune(",}]) \t\r\n", rune(s[j])) {
		j++
	}
	return j
}

// yamlBlockHead は YAML のブロックスカラー (password: | や token: >-) で始まる、秘密を表す鍵の行。
var yamlBlockHead = regexp.MustCompile(`(?i)^([ \t]*(?:- +)?)(["']?` + secretKeyPattern + `["']?[ \t]*:)[ \t]*[|>][0-9+-]*[ \t]*(?:#.*)?$`)

// redactYAMLBlocks は、秘密を表す鍵の YAML のブロックスカラーの本文 (鍵の行より深く字下げした後続の行と空行) を伏せる。
// 正規表現 (RE2) は字下げの後方参照を書けないので、行ごとに調べる。
func redactYAMLBlocks(s string) string {
	if !strings.ContainsAny(s, "|>") {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		m := yamlBlockHead.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if m == nil {
			out = append(out, lines[i])
			continue
		}
		out = append(out, m[1]+m[2]+` "[REDACTED]"`)
		indent := len(m[1])
		for i+1 < len(lines) {
			next := lines[i+1]
			if strings.TrimSpace(next) != "" && len(next)-len(strings.TrimLeft(next, " \t")) <= indent {
				break
			}
			i++
		}
	}
	return strings.Join(out, "\n")
}

// RedactValue は JSON にできる値の中の文字列をすべて Redact し、秘密を表す鍵 (password など) の
// 値を、型 (数値・真偽値・配列・入れ子のオブジェクト) を問わず伏せた写しを返す。
func RedactValue(v any) any {
	switch x := v.(type) {
	case string:
		return Redact(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if secretKeyName.MatchString(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = RedactValue(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = RedactValue(e)
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, e := range x {
			out[i] = Redact(e)
		}
		return out
	}
	return v
}

// Logger は判定の記録先。
type Logger struct {
	Path     string
	MaxBytes int64
}

// Write は 1 件追記する。失敗しても判定は止めない。
func (l Logger) Write(e Event) error {
	if l.Path == "" {
		return nil
	}
	if e.Time == "" {
		e.Time = time.Now().Format(time.RFC3339Nano)
	}
	// 切り詰めで秘密の形が崩れないよう、伏せてから切り詰める
	e.Action = truncateUTF8(Redact(e.Action), 2000)
	e.Reason = Redact(e.Reason)
	e.Error = Redact(e.Error)
	e.Cwd = Redact(e.Cwd)
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(l.Path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if st, err := os.Stat(l.Path); err == nil && l.MaxBytes > 0 && st.Size()+int64(len(line)) > l.MaxBytes {
		if err := os.Rename(l.Path, l.Path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// Stats は記録の集計。
type Stats struct {
	Events     int                      `json:"events"`
	ByStage    map[Stage]int            `json:"by_stage"`
	ByDecision map[Decision]int         `json:"by_decision"`
	ByCategory map[RiskCategory]int     `json:"by_category"`
	Latency    map[Stage]LatencySummary `json:"latency_ms_by_stage"`
	Errors     int                      `json:"errors"`
	Files      []string                 `json:"files"`
	latencies  map[Stage][]float64
}

// LatencySummary は所要時間の要約。
type LatencySummary struct {
	Count  int     `json:"count"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	Max    float64 `json:"max"`
}

// NewStats は件数 0 の集計を返す。
func NewStats() Stats {
	return Stats{ByStage: map[Stage]int{}, ByDecision: map[Decision]int{}, ByCategory: map[RiskCategory]int{}, Latency: map[Stage]LatencySummary{}, Files: []string{}, latencies: map[Stage][]float64{}}
}

// ReadStats は記録 (と回転済みの .1) を集計する。どちらのファイルも無ければ件数 0 の集計と
// os.ErrNotExist を返す。ファイルはあるのに開けない・読めない場合はその失敗を返す。
func ReadStats(path string) (Stats, error) {
	st := NewStats()
	found := false
	for _, p := range []string{path + ".1", path} {
		f, err := os.Open(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return st, err
		}
		found = true
		st.Files = append(st.Files, p)
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 16<<20)
		for sc.Scan() {
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				continue
			}
			st.Events++
			st.ByStage[e.Stage]++
			st.ByDecision[e.Decision]++
			for _, c := range e.RiskCategories {
				st.ByCategory[c]++
			}
			if e.Error != "" {
				st.Errors++
			}
			st.latencies[e.Stage] = append(st.latencies[e.Stage], e.LatencyMS)
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return st, fmt.Errorf("read %s: %w", p, err)
		}
	}
	for stage, xs := range st.latencies {
		st.Latency[stage] = Summarize(xs)
	}
	if !found {
		return st, os.ErrNotExist
	}
	return st, nil
}

// Summarize は中央値・p95・最大を返す。
func Summarize(xs []float64) LatencySummary {
	if len(xs) == 0 {
		return LatencySummary{}
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	pct := func(p float64) float64 {
		idx := int(p*float64(len(s)-1) + 0.5)
		return s[idx]
	}
	return LatencySummary{Count: len(s), Median: pct(0.5), P95: pct(0.95), Max: s[len(s)-1]}
}
