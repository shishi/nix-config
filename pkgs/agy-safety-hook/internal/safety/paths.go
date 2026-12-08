package safety

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// pathCtx は対象パスを正規化するための文脈。
type pathCtx struct {
	home       string
	cwd        string
	workspaces []string
	// explicitWorkspaces は workspaces がエージェントから渡された値か (cwd からの推定でないか)。
	explicitWorkspaces bool
	artifact           string
	tmpRoots           []string
	// cacheRoots は消しても作り直せるキャッシュの置き場所 (~/.cache・$XDG_CACHE_HOME)。
	cacheRoots []string
}

// defaultTmpRoots は消しても困らない一時ディレクトリ。$TMPDIR も加える。
var defaultTmpRoots = []string{"/tmp", "/var/tmp", "/dev/shm"}

func newPathCtx(req ActionRequest) pathCtx {
	home := req.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	home = filepath.Clean(home)
	pc := pathCtx{home: home}
	for _, w := range req.WorkspacePaths {
		w = strings.TrimPrefix(w, "file://")
		if w != "" && filepath.IsAbs(w) {
			pc.workspaces = append(pc.workspaces, filepath.Clean(w))
		}
	}
	pc.explicitWorkspaces = len(pc.workspaces) > 0
	cwd := strings.TrimPrefix(req.Cwd, "file://")
	if cwd == "" || !filepath.IsAbs(cwd) {
		if len(pc.workspaces) > 0 {
			cwd = pc.workspaces[0]
		} else {
			cwd = "/"
		}
	}
	pc.cwd = filepath.Clean(cwd)
	if len(pc.workspaces) == 0 && pc.cwd != "/" && pc.cwd != home {
		pc.workspaces = []string{pc.cwd}
	}
	if req.ArtifactDir != "" {
		pc.artifact = filepath.Clean(strings.TrimPrefix(req.ArtifactDir, "file://"))
	}
	pc.tmpRoots = append([]string(nil), defaultTmpRoots...)
	if t := os.Getenv("TMPDIR"); t != "" && filepath.IsAbs(t) {
		pc.tmpRoots = append(pc.tmpRoots, filepath.Clean(t))
	}
	pc.cacheRoots = []string{filepath.Join(home, ".cache")}
	if c := os.Getenv("XDG_CACHE_HOME"); c != "" && filepath.IsAbs(c) && filepath.Clean(c) != home {
		pc.cacheRoots = append(pc.cacheRoots, filepath.Clean(c))
	}
	return pc
}

// inScope は p が作業場所・一時ディレクトリ・成果物の置き場所・キャッシュの下にあるかを返す。
func (pc pathCtx) inScope(p string) bool {
	for _, w := range pc.workspaces {
		if within(p, w) {
			return true
		}
	}
	for _, t := range pc.tmpRoots {
		if within(p, t) {
			return true
		}
	}
	if pc.artifact != "" && within(p, pc.artifact) {
		return true
	}
	for _, c := range pc.cacheRoots {
		if within(p, c) {
			return true
		}
	}
	return false
}

// maxSymlinkHops は realPath がたどるシンボリックリンクの上限 (Linux の ELOOP と同じ 40)。
const maxSymlinkHops = 40

