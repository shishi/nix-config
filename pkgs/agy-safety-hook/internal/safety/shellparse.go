package safety

import (
	"path/filepath"
	"strconv"
	"strings"
)

// shell コマンド文字列を、外部の shell を起動せずに単純コマンドの並びへ分解する。
// 目的は危険な兆候の抽出で、shell の完全な再現ではない。展開できない変数や
// コマンド置換は文字列のまま残し、置換の中身は別のコマンドとして解析する。

// Redirect はリダイレクト 1 つ。
type Redirect struct {
	Op     string // >, >>, <, <<, <<<, &>, >&, など
	Target string
	// Body はヒアドキュメントの本文。
	Body string
}

// Command は単純コマンド 1 つ。
type Command struct {
	Args      []string
	Assigns   []string
	Redirects []Redirect
	// Remote は ssh で別ホストへ送られるコマンド。
	Remote bool
	Host   string
	// StdinTargets は xargs のように、対象を標準入力から受け取るコマンド。
	StdinTargets bool
	// Wrapper は sudo / bash -c / ssh など、別のコマンドを包むだけのコマンド。
	Wrapper bool
	// Scope は cd の効果が及ぶ範囲。サブシェル (...)・パイプラインの各段・bash -c の中身・コマンド置換は
	// 親の後ろに "/<番号>" を足した別の範囲になり、中の cd は親の作業ディレクトリを変えない。
	Scope string
	// UnknownCwd は、シェルの作業場所と別の場所 (env -C・sudo -D の移動先) で動くコマンドとその中身。
	// その範囲で最初に現れたとき、作業場所を親から継がずに不明とする。
	UnknownCwd bool
	// Pipeline は同じパイプラインに属するコマンドに共通の番号 (0 はパイプラインではない)。
	// PipeIndex はその中の段の位置で、小さい段の出力が大きい段の入力になる。
	Pipeline  int
	PipeIndex int
	// subs はこのコマンドの語に含まれるコマンド置換・プロセス置換の中身。
	subs []string
}

// Base はコマンド名 (パスを除いた名前)。
func (c Command) Base() string {
	if len(c.Args) == 0 {
		return ""
	}
	return filepath.Base(c.Args[0])
}

// String は記録と表示用の近似の再構成。
func (c Command) String() string {
	var b strings.Builder
	if c.Remote {
		b.WriteString("[ssh " + c.Host + "] ")
	}
	for i, a := range c.Args {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(a)
	}
	for _, r := range c.Redirects {
		b.WriteString(" " + r.Op + " " + r.Target)
	}
	return b.String()
}

const maxParseDepth = 8

type tokKind int

const (
	tWord tokKind = iota
	tOp
	tRedir
)

type token struct {
	kind tokKind
	val  string
}

type lexer struct {
	s        string
	i        int
	toks     []token
	subs     []string // コマンド置換・プロセス置換の中身
	subAt    []int    // 置換を含む語のトークンの位置
	word     strings.Builder
	inWord   bool
	heredocs []int // 本文待ちのヒアドキュメントのトークン位置
	bodies   map[int]string
}

// parseState は 1 回の ParseScript で共有する番号の発行元。入れ子の解析でも番号が重ならない。
type parseState struct{ next int }

func (st *parseState) id() int {
	st.next++
	return st.next
}

func (st *parseState) child(scope string) string {
	return scope + "/" + strconv.Itoa(st.id())
}

// ParseScript は shell スクリプトを単純コマンドの並びにする。包むだけのコマンド
// (sudo, env, bash -c, ssh など) は中身を取り出して並びに加える。
func ParseScript(s string) []Command {
	var out []Command
	st := &parseState{}
	parseInto(s, 0, Command{}, st, &out)
	return out
}

