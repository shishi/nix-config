package safety

import (
	"reflect"
	"strings"
	"testing"
)

func argsOf(cmds []Command) [][]string {
	var out [][]string
	for _, c := range cmds {
		if c.Wrapper {
			continue
		}
		out = append(out, c.Args)
	}
	return out
}

func TestParseScriptSplitsChainsAndPipes(t *testing.T) {
	got := argsOf(ParseScript("a 1 && b 'x y' || c \"q\\\"z\"; d | e |& f\ng & h"))
	want := [][]string{{"a", "1"}, {"b", "x y"}, {"c", "q\"z"}, {"d"}, {"e"}, {"f"}, {"g"}, {"h"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseScriptRedirectsAndAssignments(t *testing.T) {
	cmds := ParseScript("FOO=1 BAR=2 make all > out.log 2>&1 < in.txt >> app.log")
	if len(cmds) != 1 {
		t.Fatalf("got %d commands", len(cmds))
	}
	c := cmds[0]
	if !reflect.DeepEqual(c.Assigns, []string{"FOO=1", "BAR=2"}) || !reflect.DeepEqual(c.Args, []string{"make", "all"}) {
		t.Fatalf("unexpected %+v", c)
	}
	var ops []string
	for _, r := range c.Redirects {
		ops = append(ops, r.Op+r.Target)
	}
	if strings.Join(ops, ",") != ">out.log,2>&1,<in.txt,>>app.log" {
		t.Fatalf("redirects %v", ops)
	}
}

func TestParseScriptSubstitutionsAndSubshells(t *testing.T) {
	got := argsOf(ParseScript("echo $(whoami) `hostname` && (cd x; ls) && cat <(sort f)"))
	// 置換は、それを含むコマンドより先に実行されるので直前に並ぶ
	want := [][]string{{"whoami"}, {"hostname"}, {"echo", "$(whoami)", "`hostname`"}, {"cd", "x"}, {"ls"}, {"sort", "f"}, {"cat", "<(sort f)"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseScriptUnwrapsPrefixes(t *testing.T) {
	cases := map[string][]string{
		"sudo -u root -E rm -rf x":          {"rm", "-rf", "x"},
		"env -i FOO=1 command nohup ls -la": {"ls", "-la"},
		"timeout -s KILL 10s git status":    {"git", "status"},
		"xargs -n1 -I{} rm {}":              {"rm", "{}"},
		"bash -c 'git push -f'":             {"git", "push", "-f"},
		"fish -c 'ls ~'":                    {"ls", "~"},
		"sh -ec \"echo hi\"":                {"echo", "hi"},
		"nice -n 10 ionice -c3 du -sh .":    {"du", "-sh", "."},
	}
	for in, want := range cases {
		got := argsOf(ParseScript(in))
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
}

func TestParseScriptSSHRemote(t *testing.T) {
	cmds := ParseScript("ssh -p 22 -i key.pem host 'cd /srv && rm -rf app'")
	var remote []string
	for _, c := range cmds {
		if c.Remote {
			if c.Host != "host" {
				t.Fatalf("host %q", c.Host)
			}
			remote = append(remote, strings.Join(c.Args, " "))
		}
	}
	if !reflect.DeepEqual(remote, []string{"cd /srv", "rm -rf app"}) {
		t.Fatalf("remote %v", remote)
	}
}

func TestParseScriptHeredocBodyNotParsedForPlainCommands(t *testing.T) {
	got := argsOf(ParseScript("cat <<'EOF' > notes.md\nrm -rf / is dangerous\nEOF\necho done"))
	want := [][]string{{"cat"}, {"echo", "done"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseScriptCommentsAndContinuations(t *testing.T) {
	got := argsOf(ParseScript("ls \\\n  -la # list files\n# whole line\npwd"))
	want := [][]string{{"ls", "-la"}, {"pwd"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseScriptScopesAndPipelines(t *testing.T) {
	cmds := ParseScript("a | b |& c; (d; e) | f && g")
	byName := map[string]Command{}
	for _, c := range cmds {
		byName[c.Args[0]] = c
	}
	if byName["a"].Pipeline == 0 || byName["a"].Pipeline != byName["b"].Pipeline || byName["b"].Pipeline != byName["c"].Pipeline {
		t.Fatalf("a|b|c not one pipeline: %+v", cmds)
	}
	if byName["a"].PipeIndex != 0 || byName["b"].PipeIndex != 1 || byName["c"].PipeIndex != 2 {
		t.Fatalf("pipe indexes: %+v", cmds)
	}
	// ( d; e ) | f: サブシェルの中は前の段、f は後の段
	if byName["d"].Pipeline == 0 || byName["d"].Pipeline != byName["f"].Pipeline || byName["d"].Pipeline == byName["a"].Pipeline || byName["e"].PipeIndex != 0 || byName["f"].PipeIndex != 1 {
		t.Fatalf("group stage: %+v", cmds)
	}
	if byName["g"].Pipeline != 0 || byName["g"].Scope != "" {
		t.Fatalf("g is a plain command in the top scope: %+v", byName["g"])
	}
	// サブシェルとパイプラインの段は、それぞれ親と別の cd の範囲
	if byName["d"].Scope == "" || byName["d"].Scope != byName["e"].Scope || byName["a"].Scope == "" || byName["a"].Scope == byName["b"].Scope {
		t.Fatalf("scopes: %+v", cmds)
	}
}

func TestParseScriptShellOptionArguments(t *testing.T) {
	cases := map[string][]string{
		"bash -euo pipefail -c 'rm -rf x'":    {"rm", "-rf", "x"},
		"bash -O extglob -c 'ls'":             {"ls"},
		"bash +O extglob -o pipefail -c 'ls'": {"ls"},
		"bash --rcfile /dev/null -c 'ls'":     {"ls"},
		"sh -c -- 'ls'":                       {"ls"},
		"bash -c 'ls' arg0 arg1":              {"ls"},
	}
	for in, want := range cases {
		got := argsOf(ParseScript(in))
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
	// fish の -C は本体より先に実行するスクリプト
	if got := argsOf(ParseScript("fish -C 'set x 1' -c 'ls'")); !reflect.DeepEqual(got, [][]string{{"set", "x", "1"}, {"ls"}}) {
		t.Errorf("fish -C: %v", got)
	}
	// -C は bash では値を取らない (noclobber)
	if got := argsOf(ParseScript("bash -Cc 'ls'")); len(got) != 1 || !reflect.DeepEqual(got[0], []string{"ls"}) {
		t.Errorf("bash -Cc: %v", got)
	}
}

func TestParseScriptTrailingBackslashDoesNotPanic(t *testing.T) {
	for _, in := range []string{"cat <(ls \\", "echo $(ls \\", "x >(y \\", "a \\", "$'\\", "\"\\", "`\\"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q panicked: %v", in, r)
				}
			}()
			ParseScript(in)
		}()
	}
}