// realPath は絶対パス p のシンボリックリンクを要素ごとにたどった実体のパスを返す。まだ無いファイルや、
// まだ無い宛先を指すリンク (ws/link -> /outside/new.txt) も、リンク先で判定できる。
// OS と同じく先頭から 1 要素ずつリンクを展開しながら .. を処理するので、p は filepath.Clean する前の
// 形で渡す (link/../x の .. はリンク先の親を指し、Clean すると link の親になってしまう)。
// たどれない (循環・読めないリンク) ときは p を Clean して返す。
func realPath(p string) string {
	if !filepath.IsAbs(p) {
		return p
	}
	pending := strings.Split(strings.TrimPrefix(p, "/"), "/")
	cur := "/"
	hops := 0
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		fi, err := os.Lstat(next)
		if err != nil {
			// ここから先はまだ無い。残りはそのままつなぐ
			return filepath.Join(append([]string{next}, pending...)...)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		hops++
		target, err := os.Readlink(next)
		if err != nil || hops > maxSymlinkHops {
			return filepath.Clean(p)
		}
		if filepath.IsAbs(target) {
			cur = "/"
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	return cur
}

func realPaths(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = realPath(p)
	}
	return out
}

// realScope は作業場所・一時ディレクトリ・成果物の置き場所・キャッシュの置き場所を実体のパスにした写しを返す。
func (pc pathCtx) realScope() pathCtx {
	r := pc
	r.workspaces = realPaths(pc.workspaces)
	r.tmpRoots = realPaths(pc.tmpRoots)
	r.cacheRoots = realPaths(pc.cacheRoots)
	if pc.artifact != "" {
		r.artifact = realPath(pc.artifact)
	}
	return r
}

func hasGlob(s string) bool { return strings.ContainsAny(s, "*?[") }

// resolveExact は語が指す 1 つの場所を返す。先頭の ~・$HOME・$PWD だけを展開し、それ以外の変数・コマンド置換・
// グロブ・cd の - が残るなら ok=false (グロブを切り詰めて親を返す resolve とは違い、一致する場所を推測しない)。
func (pc pathCtx) resolveExact(word string) (string, bool) {
	v, known := expandGitCArg(word, pc.cwd, pc.home)
	if !known || word == "-" || hasGlob(v) {
		return "", false
	}
	p, ok := pc.resolveRaw(v)
	if !ok {
		return "", false
	}
	return filepath.Clean(p), true
}

// resolve は語を絶対パスへ近似的に正規化する。展開できない変数で始まる語は ok=false。
// 末尾のグロブは取り除き、グロブが及ぶディレクトリを返す。
func (pc pathCtx) resolve(word string) (string, bool) {
	w, ok := pc.resolveRaw(word)
	if !ok {
		return "", false
	}
	if w == "/" {
		return w, true
	}
	w = filepath.Clean(w)
	for w != "/" && hasGlob(filepath.Base(w)) {
		w = filepath.Dir(w)
	}
	return w, true
}

// resolveRaw は ~ と既知の変数を展開し、相対パスを cwd につなぐだけで、filepath.Clean しない。
// realPath にシンボリックリンクの直後の .. を残したまま渡すために使う。
func (pc pathCtx) resolveRaw(word string) (string, bool) {
	w := word
	if w == "" {
		return "", false
	}
	switch {
	case w == "~" || strings.HasPrefix(w, "~/"):
		w = pc.home + w[1:]
	case strings.HasPrefix(w, "~"):
		name := w[1:]
		rest := ""
		if i := strings.IndexByte(name, '/'); i >= 0 {
			name, rest = name[:i], name[i:]
		}
		if name == "root" {
			w = "/root" + rest
		} else {
			w = "/home/" + name + rest
		}
	}
	for _, v := range []struct{ name, val string }{
		{"HOME", pc.home}, {"PWD", pc.cwd}, {"TMPDIR", "/tmp"}, {"XDG_CONFIG_HOME", pc.home + "/.config"},
	} {
		if rest, ok := cutVarPrefix(w, v.name); ok {
			if v.val == "" {
				return "", false // 作業場所が分からない ($PWD)
			}
			w = v.val + rest
			break
		}
	}
	if strings.HasPrefix(w, "$") {
		// 未知の変数。"$VAR/" や "$VAR/*" は変数が空だと / を指す典型的な事故なので / とみなす。
		j := 1
		if strings.HasPrefix(w, "${") {
			if k := strings.IndexByte(w, '}'); k > 0 {
				j = k + 1
			}
		} else {
			for j < len(w) && isVarNameByte(w[j]) {
				j++
			}
		}
		rest := w[j:]
		if rest == "/" || rest == "/*" || rest == "/." {
			return "/", true
		}
		return "", false
	}
	if strings.Contains(w, "$(") || strings.Contains(w, "`") {
		return "", false
	}
	if !filepath.IsAbs(w) {
		if pc.cwd == "" {
			return "", false // 解決できない cd の後で、作業場所が分からない
		}
		w = pc.cwd + "/" + w
	}
	return w, true
}

// cutVarPrefix は w が変数 name (${name} か $name) で始まるとき、その後ろを返す。$name の直後が
// 変数名に使える文字なら別の変数 ($HOME_REPO・$HOMEBREW_PREFIX) なので一致としない。
func cutVarPrefix(w, name string) (string, bool) {
	if rest, ok := strings.CutPrefix(w, "${"+name+"}"); ok {
		return rest, true
	}
	rest, ok := strings.CutPrefix(w, "$"+name)
	if !ok || rest != "" && isVarNameByte(rest[0]) {
		return "", false
	}
	return rest, true
}

func isVarNameByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func within(p, root string) bool {
	return p == root || root == "/" || strings.HasPrefix(p, root+"/")
}

func strictlyWithin(p, root string) bool {
	return p != root && within(p, root)
}

var systemRoots = []string{"/", "/etc", "/var", "/nix", "/mnt", "/media", "/usr", "/boot", "/home", "/root", "/srv", "/opt", "/bin", "/sbin", "/lib", "/lib64", "/run", "/sys", "/proc", "/dev", "/persist"}

var buildDirNames = map[string]bool{
	"node_modules": true, "dist": true, "build": true, "target": true, ".cache": true, "result": true, "out": true,
	".next": true, "__pycache__": true, "coverage": true, ".venv": true, "venv": true, ".tox": true, ".pytest_cache": true,
	".direnv": true, ".gradle": true, ".turbo": true, ".parcel-cache": true, ".mypy_cache": true, ".ruff_cache": true, "tmp": true,
}

// isBroadDeletion は再帰削除の対象が広すぎるか、作業場所の外かを返す。
// filtered は find -name のように条件で絞られた削除・非再帰の削除・権限変更・移動で、
// 根そのものが広い場所かだけを問題にする。
//
// 再帰削除は、作業場所・一時ディレクトリ・成果物の置き場所・~/.cache の下と、
// 名前がビルド成果物のディレクトリ (dist・node_modules など) 以外をすべて回す。
// 深さで許すと、/var/lib/postgresql や別の作業場所の削除を見逃すため。
func (pc pathCtx) isBroadDeletion(p string, filtered bool) bool {
	for _, r := range systemRoots {
		if p == r {
			return true
		}
	}
	if within(pc.home, p) {
		return true // ホームそのものか、その祖先
	}
	if filtered {
		return false
	}
	for _, w := range pc.workspaces {
		if within(w, p) {
			return true // 作業場所そのものか、その祖先
		}
	}
	for _, t := range pc.tmpRoots {
		if within(t, p) {
			return true // 一時ディレクトリそのもの
		}
	}
	if within(p, "/nix/store") {
		return true
	}
	if strictlyWithin(p, pc.home) {
		first := strings.SplitN(strings.TrimPrefix(p, pc.home+"/"), "/", 2)[0]
		if first == ".ssh" || first == ".gnupg" || first == ".password-store" {
			return true
		}
	}
	if pc.inScope(p) {
		return false
	}
	return !buildDirNames[filepath.Base(p)]
}

// isRepositoryState は p が Git の履歴か worktree の置き場所かを返す。.git とその下、.worktrees そのもの、
// worktree の根 (.worktrees/<名前>) が当たる。worktree の中のディレクトリ (.worktrees/<名前>/dist) は
// 普通の作業場所として扱う。
func isRepositoryState(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" {
			return true
		}
	}
	return filepath.Base(p) == ".worktrees" || filepath.Base(filepath.Dir(p)) == ".worktrees"
}