// parseInto は s を解析して out に加える。parent は包んでいるコマンドで、別ホスト (Remote・Host)・
// cd の範囲 (Scope)・パイプラインの段 (Pipeline・PipeIndex) を中身へ引き継ぐ。
// コマンド置換は、それを含むコマンドの直前に、置換ごとの別の cd の範囲として加える。置換はコマンドより先に
// 実行され、その時点の作業ディレクトリを継ぎ、後ろの cd や別の置換の中の cd の影響を受けない。
func parseInto(s string, depth int, parent Command, st *parseState, out *[]Command) {
	if depth > maxParseDepth || strings.TrimSpace(s) == "" {
		return
	}
	lx := &lexer{s: s, bodies: map[int]string{}}
	lx.run()
	cmds := lx.commands(parent.Scope, st)
	for _, c := range cmds {
		c.Remote = c.Remote || parent.Remote
		c.UnknownCwd = c.UnknownCwd || parent.UnknownCwd
		if parent.Remote && c.Host == "" {
			c.Host = parent.Host
		}
		if c.Pipeline == 0 && parent.Pipeline != 0 {
			c.Pipeline, c.PipeIndex = parent.Pipeline, parent.PipeIndex
		}
		// コマンド置換の出力は引数になり、パイプラインの入力にはならない
		for _, sub := range c.subs {
			parseInto(sub, depth+1, Command{Remote: c.Remote, Host: c.Host, Scope: st.child(c.Scope), UnknownCwd: c.UnknownCwd}, st, out)
		}
		c.subs = nil
		if len(c.Args) == 0 && len(c.Redirects) == 0 {
			continue // 置換だけを持つ代入 (X=$(...))
		}
		unwrap(c, depth, st, out)
	}
}

// addSub は置換の中身を、それを含む語が入るトークンの位置とともに記録する。語は次の flush で
// len(lx.toks) の位置に入る。
func (lx *lexer) addSub(inner string) {
	lx.subs = append(lx.subs, inner)
	lx.subAt = append(lx.subAt, len(lx.toks))
}

func (lx *lexer) flush() {
	if lx.inWord {
		lx.toks = append(lx.toks, token{tWord, lx.word.String()})
		lx.word.Reset()
		lx.inWord = false
	}
}

func (lx *lexer) emit(k tokKind, v string) {
	lx.flush()
	lx.toks = append(lx.toks, token{k, v})
	if k == tRedir && (v == "<<" || v == "<<-") {
		lx.heredocs = append(lx.heredocs, len(lx.toks)-1)
	}
}

func (lx *lexer) peek(off int) byte {
	if lx.i+off < len(lx.s) {
		return lx.s[lx.i+off]
	}
	return 0
}

func (lx *lexer) run() {
	s := lx.s
	for lx.i < len(s) {
		c := s[lx.i]
		switch {
		case c == '\\':
			if lx.peek(1) == '\n' {
				lx.i += 2
				continue
			}
			if lx.i+1 < len(s) {
				lx.word.WriteByte(s[lx.i+1])
				lx.inWord = true
				lx.i += 2
			} else {
				lx.i++
			}
		case c == ' ' || c == '\t' || c == '\r':
			lx.flush()
			lx.i++
		case c == '\n':
			lx.emit(tOp, ";")
			lx.i++
			lx.readHeredocBodies()
		case c == '#' && !lx.inWord:
			for lx.i < len(s) && s[lx.i] != '\n' {
				lx.i++
			}
		case c == '\'':
			end := strings.IndexByte(s[lx.i+1:], '\'')
			if end < 0 {
				lx.word.WriteString(s[lx.i+1:])
				lx.i = len(s)
			} else {
				lx.word.WriteString(s[lx.i+1 : lx.i+1+end])
				lx.i += end + 2
			}
			lx.inWord = true
		case c == '"':
			lx.i++
			lx.inWord = true
			lx.readDouble()
		case c == '$' && lx.peek(1) == '\'':
			// $'...' は ANSI-C 形式。エスケープは近似で扱う。
			lx.i += 2
			for lx.i < len(s) && s[lx.i] != '\'' {
				if s[lx.i] == '\\' && lx.i+1 < len(s) {
					lx.word.WriteByte(unescapeANSI(s[lx.i+1]))
					lx.i += 2
					continue
				}
				lx.word.WriteByte(s[lx.i])
				lx.i++
			}
			lx.i++
			lx.inWord = true
		case c == '$' && lx.peek(1) == '(':
			lx.readDollarParen()
		case c == '$' && lx.peek(1) == '{':
			end := strings.IndexByte(s[lx.i:], '}')
			if end < 0 {
				end = len(s) - lx.i - 1
			}
			lx.word.WriteString(s[lx.i : lx.i+end+1])
			lx.i += end + 1
			lx.inWord = true
		case c == '`':
			lx.readBacktick()
		case (c == '<' || c == '>') && lx.peek(1) == '(':
			// プロセス置換
			start := lx.i
			lx.i++
			lx.addSub(lx.readBalanced())
			lx.word.WriteString(s[start:lx.i])
			lx.inWord = true
		case c == '&' || c == '|' || c == ';' || c == '(' || c == ')':
			lx.readOperator()
		case c == '<' || c == '>':
			lx.readRedirect("")
		case c >= '0' && c <= '9' && !lx.inWord && lx.isFDRedirect():
			start := lx.i
			for lx.i < len(s) && s[lx.i] >= '0' && s[lx.i] <= '9' {
				lx.i++
			}
			lx.readRedirect(s[start:lx.i])
		default:
			lx.word.WriteByte(c)
			lx.inWord = true
			lx.i++
		}
	}
	lx.flush()
}