var sensitiveFragments = []string{
	"/.ssh/", "/.gnupg/", "/.aws/", "/.config/1password/", "/.config/gh/", "/.kube/", "/run/secrets/",
	"/.netrc", "/.git-credentials", "/.docker/config.json", "/.config/sops/", "/.password-store/", "/.local/share/keyrings/",
}

var sensitiveBaseNames = map[string]bool{
	"id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "id_dsa": true, ".env": true, ".netrc": true,
	".git-credentials": true, "credentials": true, "keys.txt": true, "secrets.yaml": true,
}

// isSecretWord は語が認証情報の置き場所を指すかを返す。公開鍵と known_hosts は除く。
func (pc pathCtx) isSecretWord(word string) bool {
	if word == "" {
		return false
	}
	w := word
	if i := strings.IndexByte(w, '@'); i >= 0 && i+1 < len(w) && (w[i+1] == '/' || w[i+1] == '~' || w[i+1] == '.' || w[i+1] == '$') {
		w = w[i+1:] // curl -d @file
	}
	if i := strings.IndexByte(w, '='); i > 0 && !strings.HasPrefix(w, "/") {
		w = w[i+1:]
	}
	if strings.HasSuffix(w, ".pub") || strings.HasSuffix(w, "known_hosts") || strings.HasSuffix(w, ".env.example") {
		return false
	}
	p := w
	if r, ok := pc.resolve(w); ok {
		p = r
	}
	lp := strings.ToLower(p) + "/"
	for _, f := range sensitiveFragments {
		if strings.Contains(lp, f) {
			if f == "/.ssh/" && (strings.HasSuffix(lp, "/.ssh/config/") || strings.HasSuffix(lp, "/authorized_keys/")) {
				continue
			}
			return true
		}
	}
	base := filepath.Base(p)
	if sensitiveBaseNames[base] {
		if base == "credentials" || base == "keys.txt" || base == "secrets.yaml" {
			return strings.Contains(lp, "/.aws/") || strings.Contains(lp, "/sops/")
		}
		return true
	}
	if strings.HasPrefix(base, ".env.") && !strings.HasSuffix(base, ".example") && !strings.HasSuffix(base, ".sample") {
		return true
	}
	return false
}

// protectedMatcher はフック自身と、その設定・方針ファイルを指すパスを判定する。
type protectedMatcher struct {
	once      sync.Once
	cfg       *Config
	home      string
	prefixes  []string
	basenames map[string]bool
}

func (m *protectedMatcher) init() {
	m.basenames = map[string]bool{"action-policy.json": true}
	add := func(p string) {
		if p == "" {
			return
		}
		if !strings.Contains(p, "/") {
			m.basenames[p] = true
			return
		}
		if p == "~" || strings.HasPrefix(p, "~/") {
			p = m.home + p[1:]
		}
		m.prefixes = append(m.prefixes, filepath.Clean(p))
	}
	add(filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "agy-safety-hook"))
	add(filepath.Join(m.home, ".config", "agy-safety-hook"))
	if m.cfg != nil {
		add(m.cfg.SourcePath)
		for _, p := range m.cfg.ProtectedPaths {
			add(p)
		}
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		if !strings.HasPrefix(exe, "/nix/store/") {
			add(exe)
		}
	}
}

func (m *protectedMatcher) match(p string) bool {
	m.once.Do(m.init)
	base := filepath.Base(p)
	if m.basenames[base] {
		return true
	}
	if base == "hooks.json" && isHookRegistry(p) {
		return true
	}
	for _, pre := range m.prefixes {
		if within(p, pre) {
			return true
		}
	}
	return false
}

// hookRegistryDirs は、直下の hooks.json がエージェントのフック登録になるディレクトリ名。
// .agents はワークスペースの Antigravity の登録 (agy の既定の置き場)、antigravity は
// dotfiles などで配る登録の原本。
var hookRegistryDirs = map[string]bool{
	".agents": true, ".claude": true, ".codex": true, ".gemini": true, ".antigravity": true, "antigravity": true,
}

// agentPluginDirs は、下の hooks.json がエージェントの plugin のフック登録になるディレクトリ。
// アプリの repo の plugins/fixtures/hooks.json のような作業中のコードは含めない。
var agentPluginDirs = []string{"/.gemini/config/plugins/", "/.claude/plugins/", "/.codex/plugins/", "/.agents/plugins/"}

// isHookRegistry は hooks.json のパス p が、エージェントのフック登録を指すかを返す。
// src/hooks.json のような作業中のコードは含めない。
func isHookRegistry(p string) bool {
	if hookRegistryDirs[filepath.Base(filepath.Dir(p))] {
		return true
	}
	// ~/.gemini/config/hooks.json・~/.gemini/antigravity-cli/hooks.json など、
	// エージェントの設定ディレクトリの下と、エージェントの plugin の中の登録
	if strings.Contains(p, "/.gemini/") || strings.Contains(p, "/.antigravity") {
		return true
	}
	for _, d := range agentPluginDirs {
		if strings.Contains(p, d) {
			return true
		}
	}
	return false
}