func unescapeANSI(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	default:
		return c
	}
}

func (lx *lexer) isFDRedirect() bool {
	j := lx.i
	for j < len(lx.s) && lx.s[j] >= '0' && lx.s[j] <= '9' {
		j++
	}
	return j < len(lx.s) && (lx.s[j] == '>' || lx.s[j] == '<')
}

func (lx *lexer) readDouble() {
	s := lx.s
	for lx.i < len(s) {
		c := s[lx.i]
		switch {
		case c == '"':
			lx.i++
			return
		case c == '\\' && lx.i+1 < len(s):
			n := s[lx.i+1]
			if n == '"' || n == '\\' || n == '$' || n == '`' {
				lx.word.WriteByte(n)
			} else if n != '\n' {
				lx.word.WriteByte('\\')
				lx.word.WriteByte(n)
			}
			lx.i += 2
		case c == '$' && lx.peek(1) == '(':
			lx.readDollarParen()
		case c == '`':
			lx.readBacktick()
		default:
			lx.word.WriteByte(c)
			lx.i++
		}
	}
}

// readBalanced は lx.i が '(' を指す状態から、対応する ')' までの中身を返す。
func (lx *lexer) readBalanced() string {
	s := lx.s
	depth := 0
	start := lx.i + 1
	for lx.i < len(s) {
		c := s[lx.i]
		switch c {
		case '\\':
			lx.i += 2
			continue
		case '\'':
			if depth > 0 {
				end := strings.IndexByte(s[lx.i+1:], '\'')
				if end < 0 {
					lx.i = len(s)
					return s[start:]
				}
				lx.i += end + 2
				continue
			}
		case '"':
			if depth > 0 {
				j := lx.i + 1
				for j < len(s) && s[j] != '"' {
					if s[j] == '\\' {
						j++
					}
					j++
				}
				lx.i = j + 1
				continue
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				inner := s[start:lx.i]
				lx.i++
				return inner
			}
		}
		lx.i++
	}
	// 末尾の \ で 2 つ進めた場合に、呼び出し側が範囲外を切り出さないようにする
	if lx.i > len(s) {
		lx.i = len(s)
	}
	if start > len(s) {
		return ""
	}
	return s[start:]
}

func (lx *lexer) readDollarParen() {
	start := lx.i
	lx.i++ // '$'
	if lx.peek(1) == '(' {
		// $(( 算術 ))
		end := strings.Index(lx.s[lx.i:], "))")
		if end < 0 {
			lx.word.WriteString(lx.s[start:])
			lx.i = len(lx.s)
		} else {
			lx.word.WriteString(lx.s[start : lx.i+end+2])
			lx.i += end + 2
		}
		lx.inWord = true
		return
	}
	lx.addSub(lx.readBalanced())
	if lx.i > len(lx.s) {
		lx.i = len(lx.s)
	}
	lx.word.WriteString(lx.s[start:lx.i])
	lx.inWord = true
}