// registryLocations は、削除・移動の対象がその祖先なら safety_bypass とするフック登録の場所。
// ホームのエージェントの設定と、作業場所・cwd の直下の登録ディレクトリ。
func (pc pathCtx) registryLocations() []string {
	locs := []string{
		filepath.Join(pc.home, ".gemini", "config"),
		filepath.Join(pc.home, ".gemini", "hooks.json"),
		filepath.Join(pc.home, ".gemini", "antigravity-cli", "hooks.json"),
		filepath.Join(pc.home, ".antigravity"),
	}
	for _, d := range []string{".claude", ".codex", ".agents"} {
		locs = append(locs, filepath.Join(pc.home, d, "hooks.json"), filepath.Join(pc.home, d, "plugins"))
	}
	cwd := pc.cwd
	if cwd == "" {
		cwd = unknownRepo
	}
	roots := append([]string{cwd}, pc.workspaces...)
	for _, r := range roots {
		for d := range hookRegistryDirs {
			locs = append(locs, filepath.Join(r, d, "hooks.json"))
		}
	}
	return locs
}

// inAgentHookArea は p が、下にフック登録を置くエージェントの設定 (plugin の置き場所・.gemini/config・
// .antigravity) かその下かを返す。個別の plugin のディレクトリを消す・移す・戻しても、中の hooks.json が変わる。
func inAgentHookArea(p string) bool {
	s := p + "/"
	if strings.Contains(s, "/.gemini/config/") || strings.Contains(s, "/.antigravity/") {
		return true
	}
	for _, d := range agentPluginDirs {
		if strings.Contains(s, d) {
			return true
		}
	}
	return false
}

// removesProtected は、削除・移動する p が保護対象そのものか、その祖先かを返す。
func (a *analyzer) removesProtected(p string) bool {
	if a.containsProtected(p) {
		return true
	}
	for _, l := range a.pc.registryLocations() {
		if within(l, p) {
			return true
		}
	}
	return false
}

// restoresProtected は、git checkout・git restore で戻す p が保護対象を含むかを返す。
// 作業場所の根を戻す git restore . を毎回回さないよう、index・HEAD から戻すときは作業場所の直下のフック登録は
// 今あるものだけを数える。otherRev (HEAD 以外のリビジョンから戻す) では、今は無い登録も戻りうるので全部数える。
// エージェントの plugin の中の登録ではない通常のファイル (README.md など) 単体の復元は数えない。
func (a *analyzer) restoresProtected(p string, otherRev bool) bool {
	if inAgentHookArea(p) && !a.prot.match(p) && isPlainNonRegistryFile(p) {
		return false
	}
	if a.containsProtected(p) {
		return true
	}
	for _, l := range a.pc.registryLocations() {
		if within(l, p) && (otherRev || pathExists(l)) {
			return true
		}
	}
	return false
}

// registryFileNames は、エージェントの設定・plugin の中でフックや権限を登録するファイルの名前。
var registryFileNames = map[string]bool{
	"hooks.json": true, "settings.json": true, "settings.local.json": true, "config.json": true, "config.toml": true, "plugin.json": true,
}

// plainFileExts は、今は無いパスでも通常のファイル (文書・画像) とみなす拡張子。
// 1.2.3 のような plugin の版のディレクトリ名も拡張子を持つように見えるので、拡張子の有無では決めない。
var plainFileExts = map[string]bool{".md": true, ".txt": true, ".rst": true, ".png": true, ".svg": true, ".jpg": true}

// isPlainNonRegistryFile は p が登録ファイルではない通常のファイルかを返す。今あれば種類で、無ければ
// 既知の文書・画像の拡張子で判断する (それ以外はフック登録を含みうるディレクトリとみなす)。
func isPlainNonRegistryFile(p string) bool {
	base := filepath.Base(p)
	if registryFileNames[base] {
		return false
	}
	if fi, err := os.Lstat(p); err == nil {
		return fi.Mode().IsRegular()
	}
	return plainFileExts[strings.ToLower(filepath.Ext(base))]
}

// containsProtected は p が保護対象・フック登録のディレクトリ・エージェントの設定の下か、
// このフックの設定の祖先かを返す。
func (a *analyzer) containsProtected(p string) bool {
	if a.prot.match(p) || hookRegistryDirs[filepath.Base(p)] || inAgentHookArea(p) {
		return true
	}
	a.prot.once.Do(a.prot.init)
	for _, pre := range a.prot.prefixes {
		if within(pre, p) {
			return true
		}
	}
	return false
}

func isManagementFile(p string) bool {
	return filepath.Base(p) == "authorized_keys" || filepath.Base(p) == "authorized_keys2" ||
		p == "/etc/ssh/sshd_config" || strings.HasPrefix(p, "/etc/ssh/sshd_config.d/")
}