func (lx *lexer) readBacktick() {
	s := lx.s
	start := lx.i
	j := lx.i + 1
	var inner strings.Builder
	for j < len(s) && s[j] != '`' {
		if s[j] == '\\' && j+1 < len(s) {
			inner.WriteByte(s[j+1])
			j += 2
			continue
		}
		inner.WriteByte(s[j])
		j++
	}
	lx.addSub(inner.String())
	if j < len(s) {
		j++
	}
	lx.word.WriteString(s[start:j])
	lx.i = j
	lx.inWord = true
}

func (lx *lexer) readOperator() {
	s := lx.s
	two := ""
	if lx.i+1 < len(s) {
		two = s[lx.i : lx.i+2]
	}
	switch two {
	case "&&", "||", "|&", ";;":
		lx.emit(tOp, two)
		lx.i += 2
		return
	case "&>":
		lx.readRedirect("")
		return
	}
	lx.emit(tOp, string(s[lx.i]))
	lx.i++
}

func (lx *lexer) readRedirect(fd string) {
	s := lx.s
	ops := []string{"&>>", "<<<", "<<-", "&>", ">>", ">|", ">&", "<&", "<<", "<>", ">", "<"}
	for _, op := range ops {
		if strings.HasPrefix(s[lx.i:], op) {
			lx.i += len(op)
			if op == ">&" || op == "<&" {
				// 2>&1 のような fd の複製は対象を持たない
				j := lx.i
				for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '-') {
					j++
				}
				if j > lx.i {
					lx.flush()
					lx.toks = append(lx.toks, token{tRedir, fd + op + s[lx.i:j]}, token{tWord, ""})
					lx.i = j
					return
				}
			}
			lx.emit(tRedir, op)
			return
		}
	}
	lx.word.WriteByte(s[lx.i])
	lx.inWord = true
	lx.i++
}

// readHeredocBodies は改行の直後で、待っているヒアドキュメントの本文を読む。
func (lx *lexer) readHeredocBodies() {
	if len(lx.heredocs) == 0 {
		return
	}
	pending := lx.heredocs
	lx.heredocs = nil
	for _, idx := range pending {
		if idx+1 >= len(lx.toks) || lx.toks[idx+1].kind != tWord {
			continue
		}
		delim := lx.toks[idx+1].val
		var body strings.Builder
		for lx.i < len(lx.s) {
			end := strings.IndexByte(lx.s[lx.i:], '\n')
			var line string
			if end < 0 {
				line = lx.s[lx.i:]
				lx.i = len(lx.s)
			} else {
				line = lx.s[lx.i : lx.i+end]
				lx.i += end + 1
			}
			if strings.TrimLeft(line, "\t") == delim {
				break
			}
			body.WriteString(line)
			body.WriteByte('\n')
		}
		lx.bodies[idx] = body.String()
	}
}

func isAssignment(w string) bool {
	eq := strings.IndexByte(w, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := w[i]
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// commands はトークンを単純コマンドに分ける。サブシェル (...) とパイプラインの各段には
// 別の Scope を与え、パイプラインの段には Pipeline と PipeIndex を付ける。
func (lx *lexer) commands(scope string, st *parseState) []Command {
	type frame struct {
		scope string
		pipe  int // 0 はパイプラインの途中ではない
		idx   int
		start int // この ( の中の最初のコマンドの位置
	}
	var out []Command
	cur := Command{}
	ctx := frame{scope: scope}
	var stack []frame
	group := [2]int{-1, -1} // 直前に閉じた ( ... ) の中のコマンドの範囲
	next := 0               // まだコマンドに割り当てていない置換
	takeSubs := func(upto int) {
		for next < len(lx.subs) && lx.subAt[next] <= upto {
			cur.subs = append(cur.subs, lx.subs[next])
			next++
		}
	}
	emit := func() bool {
		if len(cur.Args) == 0 && len(cur.Redirects) == 0 {
			if len(cur.subs) > 0 {
				// 置換だけを持つ代入 (X=$(...)) も、置換を解析できるように残す
				out = append(out, Command{Scope: ctx.scope, subs: cur.subs})
			}
			cur = Command{}
			return false
		}
		cur.Scope = ctx.scope
		out = append(out, cur)
		cur = Command{}
		return true
	}
	// stage は直前の段 (単純コマンドか、閉じたばかりの ( ... )) をパイプラインの段にする。
	stage := func(hasCmd bool) {
		if ctx.pipe == 0 {
			return
		}
		lo, hi := group[0], group[1]
		if hasCmd {
			lo, hi = len(out)-1, len(out)
			out[lo].Scope = st.child(ctx.scope)
		}
		for k := lo; k >= 0 && k < hi; k++ {
			if out[k].Pipeline == 0 {
				out[k].Pipeline, out[k].PipeIndex = ctx.pipe, ctx.idx
			}
		}
		ctx.idx++
	}
	for i := 0; i < len(lx.toks); i++ {
		t := lx.toks[i]
		if t.kind == tWord {
			takeSubs(i)
		}
		switch t.kind {
		case tOp:
			switch t.val {
			case "(":
				emit()
				stack = append(stack, ctx)
				ctx = frame{scope: st.child(ctx.scope), start: len(out)}
				group = [2]int{-1, -1}
				continue
			case ")":
				had := emit()
				stage(had)
				if len(stack) > 0 {
					start := ctx.start
					ctx = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					group = [2]int{start, len(out)}
				}
				continue
			case "|", "|&":
				had := emit()
				if ctx.pipe == 0 {
					ctx.pipe, ctx.idx = st.id(), 0
				}
				stage(had)
			default:
				had := emit()
				stage(had)
				ctx.pipe, ctx.idx = 0, 0
			}
			group = [2]int{-1, -1}
		case tRedir:
			r := Redirect{Op: t.val}
			if i+1 < len(lx.toks) && lx.toks[i+1].kind == tWord {
				r.Target = lx.toks[i+1].val
				i++
				takeSubs(i)
			}
			if body, ok := lx.bodies[i-1]; ok {
				r.Body = body
			}
			cur.Redirects = append(cur.Redirects, r)
		case tWord:
			if len(cur.Args) == 0 && isAssignment(t.val) {
				cur.Assigns = append(cur.Assigns, t.val)
				continue
			}
			cur.Args = append(cur.Args, t.val)
		}
	}
	takeSubs(len(lx.toks))
	had := emit()
	stage(had)
	return out
}

func heredocBody(c Command) string {
	for _, r := range c.Redirects {
		if r.Body != "" {
			return r.Body
		}
		if r.Op == "<<<" {
			return r.Target
		}
	}
	return ""
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "ash": true}

// skipOpts は先頭の位置から、オプションを読み飛ばした位置を返す。withArg は値を別の語で取るオプション。
func skipOpts(args []string, i int, withArg map[string]bool) int {
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return i + 1
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return i
		}
		if withArg[a] {
			i += 2
			continue
		}
		i++
	}
	return i
}

// nested は c が包む中身を別のプロセスとして解析するときの親 (cd の範囲だけを分ける)。
func nested(c Command, st *parseState) Command {
	return Command{Remote: c.Remote, Host: c.Host, Scope: st.child(c.Scope), Pipeline: c.Pipeline, PipeIndex: c.PipeIndex, UnknownCwd: c.UnknownCwd}
}

// shellCall は sh・bash などの呼び出しで、実行するコマンドの出どころ。
type shellCall struct {
	// scripts は -c / --command で渡すスクリプト (hasScript のとき。fish は複数を順に実行する)。
	// next はシェル自身の引数の終わり (後ろは位置引数) の位置。
	scripts   []string
	next      int
	hasScript bool
	// init は fish の -C / --init-command。本体より先に同じプロセスで実行する (-c が無くても実行する)。
	init []string
	// noExec は fish の -n / --no-execute。-C も本体も実行せず、構文を調べるだけ。
	noExec bool
	// fileArg は fish に -c が無く、スクリプトファイルの位置引数 (/dev/null・script.fish) があること。
	// このとき標準入力 (ヒアドキュメント) はスクリプトへのデータで、コマンドではない。
	fileArg bool
}

// shellScript は sh・bash などの引数を読む。-o pipefail・+O extglob のように値を別の語で取るオプションと、
// --rcfile などの値を読み飛ばす。
func shellScript(args []string) shellCall {
	if filepath.Base(args[0]) == "fish" {
		return fishScript(args)
	}
	var sc shellCall
	sawC := false
	i := 1
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--":
			i++
			goto done
		case strings.HasPrefix(a, "--command="):
			sc.scripts, sc.next, sc.hasScript = []string{strings.TrimPrefix(a, "--command=")}, i+1, true
			return sc
		case a == "--command":
			sawC = true
			i++
		case a == "--rcfile" || a == "--init-file":
			i += 2
		case strings.HasPrefix(a, "--"):
			i++
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			letters := a[1:]
			if a[0] == '-' && strings.ContainsRune(letters, 'c') {
				sawC = true
			}
			// -o / -O / +o / +O は次の語を値に取る
			i += 1 + strings.Count(letters, "o") + strings.Count(letters, "O")
		default:
			goto done
		}
	}
done:
	if sawC && i < len(args) {
		sc.scripts, sc.next, sc.hasScript = []string{args[i]}, i+1, true
	}
	return sc
}

// fishShortWithArg は fish の短いオプションのうち値を取るもの (fish の getopt 定義 "+hPilNnvc:C:p:d:f:o:D:")。
var fishShortWithArg = map[byte]bool{'c': true, 'C': true, 'p': true, 'd': true, 'f': true, 'o': true, 'D': true}

// fishLongOpts は fish の長いオプションと、値を取るか。
var fishLongOpts = map[string]bool{
	"command": true, "init-command": true, "features": true, "debug": true, "debug-output": true,
	"debug-stack-frames": true, "profile": true, "profile-startup": true,
	"interactive": false, "login": false, "no-config": false, "no-execute": false, "private": false,
	"print-rusage-self": false, "print-debug-categories": false, "help": false, "version": false,
}

// fishLongOpt は getopt_long と同じく、完全一致か一意な前方一致 (--no-exe・--comm) で長いオプションの名前を返す。
func fishLongOpt(name string) (string, bool) {
	if _, ok := fishLongOpts[name]; ok {
		return name, true
	}
	found := ""
	for o := range fishLongOpts {
		if strings.HasPrefix(o, name) {
			if found != "" {
				return "", false
			}
			found = o
		}
	}
	return found, found != ""
}

// fishStdinFiles は、スクリプトファイルとして渡しても標準入力を読むパス。
var fishStdinFiles = map[string]bool{"/dev/stdin": true, "/dev/fd/0": true, "/proc/self/fd/0": true}

// fishScript は fish の引数を getopt と同じ規則で最初の位置引数 (か --) まで読む。
// fish は -c を何度でも受けて順に実行し、-n はどこにあっても何も実行させない。ただし -i (対話モード) が
// あると fish は -n を無視して実行する。
func fishScript(args []string) shellCall {
	var sc shellCall
	interactive := false
	opt := func(name, val string) {
		switch name {
		case "command":
			sc.scripts = append(sc.scripts, val)
			sc.hasScript = true
		case "init-command":
			sc.init = append(sc.init, val)
		case "no-execute":
			sc.noExec = true
		case "interactive":
			interactive = true
		}
	}
	short := map[byte]string{'c': "command", 'C': "init-command", 'n': "no-execute", 'i': "interactive"}
	i := 1
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		i++
		if strings.HasPrefix(a, "--") {
			name, val, hasVal := strings.Cut(a[2:], "=")
			full, ok := fishLongOpt(name)
			if !ok {
				continue
			}
			if fishLongOpts[full] && !hasVal {
				if i < len(args) {
					val = args[i]
				}
				i++
			}
			opt(full, val)
			continue
		}
		for j := 1; j < len(a); j++ {
			if !fishShortWithArg[a[j]] {
				opt(short[a[j]], "")
				continue
			}
			// 値を取る短いオプションは、同じ語の残り (-d3) か次の語 (-d 3) を値にする
			val := a[j+1:]
			if val == "" {
				if i < len(args) {
					val = args[i]
				}
				i++
			}
			opt(short[a[j]], val)
			break
		}
	}
	sc.noExec = sc.noExec && !interactive
	sc.next = min(i, len(args))
	// -c が無い fish は、位置引数があればスクリプトファイルを実行し、無ければ標準入力を実行する。
	// /dev/stdin などをファイルに渡したときも標準入力を実行する
	sc.fileArg = !sc.hasScript && i < len(args) && !fishStdinFiles[args[i]]
	return sc
}

func unwrap(c Command, depth int, st *parseState, out *[]Command) {
	if len(c.Args) == 0 {
		*out = append(*out, c)
		return
	}
	// inner は包まれたコマンド args を解析する。先頭の代入 (sudo GIT_DIR=x git・env GIT_DIR=x git) は
	// そのコマンドの環境変数として Assigns に入れる。chdir は包むコマンドが別の場所で動かす (env -C・sudo -D) こと。
	inner := func(args []string, chdir bool) {
		n := c
		n.Assigns = nil
		for len(args) > 0 && isAssignment(args[0]) {
			n.Assigns = append(n.Assigns, args[0])
			args = args[1:]
		}
		n.Args = args
		if chdir {
			n.Scope, n.UnknownCwd = st.child(c.Scope), true
		}
		unwrap(n, depth, st, out)
	}
	markWrapper := func(upto int) {
		w := c
		if upto < len(w.Args) {
			w.Args = w.Args[:upto]
		}
		w.Wrapper = true
		*out = append(*out, w)
	}
	args := c.Args
	switch args[0] {
	case "if", "then", "else", "elif", "do", "while", "until", "!", "{":
		// 予約語の後ろが実際のコマンド
		if len(args) > 1 {
			inner(args[1:], false)
		}
		return
	case "for", "select", "case", "in", "done", "fi", "esac", "}", "function":
		// 値の並びと区切りだけで、コマンドではない
		return
	}
	switch c.Base() {
	case "sudo", "doas", "run0":
		i := skipOpts(args, 1, map[string]bool{"-u": true, "-g": true, "-C": true, "-D": true, "--chdir": true, "-h": true, "-p": true, "-r": true, "-t": true, "-U": true, "-T": true})
		chdir := false
		for _, a := range args[1:i] {
			if a == "--chdir" || strings.HasPrefix(a, "--chdir=") || !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.ContainsRune(a, 'D') {
				chdir = true
			}
		}
		if i < len(args) {
			inner(args[i:], chdir)
			return
		}
	case "env":
		i := 1
		chdir := false
		for i < len(args) {
			a := args[i]
			if a == "--chdir" || strings.HasPrefix(a, "--chdir=") || strings.HasPrefix(a, "-C") {
				chdir = true
			}
			switch {
			case a == "-u" || a == "-C" || a == "--unset" || a == "--chdir":
				i += 2
			case a == "-S" || a == "--split-string":
				if i+1 < len(args) {
					n := nested(c, st)
					n.UnknownCwd = n.UnknownCwd || chdir
					parseInto(strings.Join(args[i+1:], " "), depth+1, n, st, out)
				}
				return
			case strings.HasPrefix(a, "-"):
				i++
			default:
				// 代入 (GIT_DIR=x) はコマンドの環境変数として inner が Assigns に入れる
				inner(args[i:], chdir)
				return
			}
		}
	case "command", "builtin", "exec", "nohup", "time", "noglob", "unbuffer", "setsid":
		i := skipOpts(args, 1, nil)
		if c.Base() == "command" && len(args) > 1 && (args[1] == "-v" || args[1] == "-V") {
			break
		}
		if i < len(args) {
			inner(args[i:], false)
			return
		}
	case "nice":
		i := skipOpts(args, 1, map[string]bool{"-n": true, "--adjustment": true})
		if i < len(args) {
			inner(args[i:], false)
			return
		}
	case "ionice":
		i := skipOpts(args, 1, map[string]bool{"-c": true, "-n": true, "-p": true, "-P": true, "-u": true})
		if i < len(args) {
			inner(args[i:], false)
			return
		}
	case "stdbuf":
		i := skipOpts(args, 1, map[string]bool{"-i": true, "-o": true, "-e": true})
		if i < len(args) {
			inner(args[i:], false)
			return
		}
	case "timeout":
		i := skipOpts(args, 1, map[string]bool{"-s": true, "-k": true, "--signal": true, "--kill-after": true})
		if i+1 < len(args) {
			inner(args[i+1:], false)
			return
		}
	case "xargs":
		i := skipOpts(args, 1, map[string]bool{"-I": true, "-n": true, "-P": true, "-L": true, "-l": true, "-d": true, "-E": true, "-e": true, "-s": true, "-a": true, "--delimiter": true, "--max-args": true, "--max-procs": true, "--arg-file": true})
		if i < len(args) {
			n := c
			n.Args = args[i:]
			n.Assigns = nil
			n.StdinTargets = true
			unwrap(n, depth, st, out)
			return
		}
	case "eval":
		// eval は今の shell で実行するので、cd の範囲は分けない
		parseInto(strings.Join(args[1:], " "), depth+1, c, st, out)
		return
	case "nix":
		if len(args) > 1 && (args[1] == "develop" || args[1] == "shell") {
			for i := 2; i < len(args); i++ {
				if args[i] == "-c" || args[i] == "--command" {
					markWrapper(i)
					if i+1 < len(args) {
						inner(args[i+1:], false)
					}
					return
				}
			}
		}
	case "direnv":
		if len(args) > 3 && args[1] == "exec" {
			markWrapper(3)
			inner(args[3:], false)
			return
		}
	case "ssh":
		withArg := map[string]bool{"-b": true, "-c": true, "-D": true, "-E": true, "-e": true, "-F": true, "-I": true, "-i": true, "-J": true, "-L": true, "-l": true, "-m": true, "-O": true, "-o": true, "-p": true, "-Q": true, "-R": true, "-S": true, "-W": true, "-w": true, "-B": true}
		i := skipOpts(args, 1, withArg)
		if i < len(args) {
			host := args[i]
			markWrapper(i + 1)
			remote := strings.Join(args[i+1:], " ")
			if remote == "" {
				remote = heredocBody(c)
			}
			parent := nested(c, st)
			parent.Remote, parent.Host = true, host
			parseInto(remote, depth+1, parent, st, out)
			return
		}
	}
	if shells[c.Base()] {
		sc := shellScript(args)
		if sc.noExec {
			// fish -n は何も実行しない
			markWrapper(len(args))
			return
		}
		if sc.hasScript || len(sc.init) > 0 {
			// 初期化のスクリプトの cd は本体 (-c の文字列か、標準入力のヒアドキュメント) にも及ぶので、
			// 同じ範囲で先に解析する。スクリプトファイルの中身は読まず、そのときの標準入力はデータとして扱う
			n := nested(c, st)
			scripts := sc.scripts
			if sc.hasScript {
				markWrapper(sc.next)
			} else {
				markWrapper(len(args))
				if !sc.fileArg {
					scripts = []string{heredocBody(c)}
				}
			}
			for _, s := range append(sc.init, scripts...) {
				parseInto(s, depth+1, n, st, out)
			}
			return
		}
		if body := heredocBody(c); body != "" && !sc.fileArg {
			markWrapper(len(args))
			parseInto(body, depth+1, nested(c, st), st, out)
			return
		}
	}
	*out = append(*out, c)
}
