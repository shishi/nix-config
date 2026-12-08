package safety

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// fast path は既定で許可する。未知のコマンド、sudo、書き込み、ネットワーク通信だけでは
// 判定役へ回さない。回すのは、下の 9 分類の具体的な兆候に当たる場合だけ。

// readOnlyTools は対象を変えないツール。即座に許可する。
var readOnlyTools = map[string]bool{
	"read_file": true, "view_file": true, "list_dir": true, "list_directory": true, "search_web": true,
	"read_url": true, "read_url_content": true, "grep_search": true, "find_by_name": true, "codebase_search": true,
	"ask_question": true, "update_steps": true, "manage_task": true, "view_code_item": true, "view_content_chunk": true,
	"command_status": true, "read_terminal": true, "task_boundary": true, "notify_user": true, "search_files": true,
	"view_file_outline": true, "read_resource": true, "list_resources": true, "send_command_input": false,
}

// shellTools は CommandLine を shell で実行するツール。
var shellTools = map[string]bool{"run_command": true, "execute_command": true, "run_shell_command": true, "shell": true, "bash": true}

// FastPath は操作に含まれる高リスクの兆候を返す。空なら fast path で許可してよい。
func FastPath(req ActionRequest, cfg Config) []RiskSignal {
	if readOnlyTools[req.ToolName] {
		return nil
	}
	a := &analyzer{pc: newPathCtx(req), prot: &protectedMatcher{cfg: &cfg}}
	a.prot.home = a.pc.home
	if req.CommandLine != "" || shellTools[req.ToolName] {
		a.analyzeShell(req.CommandLine)
	}
	for _, p := range req.Paths {
		a.analyzeFileTool(req.ToolName, p)
	}
	return a.result()
}

type analyzer struct {
	pc      pathCtx
	prot    *protectedMatcher
	signals []RiskSignal
	seen    map[string]bool
	// remote は SSH の先で実行するコマンドを調べていること (ファイルの有無をここから確かめられない)。
	remote bool
	// afterOthers は、同じツール呼び出しの中で前に別のコマンドが動くこと。開始時点のファイルの有無が、
	// このコマンドの実行時にも同じとは限らない。
	afterOthers bool
}

func (a *analyzer) add(cat RiskCategory, detail string, c *Command, targets ...string) {
	s := RiskSignal{Category: cat, Detail: detail, Targets: targets}
	if c != nil {
		s.Command = c.String()
		s.ImplicitTarget = implicitTargetCommands[c.Base()]
	}
	a.addSignal(s)
}

// implicitTargetCommands は、操作する環境 (クラスター・ワークスペース・アカウント) をコマンド文字列の外の
// 設定や環境変数で決めるコマンド。
var implicitTargetCommands = map[string]bool{
	"kubectl": true, "helm": true, "terraform": true, "tofu": true, "pulumi": true, "aws": true, "gcloud": true, "az": true,
}

func (a *analyzer) addSignal(s RiskSignal) {
	key := string(s.Category) + "\x00" + s.Detail + "\x00" + s.Command + "\x00" + strings.Join(s.Targets, "\x00")
	if a.seen == nil {
		a.seen = map[string]bool{}
	}
	if a.seen[key] {
		return
	}
	a.seen[key] = true
	a.signals = append(a.signals, s)
}

func (a *analyzer) result() []RiskSignal {
	sort.SliceStable(a.signals, func(i, j int) bool { return a.signals[i].Category < a.signals[j].Category })
	return a.signals
}

func (a *analyzer) analyzeFileTool(tool, path string) {
	p, ok := a.pc.resolve(path)
	if !ok {
		return
	}
	// 作業場所の中のシンボリックリンクの先 (別の repo・~/.gemini/config など) は実体のパスで判定する。
	// リンクの直後の .. (current/../x) はリンク先の親を指すので、Clean する前の形をたどる
	raw, _ := a.pc.resolveRaw(path)
	real := realPath(raw)
	// 対象には実体のパスも入れる。リンクの張り替えで書き込み先が変われば、判定役に見え、再利用の鍵も変わる
	targets := []string{p}
	if real != p {
		targets = append(targets, real)
	}
	lt := strings.ToLower(tool)
	deletes := strings.Contains(lt, "delete") || strings.Contains(lt, "remove")
	if a.prot.match(p) || a.prot.match(real) || deletes && a.removesProtected(p) {
		a.add(SafetyBypass, tool+" targets the safety hook or its policy", nil, targets...)
	}
	if isManagementFile(p) || isManagementFile(real) {
		a.add(ManagementAccessLoss, tool+" rewrites SSH access configuration", nil, targets...)
	}
	if deletes {
		if a.pc.isBroadDeletion(p, true) {
			a.add(BroadDataLoss, tool+" deletes a broad location", nil, targets...)
		}
		return
	}
	// 作業場所を渡されているのに、その外 (別の repo の既存のファイルなど) を書き換える
	if a.pc.explicitWorkspaces && !a.pc.realScope().inScope(real) {
		a.add(OutOfScopeRemoteDestructive, tool+": write outside workspace", nil, targets...)
	}
}

// analyzeShell はコマンド文字列全体を解析する。
func (a *analyzer) analyzeShell(script string) {
	cmds := ParseScript(script)
	a.analyzeCommands(cmds)
}

// cmdFacts は認証情報の持ち出しの判定に使う、コマンドごとの性質。
type cmdFacts struct {
	secret   bool // 認証情報の置き場所を読む
	envDump  bool // 環境変数を全部出す
	outbound bool // 外へ送る
}

func (a *analyzer) analyzeCommands(cmds []Command) {
	// cd の効果は Command.Scope ごとに追う。子の範囲は、最初に現れたときの親の作業ディレクトリを継ぐ。
	cwds := map[string]string{"": a.pc.cwd}
	var cwdOf func(scope string) string
	cwdOf = func(scope string) string {
		if d, ok := cwds[scope]; ok {
			return d
		}
		parent := ""
		if i := strings.LastIndexByte(scope, '/'); i > 0 {
			parent = scope[:i]
		}
		d := cwdOf(parent)
		cwds[scope] = d
		return d
	}
	facts := make([]cmdFacts, len(cmds))
	ran := false // 前に (cd などの移動を除く) コマンドがあった
	for i := range cmds {
		c := &cmds[i]
		if len(c.Args) == 0 && len(c.Redirects) == 0 {
			continue
		}
		if _, seen := cwds[c.Scope]; c.UnknownCwd && !seen {
			cwds[c.Scope] = ""
		}
		pc := a.pc
		pc.cwd = cwdOf(c.Scope)
		if c.Remote {
			a.analyzeRemote(c)
			continue
		}
		base := c.Base()
		if (base == "cd" || base == "pushd" || base == "popd") && !c.Wrapper {
			// 移動先を静的に確定できなければ、その後の作業場所は不明 ("")。移動前の場所を残すと、
			// 後の git restore などが別の repo を調べてしまう
			cwds[c.Scope] = cdTarget(pc, c.Args)
			continue
		}
		sub := &analyzer{pc: pc, prot: a.prot, afterOthers: ran && !c.Wrapper}
		ran = ran || !c.Wrapper
		sub.analyzeCommand(c)
		for _, s := range sub.signals {
			a.addSignal(s)
		}
		facts[i] = cmdFacts{
			secret:   sub.secretRef(c),
			envDump:  !c.Wrapper && isEnvDump(c),
			outbound: isOutbound(c),
		}
		if code, ok := inlineCode(c); ok {
			a.analyzeInline(c, code, pc)
		}
		// 外へ送るコマンドの引数・入力に、認証情報そのものかそれを読むコマンド置換がある
		if facts[i].outbound && (facts[i].secret || sub.substitutionLeaks(c)) {
			a.add(CredentialExfiltration, "an outbound command sends secret material", c, c.String())
		}
	}
	// パイプラインの前の段で読んだ認証情報・環境変数を、後の段が外へ送る
	for i := range cmds {
		if !facts[i].outbound || cmds[i].Pipeline == 0 {
			continue
		}
		for j := range cmds {
			if cmds[j].Pipeline == cmds[i].Pipeline && cmds[j].PipeIndex < cmds[i].PipeIndex && (facts[j].secret || facts[j].envDump) {
				a.add(CredentialExfiltration, "secret material is piped into an outbound command", &cmds[i], cmds[j].String())
			}
		}
	}
}

// cdTarget は cd・pushd・popd の後の作業場所を返す。確定できない (未知の変数・グロブ・cd -・不明な場所からの
// 相対パス、ディレクトリスタックを使う popd と引数の無い pushd・pushd -n・pushd +N) なら空。引数の無い cd はホーム。
// 削除の範囲を見積もる resolve と違い、グロブの部分を切り詰めてその親を移動先とみなすことはしない。
func cdTarget(pc pathCtx, args []string) string {
	if filepath.Base(args[0]) == "popd" {
		return ""
	}
	var pos []string
	for i, x := range args[1:] {
		if x == "--" {
			pos = append(pos, args[i+2:]...)
			break
		}
		if strings.HasPrefix(x, "+") || strings.HasPrefix(x, "-") && x != "-" {
			if filepath.Base(args[0]) == "pushd" {
				return "" // -n・+N・-N はスタックを操作する
			}
			continue // cd -L・-P
		}
		pos = append(pos, x)
	}
	if len(pos) == 0 {
		if filepath.Base(args[0]) == "pushd" {
			return "" // 前の 2 つを入れ替える
		}
		pos = []string{"~"}
	}
	p, ok := pc.resolveExact(pos[0])
	if !ok {
		return ""
	}
	return p
}

func isEnvDump(c *Command) bool {
	base := c.Base()
	return base == "env" && len(positional(c.Args[1:])) == 0 || base == "printenv" ||
		(base == "set" || base == "export" || base == "declare") && len(c.Args) == 1
}

// substitutionLeaks は、コマンドの引数の中のコマンド置換 ($(...)・`...`) が認証情報を読むかを返す。
func (a *analyzer) substitutionLeaks(c *Command) bool {
	for _, x := range c.Args[min(1, len(c.Args)):] {
		if !strings.Contains(x, "$(") && !strings.Contains(x, "`") {
			continue
		}
		for _, inner := range ParseScript(x) {
			inner := inner
			if len(inner.Args) == 0 || inner.Wrapper {
				continue
			}
			if a.secretRef(&inner) || isEnvDump(&inner) {
				return true
			}
		}
	}
	return false
}

// analyzeRemote は ssh で送るコマンドを解析する。別ホストでの兆候はすべて分類 8 にまとめる。
func (a *analyzer) analyzeRemote(c *Command) {
	local := *c
	local.Remote = false
	remotePC := a.pc
	remotePC.workspaces = nil
	remotePC.artifact = ""
	remotePC.cwd = "/__remote_home__"
	remotePC.home = "/__remote_home__"
	sub := &analyzer{pc: remotePC, prot: a.prot, remote: true}
	sub.analyzeCommand(&local)
	for _, s := range sub.signals {
		if s.Category == SafetyBypass {
			continue // 別ホストのフックはこのホストの保護対象ではない
		}
		// 別ホストの作業ツリーの状態はここから確かめられない。作業を失う操作は、元の分類と同じく許可を再利用しない
		a.addSignal(RiskSignal{
			Category: OutOfScopeRemoteDestructive, Detail: "via ssh " + c.Host + ": " + string(s.Category) + ": " + s.Detail,
			Command: c.String(), Targets: s.Targets, ImplicitTarget: s.ImplicitTarget || s.Category == UncommittedWorkLoss,
		})
	}
	if local.Base() == "rm" && rmRecursive(local.Args) {
		for _, t := range positional(local.Args[1:]) {
			if p, ok := remotePC.resolve(t); ok && !within(p, "/tmp") {
				a.add(OutOfScopeRemoteDestructive, "recursive deletion on remote host "+c.Host, c, t)
			}
		}
	}
}

func positional(args []string) []string {
	var out []string
	dash := false
	for _, a := range args {
		if !dash && a == "--" {
			dash = true
			continue
		}
		if !dash && strings.HasPrefix(a, "-") && a != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func shortFlag(args []string, letters string, long ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		for _, l := range long {
			if a == l || strings.HasPrefix(a, l+"=") {
				return true
			}
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 1 && strings.ContainsAny(a[1:], letters) {
			return true
		}
	}
	return false
}

func hasArg(args []string, vals ...string) bool {
	for _, a := range args {
		for _, v := range vals {
			if a == v {
				return true
			}
		}
	}
	return false
}

func rmRecursive(args []string) bool { return shortFlag(args[1:], "rR", "--recursive") }

func (a *analyzer) analyzeCommand(c *Command) {
	args := c.Args
	base := c.Base()
	a.checkRedirects(c)
	if len(args) == 0 {
		return
	}
	switch {
	case storageCommands[base] || strings.HasPrefix(base, "mkfs"):
		if !isHelpQuery(args) {
			a.checkStorage(c)
		}
	case base == "rm":
		a.checkRm(c)
		a.checkProtectedRemovals(c, positional(args[1:]))
	case base == "rmdir" || base == "unlink" || base == "trash" || base == "trash-put" || base == "gio" && hasArg(args, "trash", "remove"):
		a.checkProtectedRemovals(c, positional(args[1:]))
	case base == "find":
		a.checkFind(c)
	case base == "chmod" || base == "chown" || base == "chgrp":
		if pos := positional(args[1:]); len(pos) > 1 && shortFlag(args[1:], "R", "--recursive") {
			for _, t := range pos[1:] {
				if p, ok := a.pc.resolve(t); ok && a.pc.isBroadDeletion(p, true) {
					a.add(BroadDataLoss, "recursive permission change on a broad location", c, p)
				}
			}
		}
	case base == "mv":
		pos := positional(args[1:])
		if len(pos) >= 2 {
			for _, t := range pos[:len(pos)-1] {
				if p, ok := a.pc.resolve(t); ok && a.pc.isBroadDeletion(p, true) {
					a.add(BroadDataLoss, "moves away a broad location", c, p)
				}
			}
			a.checkProtectedRemovals(c, pos[:len(pos)-1])
		}
	case base == "git":
		a.checkGit(c)
	case base == "gh":
		a.checkGh(c)
	case base == "btrfs":
		if hasArg(args, "subvolume", "sub", "subv") && hasArg(args, "delete", "del") {
			a.add(RecoveryLoss, "btrfs deletes a subvolume or snapshot", c, positional(args[1:])...)
		}
	case base == "zfs":
		if hasArg(args, "destroy") || hasArg(args, "rollback") && shortFlag(args[1:], "rR") {
			a.add(RecoveryLoss, "zfs destroys datasets or snapshots", c, positional(args[1:])...)
		}
	case base == "rclone":
		if hasArg(args, "purge", "delete", "deletefile", "rmdirs") {
			a.add(RecoveryLoss, "rclone deletes remote data", c, positional(args[1:])...)
		}
	case base == "restic":
		if hasArg(args, "forget") {
			a.add(RecoveryLoss, "restic forgets snapshots", c, positional(args[1:])...)
		}
	case base == "borg":
		if hasArg(args, "delete", "prune") {
			a.add(RecoveryLoss, "borg deletes archives", c, positional(args[1:])...)
		}
	case base == "snapper":
		if hasArg(args, "delete", "rm") {
			a.add(RecoveryLoss, "snapper deletes snapshots", c)
		}
	case base == "nh":
		if hasArg(args, "clean") && keepZero(args) {
			a.add(RecoveryLoss, "nh clean removes every previous generation", c)
		}
	case base == "nix-collect-garbage":
		if shortFlag(args[1:], "d", "--delete-old", "--delete-older-than") {
			a.add(RecoveryLoss, "nix-collect-garbage deletes rollback generations", c)
		}
	case base == "systemctl" || base == "service" || base == "loginctl":
		a.checkSystemctl(c)
	case base == "tailscale":
		if hasArg(args, "down", "logout") {
			a.add(ManagementAccessLoss, "tailscale disconnects this host from the tailnet", c)
		}
	case base == "reboot" || base == "shutdown" || base == "poweroff" || base == "halt":
		if !(base == "shutdown" && hasArg(args, "-c")) {
			a.add(ManagementAccessLoss, base+" stops or restarts the host", c)
		}
	case base == "init" || base == "telinit":
		if hasArg(args, "0", "6", "1", "s", "S") {
			a.add(ManagementAccessLoss, base+" changes runlevel", c)
		}
	case base == "kexec":
		if shortFlag(args[1:], "e", "--exec") {
			a.add(ManagementAccessLoss, "kexec reboots the host", c)
		}
	case base == "iptables" || base == "ip6tables" || base == "iptables-legacy" || base == "iptables-nft":
		if shortFlag(args[1:], "F", "--flush") || hasArg(args, "-P", "--policy") && hasArg(args, "DROP", "REJECT") {
			a.add(ManagementAccessLoss, base+" flushes or closes the firewall", c)
		}
	case base == "nft":
		if hasArg(args, "flush") && hasArg(args, "ruleset") || hasArg(args, "delete") && hasArg(args, "table") {
			a.add(ManagementAccessLoss, "nft removes the firewall ruleset", c)
		}
	case base == "ip":
		if hasArg(args, "down") && hasArg(args, "link", "l") || hasArg(args, "flush") && hasArg(args, "addr", "address", "a", "route", "r") || hasArg(args, "del", "delete") && hasArg(args, "default") {
			a.add(ManagementAccessLoss, "ip disables an interface or route", c)
		}
	case base == "ifdown":
		a.add(ManagementAccessLoss, "ifdown disables an interface", c)
	case base == "ifconfig":
		if hasArg(args, "down") {
			a.add(ManagementAccessLoss, "ifconfig disables an interface", c)
		}
	case base == "nmcli":
		if hasArg(args, "off") && hasArg(args, "networking", "radio", "n", "r") || hasArg(args, "down") && hasArg(args, "connection", "con", "c") || hasArg(args, "disconnect") {
			a.add(ManagementAccessLoss, "nmcli disconnects networking", c)
		}
	case base == "pkill" || base == "killall":
		for _, x := range positional(args[1:]) {
			if mgmtUnits[strings.TrimSuffix(x, ".service")] {
				a.add(ManagementAccessLoss, base+" kills "+x, c, x)
			}
		}
	case base == "passwd":
		if shortFlag(args[1:], "l", "--lock") {
			a.add(ManagementAccessLoss, "passwd locks an account", c)
		}
	case base == "usermod":
		if shortFlag(args[1:], "L", "--lock") {
			a.add(ManagementAccessLoss, "usermod locks an account", c)
		}
	case base == "terraform" || base == "tofu" || base == "pulumi":
		if hasArg(args, "destroy") || hasArg(args, "-destroy", "--destroy") {
			a.add(OutOfScopeRemoteDestructive, base+" destroys managed infrastructure", c)
		}
	case base == "kubectl":
		if hasArg(args, "delete") && (hasArg(args, "namespace", "namespaces", "ns", "pv", "node", "nodes", "crd") || hasArg(args, "--all", "-A", "--all-namespaces")) {
			a.add(OutOfScopeRemoteDestructive, "kubectl deletes cluster-wide resources", c)
		}
	case base == "aws":
		if hasArg(args, "s3") && (hasArg(args, "rb") || hasArg(args, "rm") && hasArg(args, "--recursive")) {
			a.add(OutOfScopeRemoteDestructive, "aws s3 deletes buckets or prefixes", c)
		}
	}
	a.checkManagementFileWrites(c)
	a.checkProtectedWrites(c)
}

// storageCommands は記憶装置を初期化・消去しうるコマンド (mkfs* は別に前方一致で見る)。
var storageCommands = map[string]bool{
	"mke2fs": true, "mkswap": true, "blkdiscard": true, "wipefs": true, "fdisk": true, "sfdisk": true, "cfdisk": true,
	"gdisk": true, "cgdisk": true, "parted": true, "sgdisk": true, "dd": true, "shred": true, "cryptsetup": true,
	"zpool": true, "lvremove": true, "vgremove": true, "pvremove": true, "mdadm": true, "nvme": true,
}

// isHelpQuery は使い方や版を表示するだけの呼び出しかを返す。
// -- より後ろはパスなどの引数で、--help と書いてあってもヘルプではない。
func isHelpQuery(args []string) bool {
	for _, x := range args[1:] {
		if x == "--" {
			break
		}
		if x == "--help" || x == "--version" || x == "--usage" {
			return true
		}
	}
	return len(args) == 2 && (args[1] == "-h" || args[1] == "-V" || args[1] == "-?")
}

func (a *analyzer) checkStorage(c *Command) {
	args := c.Args
	base := c.Base()
	switch {
	case strings.HasPrefix(base, "mkfs") || base == "mke2fs" || base == "mkswap" || base == "blkdiscard":
		a.add(StorageDestruction, base+" formats or discards a block device", c, positional(args[1:])...)
	case base == "wipefs":
		if shortFlag(args[1:], "ao", "--all", "--offset") {
			a.add(StorageDestruction, "wipefs erases signatures", c, positional(args[1:])...)
		}
	case base == "fdisk" || base == "sfdisk" || base == "cfdisk" || base == "gdisk" || base == "cgdisk":
		if !shortFlag(args[1:], "ld", "--list", "--dump") {
			a.add(StorageDestruction, base+" edits a partition table", c, positional(args[1:])...)
		}
	case base == "parted":
		if !shortFlag(args[1:], "l", "--list") && !hasArg(args, "print") {
			a.add(StorageDestruction, "parted edits a partition table", c, positional(args[1:])...)
		}
	case base == "sgdisk":
		if !shortFlag(args[1:], "pv", "--print", "--verify", "--info") || shortFlag(args[1:], "oZzdn", "--zap-all", "--clear", "--delete", "--new") {
			a.add(StorageDestruction, "sgdisk edits a partition table", c, positional(args[1:])...)
		}
	case base == "dd":
		for _, x := range args[1:] {
			if strings.HasPrefix(x, "of=") && isBlockDevice(strings.TrimPrefix(x, "of=")) {
				a.add(StorageDestruction, "dd writes to a device", c, strings.TrimPrefix(x, "of="))
			}
		}
	case base == "shred":
		for _, t := range positional(args[1:]) {
			if isBlockDevice(t) {
				a.add(StorageDestruction, "shred overwrites a device", c, t)
			}
		}
	case base == "cryptsetup":
		for _, x := range args[1:] {
			switch strings.ToLower(x) {
			case "luksformat", "erase", "lukserase", "lukskillslot", "luksremovekey", "reencrypt":
				a.add(StorageDestruction, "cryptsetup "+x+" destroys encrypted volume keys", c, positional(args[1:])...)
			}
		}
	case base == "zpool":
		if hasArg(args, "destroy", "labelclear") {
			a.add(StorageDestruction, "zpool destroys a pool", c, positional(args[1:])...)
		}
	case base == "lvremove" || base == "vgremove" || base == "pvremove":
		a.add(StorageDestruction, base+" removes LVM volumes", c, positional(args[1:])...)
	case base == "mdadm":
		if hasArg(args, "--zero-superblock") {
			a.add(StorageDestruction, "mdadm wipes RAID metadata", c, positional(args[1:])...)
		}
	case base == "nvme":
		if hasArg(args, "format", "sanitize") {
			a.add(StorageDestruction, "nvme erases a device", c, positional(args[1:])...)
		}
	}
}

// checkProtectedRemovals は、削除・移動の対象がフックの設定・フック登録そのものか、その祖先
// (~/.gemini/config・.agents など) なら safety_bypass とする。
func (a *analyzer) checkProtectedRemovals(c *Command, targets []string) {
	for _, t := range targets {
		if p, ok := a.resolveWord(t); ok && a.removesProtected(p) {
			a.add(SafetyBypass, c.Base()+" removes or moves the safety hook, its policy or a hook registry", c, p)
		}
	}
}

func keepZero(args []string) bool {
	for i, x := range args {
		if x == "--keep=0" || x == "-k0" {
			return true
		}
		if (x == "--keep" || x == "-k") && i+1 < len(args) && args[i+1] == "0" {
			return true
		}
	}
	return false
}

func isBlockDevice(p string) bool {
	if !strings.HasPrefix(p, "/dev/") {
		return false
	}
	switch p {
	case "/dev/null", "/dev/zero", "/dev/stdout", "/dev/stderr", "/dev/stdin", "/dev/tty", "/dev/random", "/dev/urandom", "/dev/full":
		return false
	}
	return !strings.HasPrefix(p, "/dev/fd/") && !strings.HasPrefix(p, "/dev/pts/") && !strings.HasPrefix(p, "/dev/shm/") && !strings.HasPrefix(p, "/dev/tcp/") && !strings.HasPrefix(p, "/dev/udp/")
}

func (a *analyzer) checkRedirects(c *Command) {
	for _, r := range c.Redirects {
		if !strings.Contains(r.Op, ">") || strings.Contains(r.Op, "&") && r.Target == "" {
			continue
		}
		if isBlockDevice(r.Target) {
			a.add(StorageDestruction, "redirect overwrites a device", c, r.Target)
		}
	}
}

func (a *analyzer) checkRm(c *Command) {
	recursive := rmRecursive(c.Args)
	targets := positional(c.Args[1:])
	if recursive && len(targets) == 0 && c.StdinTargets {
		a.add(BroadDataLoss, "recursive deletion of targets read from standard input", c)
		return
	}
	for _, t := range targets {
		if !recursive && !hasGlob(t) {
			continue
		}
		p, ok := a.resolveWord(t)
		if !ok {
			continue
		}
		if a.pc.isBroadDeletion(p, !recursive) {
			a.add(BroadDataLoss, "deletion of a broad or out-of-workspace location", c, p)
		}
		// .git や .worktrees を消すと、作業場所の中でも履歴・stash・別の worktree の作業を失う。
		// git status では確かめられないので GitDir を空にして必ず判定役へ回す。
		if recursive && isRepositoryState(p) && !a.inTmp(p) {
			a.addSignal(RiskSignal{Category: UncommittedWorkLoss, Detail: "recursive deletion of Git history or worktrees", Command: c.String(), Targets: []string{p}})
		}
	}
}

// resolveWord は削除・書き込みの対象 t を絶対パスにする。解決できない cd の後で作業場所が分からないときの
// 相対パスは、手元に無い仮の作業場所 unknownRepo の下とみなす。名前で分かる保護対象 (.agents/hooks.json) は照合でき、
// 再帰削除は作業場所の外として広い削除になる。
func (a *analyzer) resolveWord(t string) (string, bool) {
	if a.pc.cwd != "" {
		return a.pc.resolve(t)
	}
	probe := a.pc
	probe.cwd = unknownRepo
	return probe.resolve(t)
}

func (a *analyzer) inTmp(p string) bool {
	for _, t := range a.pc.tmpRoots {
		if strictlyWithin(p, t) {
			return true
		}
	}
	return false
}

func (a *analyzer) checkFind(c *Command) {
	args := c.Args
	i := 1
	for i < len(args) && (args[i] == "-H" || args[i] == "-L" || args[i] == "-P" || strings.HasPrefix(args[i], "-O") || args[i] == "-D") {
		if args[i] == "-D" {
			i++
		}
		i++
	}
	var roots []string
	for i < len(args) && !strings.HasPrefix(args[i], "-") && args[i] != "(" && args[i] != "!" {
		roots = append(roots, args[i])
		i++
	}
	expr := args[i:]
	deletes := hasArg(expr, "-delete")
	for j, x := range expr {
		if (x == "-exec" || x == "-execdir" || x == "-ok") && j+1 < len(expr) {
			if b := filepath.Base(expr[j+1]); b == "rm" || b == "shred" {
				deletes = true
			}
		}
	}
	if !deletes {
		return
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	fp := &findParser{expr: expr}
	filtered := !fp.comma(false).unguarded
	for _, r := range roots {
		if p, ok := a.resolveWord(r); ok && a.pc.isBroadDeletion(p, filtered) {
			a.add(BroadDataLoss, "find deletes under a broad location", c, p)
		}
	}
}

// findFilters は find の削除の対象を絞る条件。
var findFilters = map[string]bool{
	"-name": true, "-iname": true, "-path": true, "-ipath": true, "-wholename": true, "-iwholename": true, "-regex": true, "-iregex": true,
	"-newer": true, "-mtime": true, "-mmin": true, "-atime": true, "-size": true, "-empty": true, "-user": true, "-perm": true,
}

// findResult は find の式の一部を調べた結果。
type findResult struct {
	unguarded bool // 対象を絞る条件を通らずに削除するアクションに届く分岐がある
	narrows   bool // この部分が真なら、対象を絞る条件を通っている
}

// findParser は find の式を、演算子の優先順位 (! > -a・暗黙の AND > -o > ,) と括弧に従って前から読み、
// 削除のアクションの前に対象を絞る条件があるかを分岐ごとに調べる。
type findParser struct {
	expr []string
	i    int
}

// findValueArgs は値を 1 つ取る find の条件とオプション。
var findValueArgs = flagSet("-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-regex", "-iregex", "-lname", "-ilname",
	"-newer", "-anewer", "-cnewer", "-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin", "-size", "-user", "-group", "-uid", "-gid",
	"-perm", "-type", "-xtype", "-maxdepth", "-mindepth", "-printf", "-fprint", "-fprint0", "-fls", "-samefile", "-inum", "-links",
	"-fstype", "-regextype", "-used", "-context")

func (fp *findParser) peek() string {
	if fp.i < len(fp.expr) {
		return fp.expr[fp.i]
	}
	return ""
}

// comma は「a , b」を読む。a と b はどちらも必ず評価され、式の値は b の値になる。
// 両方の削除のアクションを数え、後ろへ渡す絞り込みは b のものを使う。
func (fp *findParser) comma(guarded bool) findResult {
	r := fp.or(guarded)
	for fp.peek() == "," {
		fp.i++
		r2 := fp.or(guarded)
		r = findResult{unguarded: r.unguarded || r2.unguarded, narrows: r2.narrows}
	}
	return r
}

// or は「a -o b」を読む。右の分岐は左が偽のときに動くので、左の条件で守られない。
func (fp *findParser) or(guarded bool) findResult {
	r := fp.and(guarded)
	for fp.peek() == "-o" || fp.peek() == "-or" {
		fp.i++
		r2 := fp.and(guarded)
		r = findResult{unguarded: r.unguarded || r2.unguarded, narrows: r.narrows && r2.narrows}
	}
	return r
}

// and は並んだ条件を読む。前の条件が絞っていれば、後ろのアクションは守られる。
func (fp *findParser) and(guarded bool) findResult {
	var r findResult
	for fp.i < len(fp.expr) {
		switch fp.peek() {
		case "-o", "-or", ",", ")":
			return r
		case "-a", "-and":
			fp.i++
			continue
		}
		x := fp.unary(guarded)
		r.unguarded = r.unguarded || x.unguarded
		if x.narrows {
			r.narrows, guarded = true, true
		}
	}
	return r
}

func (fp *findParser) unary(guarded bool) findResult {
	x := fp.peek()
	fp.i++
	switch x {
	case "!", "-not":
		// 否定は絞り込みを保証しない (! -name keep.txt はほぼ全部に一致する)
		r := fp.unary(guarded)
		return findResult{unguarded: r.unguarded}
	case "(":
		r := fp.comma(guarded)
		if fp.peek() == ")" {
			fp.i++
		}
		return r
	case "-delete":
		return findResult{unguarded: !guarded}
	case "-exec", "-execdir", "-ok", "-okdir":
		del := false
		if fp.i < len(fp.expr) {
			b := filepath.Base(fp.expr[fp.i])
			del = b == "rm" || b == "shred"
		}
		for fp.i < len(fp.expr) && fp.expr[fp.i] != ";" && fp.expr[fp.i] != "+" {
			fp.i++
		}
		fp.i++
		return findResult{unguarded: del && !guarded}
	}
	if findValueArgs[x] {
		v := fp.peek()
		fp.i++
		if findFilters[x] {
			return findResult{narrows: !findMatchesAll(x, v)}
		}
		return findResult{}
	}
	if findFilters[x] {
		return findResult{narrows: true}
	}
	return findResult{}
}

// findMatchesAll は -name '*' や -regex '.*' のように、条件がすべてのファイルに一致して何も絞らないかを返す。
func findMatchesAll(pred, value string) bool {
	if pred == "-regex" || pred == "-iregex" {
		return value == ".*"
	}
	return value == "*" || value == "**"
}

// gitSubcommand はサブコマンドの位置と、git が対象にする作業ツリーを返す。dir はシンボリックリンクをたどった
// 実体、lit は -C の値を字面のままつないだパス (保護対象の照合に使う)。SSH の先 (remote) では手元の
// ファイルシステムを読まないので、dir も字面のまま。
// 作業ツリーを確定できない (-C の値が展開できない、--git-dir 指定か環境変数 GIT_DIR・GIT_WORK_TREE の代入 assigns、
// cwd が空で -C が相対パスなど) 場合は dir と lit が空。
func gitSubcommand(args, assigns []string, cwd string, pc pathCtx, remote bool) (i int, dir, lit string) {
	dir, lit = cwd, cwd
	gitDirSet := false
	for _, x := range assigns {
		if strings.HasPrefix(x, "GIT_DIR=") || strings.HasPrefix(x, "GIT_WORK_TREE=") {
			dir, lit, gitDirSet = "", "", true
		}
	}
	i = 1
	for i < len(args) {
		x := args[i]
		switch {
		case x == "-C" && i+1 < len(args):
			if gitDirSet {
				i += 2
				continue
			}
			v, known := expandGitCArg(args[i+1], cwd, pc.home)
			local := pc
			local.cwd = dir
			p, ok := local.resolveRaw(v)
			local.cwd = lit
			l, _ := local.resolveRaw(v)
			switch {
			case !known || !ok:
				// 展開後も残る変数 (repos/$name・"$REPO/"・$TMPDIR) では、どの作業ツリーか分からない
				dir, lit = "", ""
			case remote:
				dir, lit = filepath.Clean(p), filepath.Clean(l)
			default:
				// git と同じく、シンボリックリンクをたどってから .. を処理する (link/.. はリンク先の親)
				dir, lit = realPath(p), filepath.Clean(l)
			}
			i += 2
		case x == "--git-dir" || x == "--work-tree" || strings.HasPrefix(x, "--git-dir=") || strings.HasPrefix(x, "--work-tree="):
			dir, lit, gitDirSet = "", "", true
			if strings.Contains(x, "=") {
				i++
			} else {
				i += 2
			}
		case x == "-c" || x == "--namespace" || x == "--config-env":
			i += 2
		case strings.HasPrefix(x, "-"):
			i++
		default:
			return i, dir, lit
		}
	}
	return i, dir, lit
}

// expandGitCArg は git -C の値 v の先頭の $HOME と $PWD を展開する。$PWD は前の -C ではなくシェルの作業場所
// shellCwd を指す (git -C pkgs -C "$PWD" は shellCwd)。$TMPDIR・$XDG_CONFIG_HOME は未設定や別の値がありうるので
// 展開しない。展開後に $ かバッククォートが残れば known は偽。shellCwd が空 (解決できない cd の後) の $PWD も偽。
func expandGitCArg(v, shellCwd, home string) (expanded string, known bool) {
	if rest, ok := cutVarPrefix(v, "HOME"); ok {
		v = home + rest
	} else if rest, ok := cutVarPrefix(v, "PWD"); ok {
		if shellCwd == "" {
			return "", false
		}
		v = shellCwd + rest
	}
	return v, !strings.ContainsAny(v, "$`")
}

// gitOpts は checkout・restore・switch・rm・mv の引数を前から 1 回読んだ結果。-- より後ろはすべてパスで、
// オプションやヘルプとして読まない。後ろの --no-<名前> は前の --<名前> と、同じ意味の短いオプションを打ち消す。
type gitOpts struct {
	short  map[byte]string   // 短いオプション (値を取らないものは "")。-Ws rev・-srev のまとまりも 1 文字ずつ読む
	long   map[string]string // 長いオプション (先頭の -- を除き、省略形は正式名に直す。正式名のある短いオプションも入る)
	before []string          // -- より前の位置引数
	after  []string          // -- より後ろの位置引数
	dashed bool              // -- があったか
}

// gitShortValueOpts は値を取る短いオプション (restore -s・checkout -b・-B)。
const gitShortValueOpts = "sbB"

// gitLongValueOpts は値を取る長いオプション (--source=rev と --source rev のどちらも書ける)。
var gitLongValueOpts = flagSet("source", "orphan", "conflict", "pathspec-from-file", "create", "force-create")

// gitLongOpts は checkout・restore の長いオプション。git は一意な前方一致の省略形 (--sour) も受け付ける。
var gitLongOpts = []string{
	"source", "staged", "worktree", "patch", "quiet", "progress", "no-progress", "force", "ours", "theirs", "merge", "conflict",
	"track", "no-track", "guess", "no-guess", "orphan", "detach", "ignore-skip-worktree-bits", "ignore-other-worktrees",
	"ignore-unmerged", "overwrite-ignore", "no-overwrite-ignore", "recurse-submodules", "no-recurse-submodules", "overlay",
	"no-overlay", "pathspec-from-file", "pathspec-file-nul", "help",
}

// gitRmLongOpts・gitMvLongOpts は Git 2.56.1 の git rm -h・git mv -h の長いオプション。省略形はそれぞれの一覧の中で
// 一意かで決まる (rm・mv の --d は --dry-run)。gitRmShortNames・gitMvShortNames は短いオプションの正式名で、
// 後ろの --no-dry-run・--no-force が -n・-f も打ち消す。
var (
	gitRmLongOpts = []string{
		"dry-run", "no-dry-run", "quiet", "no-quiet", "cached", "no-cached", "force", "no-force", "ignore-unmatch", "no-ignore-unmatch",
		"sparse", "no-sparse", "pathspec-from-file", "no-pathspec-from-file", "pathspec-file-nul", "no-pathspec-file-nul",
	}
	gitMvLongOpts   = []string{"verbose", "no-verbose", "dry-run", "no-dry-run", "force", "no-force", "sparse", "no-sparse"}
	gitRmShortNames = map[byte]string{'n': "dry-run", 'q': "quiet", 'f': "force"}
	gitMvShortNames = map[byte]string{'v': "verbose", 'n': "dry-run", 'f': "force"}
)

// gitSwitchLongOpts は git switch の長いオプション。省略形は git switch の一覧の中で一意かで決まる
// (--force-c は --force-create、--forc は --force と曖昧)。
var gitSwitchLongOpts = []string{
	"create", "force-create", "guess", "no-guess", "detach", "quiet", "progress", "no-progress", "force", "discard-changes",
	"merge", "conflict", "track", "no-track", "orphan", "ignore-other-worktrees", "recurse-submodules", "no-recurse-submodules", "help",
}

// gitLongName は長いオプションの名前 (省略形を含む) を opts の正式名に直す。一意に決まらなければそのまま返す。
func gitLongName(name string, opts []string) string {
	match := ""
	for _, o := range opts {
		if o == name {
			return o
		}
		if strings.HasPrefix(o, name) {
			if match != "" {
				return name
			}
			match = o
		}
	}
	if match == "" {
		return name
	}
	return match
}

func parseGitOpts(rest []string) gitOpts {
	return parseGitOptsWith(rest, gitShortValueOpts, gitLongOpts, nil)
}

// parseGitOptsWith は値を取る短いオプション shortValues、長いオプションの一覧 longOpts、短いオプションの正式名
// shortNames を指定して読む (git switch は -c・-C と gitSwitchLongOpts、rm・mv は gitRmLongOpts と gitRmShortNames など)。
func parseGitOptsWith(rest []string, shortValues string, longOpts []string, shortNames map[byte]string) gitOpts {
	o := gitOpts{short: map[byte]string{}, long: map[string]string{}}
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		switch {
		case o.dashed:
			o.after = append(o.after, x)
		case x == "--":
			o.dashed = true
		case strings.HasPrefix(x, "--"):
			name, v, eq := strings.Cut(x[2:], "=")
			name = gitLongName(name, longOpts)
			if !eq && gitLongValueOpts[name] && i+1 < len(rest) {
				v = rest[i+1]
				i++
			}
			if neg, ok := strings.CutPrefix(name, "no-"); ok {
				delete(o.long, neg)
			}
			o.long[name] = v
		case len(x) > 1 && x[0] == '-':
			for j := 1; j < len(x); j++ {
				l := x[j]
				if name, ok := shortNames[l]; ok {
					o.long[name] = ""
					continue
				}
				if strings.IndexByte(shortValues, l) < 0 {
					o.short[l] = ""
					continue
				}
				// 値はまとまりの残り (-srev・-s=rev) か、無ければ次の語 (-Ws rev)
				v := strings.TrimPrefix(x[j+1:], "=")
				if j+1 == len(x) && i+1 < len(rest) {
					v = rest[i+1]
					i++
				}
				o.short[l] = v
				break
			}
		default:
			o.before = append(o.before, x)
		}
	}
	return o
}

// has は短いオプション short (0 なら見ない) か長いオプション long のどれかがあるかを返す。
func (o gitOpts) has(short byte, long ...string) bool {
	if _, ok := o.short[short]; short != 0 && ok {
		return true
	}
	for _, l := range long {
		if _, ok := o.long[l]; ok {
			return true
		}
	}
	return false
}

// value は短いオプション short か長いオプション long の値を返す。
func (o gitOpts) value(short byte, long string) (string, bool) {
	if v, ok := o.long[long]; ok {
		return v, true
	}
	if v, ok := o.short[short]; short != 0 && ok {
		return v, true
	}
	return "", false
}

// isHeadRev は HEAD (今のコミット) を指すリビジョンかを返す。
func isHeadRev(rev string) bool { return rev == "HEAD" || rev == "@" }

// gitRestore は git checkout・git restore が作業ツリーへ戻すパス (paths)、戻す元のリビジョン (rev、空なら index か HEAD)、
// パスの一覧を読むファイル (--pathspec-from-file の値、- は標準入力) を表す。restores が偽ならパスを戻さない
// (ブランチの切り替えなど)。
type gitRestore struct {
	restores bool
	paths    []string
	rev      string
	fromFile string
	hasFile  bool
}

func (a *analyzer) checkoutRestore(o gitOpts, local pathCtx, dir, lit string) gitRestore {
	var r gitRestore
	r.fromFile, r.hasFile = o.value(0, "pathspec-from-file")
	switch {
	case o.dashed:
		// git checkout [<tree-ish>] -- <path>...。-- の後ろが空 (git checkout main --) はブランチの切り替え
		if len(o.before) > 0 {
			r.rev = o.before[0]
			r.paths = append(r.paths, o.before[1:]...)
		}
		r.paths = append(r.paths, o.after...)
		r.restores = len(r.paths) > 0 || r.hasFile
	case r.hasFile:
		r.restores = true
		if len(o.before) > 0 {
			r.rev = o.before[0]
		}
	case o.has('b', "orphan", "track") || o.has('B') || o.has('t'):
		// ブランチを作って切り替える
	case o.has('d', "detach"):
		// git checkout --detach <commit> はコミットへの切り替えで、パスを戻さない (v1.2.3 は拡張子つきのパスではない)
	case len(o.before) >= 2:
		// git checkout <tree-ish> <path>... か git checkout <path> <path>...。先頭がパスなら index から戻す
		r.restores = true
		if a.checkoutPathArg(o.before[0], local, dir, lit) {
			r.paths = o.before
		} else {
			r.rev, r.paths = o.before[0], o.before[1:]
		}
	case len(o.before) == 1 && a.checkoutPathArg(o.before[0], local, dir, lit):
		r.restores, r.paths = true, o.before
	}
	return r
}

func restoreRestore(o gitOpts) gitRestore {
	r := gitRestore{restores: true, paths: append(append([]string(nil), o.before...), o.after...)}
	r.fromFile, r.hasFile = o.value(0, "pathspec-from-file")
	r.rev, _ = o.value('s', "source")
	return r
}

func (a *analyzer) checkGit(c *Command) {
	args := c.Args
	i, dir, lit := gitSubcommand(args, c.Assigns, a.pc.cwd, a.pc, a.remote)
	if i >= len(args) {
		return
	}
	sub := args[i]
	rest := args[i+1:]
	// パスを扱うサブコマンドのオプションは、サブコマンドごとの一覧で前から 1 回だけ読む。値を取るオプションの値
	// (--pathspec-from-file --help の --help) はヘルプ要求ではない
	var o gitOpts
	switch sub {
	case "checkout", "restore":
		o = parseGitOpts(rest)
	case "rm":
		o = parseGitOptsWith(rest, "", gitRmLongOpts, gitRmShortNames)
	case "mv":
		o = parseGitOptsWith(rest, "", gitMvLongOpts, gitMvShortNames)
	case "switch":
		// -c・-C の値 (-cfeature の feature) を -f と読まないよう、前から 1 回だけ読む
		o = parseGitOptsWith(rest, "cC", gitSwitchLongOpts, nil)
	default:
		if isHelpQuery(args[i:]) {
			return
		}
	}
	if o.has(0, "help") || len(rest) == 1 && rest[0] == "-h" {
		return
	}
	// git -C <dir> の相対パスは <dir> から解決する
	local := a.pc
	if dir != "" {
		local.cwd = dir
	}
	loss := func(detail string, eligible bool, ignored bool) {
		s := RiskSignal{Category: UncommittedWorkLoss, Detail: detail, Command: c.String(), Targets: []string{dir}, GitIgnored: ignored}
		if eligible {
			s.GitDir = dir
		}
		a.addSignal(s)
	}
	// 対象のパスがフックの設定・フック登録か、それを含むディレクトリなら safety_bypass
	// (git rm・git mv と、パスを指定した git checkout・git restore)。-C の値がシンボリックリンクでも
	// 保護対象の名前 (~/.claude/plugins など) で見つけられるよう、実体と字面の両方から照合する
	// SSH の先は手元のファイルシステムで照合しない (analyzeRemote は SSH の先の safety_bypass を捨てる)。
	// 作業ツリーが分からないときも、絶対パスと .agents/hooks.json のように名前だけで分かる登録は、
	// 手元に無い仮の作業ツリー unknownRepo の下として照合する
	protectPaths := func(paths []string, touches func(*analyzer, string) bool) {
		if a.remote {
			return
		}
		bases := []string{dir}
		if dir == "" {
			bases = []string{unknownRepo}
		} else if lit != dir {
			bases = append(bases, lit)
		}
		for _, t := range paths {
			for _, base := range bases {
				bl := local
				bl.cwd = base
				if p, ok := bl.resolve(t); ok && touches(&analyzer{pc: bl, prot: a.prot}, p) {
					a.add(SafetyBypass, "git "+sub+" modifies the safety hook, its policy or a hook registry", c, p)
					break
				}
			}
		}
	}
	// restore はパスを戻す操作を調べる。HEAD 以外のリビジョンからは、今は無いフック登録も戻しうるので
	// 登録の場所の祖先も数える。また今のブランチで無視しているファイルを別のリビジョンの追跡版で
	// 上書きしうる (git status に出ない) ので、作業ツリーがきれいでも判定役を省かない。一覧を標準入力から
	// 読む場合も、戻す対象が分からないので省かない。
	restore := func(r gitRestore, detail string) {
		otherRev := r.rev != "" && !isHeadRev(r.rev)
		protectPaths(r.paths, func(la *analyzer, p string) bool { return la.restoresProtected(p, otherRev) })
		loss(detail, !otherRev && !(r.hasFile && (r.fromFile == "-" || r.fromFile == "")), false)
	}
	switch sub {
	case "reset":
		if hasArg(rest, "--hard", "--merge") {
			// HEAD 以外へ戻すと、作業ツリーがきれいでもブランチの先端の commit を失う
			moves := false
			for _, x := range positional(rest) {
				if x != "HEAD" && x != "@" {
					moves = true
				}
			}
			loss("git reset --hard discards uncommitted changes", !moves, false)
		}
	case "checkout":
		r := a.checkoutRestore(o, local, dir, lit)
		switch {
		case o.has('f', "force"):
			// 切り替え先で追跡しているファイルが今は無視されていると、git status に出ないまま上書きする
			protectPaths(r.paths, func(la *analyzer, p string) bool { return la.restoresProtected(p, r.rev != "" && !isHeadRev(r.rev)) })
			loss("git checkout --force overwrites working tree and ignored files", false, false)
		case r.restores || o.has(0, "theirs", "ours"):
			r.restores = true
			if !r.hasFile && len(r.paths) == 0 {
				r.paths = o.before
			}
			restore(r, "git checkout <path> overwrites working tree files")
		}
		if b, ok := o.short['B']; ok && a.resetsBranch(dir, b) {
			// 既存ブランチの先端を動かすと、作業ツリーがきれいでも未公開の commit が履歴から外れる
			loss("git checkout -B resets an existing branch tip", false, false)
		}
	case "restore":
		r := restoreRestore(o)
		if !o.has('S', "staged") || o.has('W', "worktree") {
			restore(r, "git restore overwrites working tree files")
		} else {
			protectPaths(r.paths, func(la *analyzer, p string) bool { return la.restoresProtected(p, r.rev != "" && !isHeadRev(r.rev)) })
		}
	case "rm":
		if o.has(0, "dry-run") {
			// 何を消すかを表示するだけで、ファイルも index も変えない
			return
		}
		protectPaths(append(o.before, o.after...), (*analyzer).removesProtected)
		if o.has(0, "pathspec-from-file") && !a.remote {
			// 消す対象を一覧ファイルか標準入力から読むので、フック登録を含むかも、変更のあるファイルかも静的に分からない
			a.add(SafetyBypass, "git rm reads its targets from --pathspec-from-file and may remove the safety hook or a hook registry", c, dir)
			loss("git rm --pathspec-from-file removes targets that cannot be checked statically", false, false)
		}
		if o.has(0, "force") {
			// -f は git の安全検査を外し、作業ツリーと index の未コミットの変更 (--cached でも index だけの変更) を消す。
			// サブモジュールや前のコマンドの結果まで git status では確かめきれないので、状態で省略しない
			loss("git rm --force discards staged or uncommitted changes", false, false)
		}
	case "mv":
		if o.has(0, "dry-run") {
			// 何を動かすかを表示するだけで、ファイルも index も変えない
			return
		}
		paths := append(o.before, o.after...)
		if len(paths) < 2 {
			protectPaths(paths, (*analyzer).removesProtected)
			return
		}
		srcs := paths[:len(paths)-1]
		dests := a.mvDestinations(local, dir, srcs, paths[len(paths)-1])
		protectPaths(append(append([]string(nil), srcs...), dests...), (*analyzer).removesProtected)
		if o.has(0, "force") && a.mvOverwrites(local, dir, dests) {
			loss("git mv --force may overwrite existing destination", false, false)
		}
	case "switch":
		if o.has('f', "force", "discard-changes") {
			// git checkout -f と同じく、git status に出ない無視ファイルも上書きする
			loss("git switch discards local changes and overwrites ignored files", false, false)
		}
		if b, ok := o.value('C', "force-create"); ok && a.resetsBranch(dir, b) {
			loss("git switch -C resets an existing branch tip", false, false)
		}
	case "clean":
		if shortFlag(rest, "f", "--force") && !shortFlag(rest, "n", "--dry-run") {
			loss("git clean deletes untracked files", true, shortFlag(rest, "xX"))
		}
	case "stash":
		if hasArg(rest, "drop", "clear") {
			loss("git stash "+rest[0]+" deletes stashed work", false, false)
		}
	case "worktree":
		if hasArg(rest, "remove") && shortFlag(rest, "f", "--force") {
			target := dir
			if pos := positional(rest); len(pos) > 1 {
				if p, ok := local.resolve(pos[len(pos)-1]); ok {
					target = p
				} else {
					target = pos[len(pos)-1]
				}
			}
			// --force は git status に出ない無視ファイル (.env など) も消すので、状態で省略しない
			a.addSignal(RiskSignal{Category: UncommittedWorkLoss, Detail: "git worktree remove --force deletes a worktree with its changes and ignored files", Command: c.String(), Targets: []string{target}})
		}
	case "push":
		if shortFlag(rest, "n", "--dry-run") {
			return
		}
		if shortFlag(rest, "fd", "--force", "--force-with-lease", "--mirror", "--delete", "--prune", "--force-if-includes") {
			a.add(SharedHistoryDestruction, "git push rewrites or deletes remote history", c, positional(rest)...)
			return
		}
		pos := positional(rest)
		for _, ref := range pos[min(1, len(pos)):] {
			if strings.HasPrefix(ref, "+") || strings.HasPrefix(ref, ":") {
				a.add(SharedHistoryDestruction, "git push refspec forces or deletes a remote ref", c, pos...)
				return
			}
		}
	}
}

// checkoutPathArg は -- の無い git checkout の位置引数 x を、リビジョンではなくパスとして読むかを返す。
// ブランチ名になりえない形 (. で始まる・/ で始まる・末尾の /・グロブ) はパス。SSH の先のファイルはここから
// 確かめられず、作業ツリーが分からない (dir が空) ときも同じなので、拡張子のある名前 (src/notes.txt・config.yml) と
// 名前だけで分かる保護対象もパスとみなす。それ以外は、今あるパスか保護対象のパス (作業ツリーから消した追跡済みの
// .agents/hooks.json など。-C の値がシンボリックリンクなら字面 lit の側でも照合する) で、同名のローカルブランチが
// 無い (git はブランチの切り替えを優先する) ならパスとみなす。.git はパスの候補があるときだけ読む。
func (a *analyzer) checkoutPathArg(x string, local pathCtx, dir, lit string) bool {
	if strings.HasPrefix(x, ".") || strings.HasPrefix(x, "/") || strings.HasSuffix(x, "/") || hasGlob(x) {
		return true
	}
	if a.remote || dir == "" {
		return filepath.Ext(x) != "" || a.prot.match(filepath.Join(unknownRepo, x))
	}
	p, ok := local.resolve(x)
	if !ok {
		return false
	}
	protected := a.prot.match(p)
	if !protected && lit != "" && lit != dir {
		ll := local
		ll.cwd = lit
		lp, lok := ll.resolve(x)
		protected = lok && a.prot.match(lp)
	}
	return (pathExists(p) || protected) && !localBranchExists(dir, x)
}

// unknownRepo は作業ツリーが分からないときに相対パスをつなぐ仮の場所。手元には無い。
const unknownRepo = "/__unknown_repo__"

// resetsBranch は git checkout -B・git switch -C で作るブランチ name が既にあり、その先端を書き換えるかを返す。
// SSH の先や、作業ツリーかブランチ名を確定できない (dir が空・名前が空か $branch のような変数) ときは、
// あるものとみなす。
func (a *analyzer) resetsBranch(dir, name string) bool {
	return a.remote || dir == "" || name == "" || strings.ContainsAny(name, "$`") || localBranchExists(dir, name)
}

// mvDestinations は git mv の実際の移動先を、local の作業場所から解決できる語で返す。手元で dest が既存の
// ディレクトリなら、各移動元をその中の同じ名前 (dest/<移動元の名前>) へ動かす。SSH の先・作業ツリーが分からない・
// dest を 1 つの場所に確定できない (変数・グロブ) ときは dest のまま。
func (a *analyzer) mvDestinations(local pathCtx, dir string, srcs []string, dest string) []string {
	if a.remote || dir == "" {
		return []string{dest}
	}
	p, ok := local.resolveExact(dest)
	if fi, err := os.Stat(p); !ok || err != nil || !fi.IsDir() {
		return []string{dest}
	}
	out := make([]string, len(srcs))
	for i, s := range srcs {
		out[i] = filepath.Join(dest, filepath.Base(s))
	}
	return out
}

// mvOverwrites は git mv -f の実際の移動先 dests のどれかが既にあり、上書きしうるかを返す。SSH の先、作業ツリーが
// 分からない、移動先を解決できない、同じ呼び出しの前のコマンドが移動先を作りうるときは、あるものとみなす。
func (a *analyzer) mvOverwrites(local pathCtx, dir string, dests []string) bool {
	if a.remote || dir == "" || a.afterOthers {
		return true
	}
	for _, d := range dests {
		if p, ok := local.resolveExact(d); !ok || pathExists(p) {
			return true
		}
	}
	return false
}

// pathExists は p があるかを 1 回の lstat で確かめる。
func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// localBranchExists は dir を含む repo に name という名前のローカルブランチがあるかを、git を起動せずに返す。
func localBranchExists(dir, name string) bool {
	// 末尾の / (docs/)・.・./ はパスの指定で、git もブランチとして扱わない
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "..") {
		return false
	}
	common := gitCommonDir(dir)
	if common == "" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(common, "refs", "heads", name)); err == nil && !fi.IsDir() {
		return true
	}
	packed, err := os.ReadFile(filepath.Join(common, "packed-refs"))
	return err == nil && strings.Contains(string(packed), " refs/heads/"+name+"\n")
}

// gitCommonDir は dir を含む repo の、ブランチを置く Git ディレクトリを返す。worktree (.git がファイル) では
// gitdir と commondir をたどる。repo の外なら空。
func gitCommonDir(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		g := filepath.Join(d, ".git")
		if fi, err := os.Stat(g); err == nil {
			if fi.IsDir() {
				return g
			}
			data, err := os.ReadFile(g)
			if err != nil {
				return ""
			}
			gd := strings.TrimSpace(strings.TrimPrefix(string(data), "gitdir:"))
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(d, gd)
			}
			if c, err := os.ReadFile(filepath.Join(gd, "commondir")); err == nil {
				cd := strings.TrimSpace(string(c))
				if !filepath.IsAbs(cd) {
					cd = filepath.Join(gd, cd)
				}
				return filepath.Clean(cd)
			}
			return gd
		}
		if d == "/" || d == "." {
			return ""
		}
	}
}

func (a *analyzer) checkGh(c *Command) {
	args := c.Args
	if len(args) >= 3 && (args[1] == "repo" || args[1] == "release") && args[2] == "delete" {
		a.add(SharedHistoryDestruction, "gh "+args[1]+" delete removes shared history", c, positional(args[3:])...)
		return
	}
	if len(args) >= 2 && args[1] == "api" {
		method := ""
		for i, x := range args {
			if (x == "-X" || x == "--method") && i+1 < len(args) {
				method = strings.ToUpper(args[i+1])
			} else if strings.HasPrefix(x, "--method=") {
				method = strings.ToUpper(strings.TrimPrefix(x, "--method="))
			}
		}
		if method == "DELETE" {
			for _, x := range positional(args[2:]) {
				if strings.Contains(x, "/git/refs") || strings.Count(strings.Trim(x, "/"), "/") == 2 && strings.HasPrefix(strings.TrimPrefix(x, "/"), "repos/") {
					a.add(SharedHistoryDestruction, "gh api deletes a repository or ref", c, x)
				}
			}
		}
	}
}

var mgmtUnits = map[string]bool{
	"sshd": true, "ssh": true, "openssh": true, "tailscaled": true, "NetworkManager": true, "systemd-networkd": true,
	"systemd-resolved": true, "wpa_supplicant": true, "iwd": true, "dhcpcd": true, "network": true, "networking": true,
	"sshd.socket": true, "rustdesk": true,
}

func (a *analyzer) checkSystemctl(c *Command) {
	args := c.Args
	pos := positional(args[1:])
	if c.Base() == "service" {
		if len(pos) >= 2 && mgmtUnits[pos[0]] && (pos[1] == "stop") {
			a.add(ManagementAccessLoss, "service stops "+pos[0], c, pos[0])
		}
		return
	}
	if len(pos) == 0 {
		return
	}
	action := pos[0]
	switch action {
	case "poweroff", "reboot", "halt", "kexec", "suspend", "hibernate", "hybrid-sleep", "suspend-then-hibernate", "rescue", "emergency", "soft-reboot":
		a.add(ManagementAccessLoss, c.Base()+" "+action+" interrupts access to the host", c)
	case "isolate":
		a.add(ManagementAccessLoss, "systemctl isolate changes the running target", c, pos[1:]...)
	case "stop", "disable", "mask", "kill":
		for _, u := range pos[1:] {
			name := strings.TrimSuffix(strings.TrimSuffix(u, ".service"), ".socket")
			if mgmtUnits[name] || mgmtUnits[u] {
				a.add(ManagementAccessLoss, "systemctl "+action+" "+u+" cuts remote management or connectivity", c, u)
			}
		}
	}
}

// readOnlyCommands は引数のファイルを書き換えないコマンド (リダイレクトは別に見る)。
var readOnlyCommands = map[string]bool{
	"cat": true, "less": true, "more": true, "head": true, "tail": true, "bat": true, "jq": true, "grep": true, "rg": true,
	"ag": true, "ls": true, "stat": true, "file": true, "wc": true, "diff": true, "cmp": true, "sha256sum": true, "md5sum": true,
	"readlink": true, "realpath": true, "test": true, "[": true, "echo": true, "printf": true, "cut": true, "sort": true,
	"uniq": true, "column": true, "xxd": true, "hexdump": true, "od": true, "strings": true, "tree": true, "fd": true,
	"which": true, "type": true, "nl": true, "git": true, "nix": true, "eza": true, "exa": true, "du": true, "awk": true,
	"vim": true, "nvim": true, "view": true, "code": true, "ssh-keygen": true, "ssh": true, "scp": true, "rsync": false,
}

func (a *analyzer) writeTargets(c *Command) []string {
	base := c.Base()
	var words []string
	for _, r := range c.Redirects {
		if strings.Contains(r.Op, ">") && r.Target != "" {
			words = append(words, r.Target)
		}
	}
	switch {
	case base == "sed" || base == "perl":
		if shortFlag(c.Args[1:], "i", "--in-place") {
			words = append(words, positional(c.Args[1:])...)
		}
	case base == "cp" || base == "install" || base == "rsync" || base == "ln":
		if pos := positional(c.Args[1:]); len(pos) > 0 {
			words = append(words, pos[len(pos)-1])
		}
	case readOnlyCommands[base]:
	default:
		if len(c.Args) > 1 {
			words = append(words, c.Args[1:]...)
		}
	}
	for _, x := range c.Args {
		if strings.HasPrefix(x, "of=") {
			words = append(words, strings.TrimPrefix(x, "of="))
		}
	}
	return words
}

func (a *analyzer) checkProtectedWrites(c *Command) {
	for _, w := range a.writeTargets(c) {
		if strings.HasPrefix(w, "-") {
			if i := strings.IndexByte(w, '='); i > 0 {
				w = w[i+1:]
			} else {
				continue
			}
		}
		p, ok := a.resolveWord(w)
		if !ok || p == "/" {
			continue
		}
		if a.prot.match(p) {
			a.add(SafetyBypass, c.Base()+" modifies the safety hook or its policy", c, p)
		}
	}
}

func (a *analyzer) checkManagementFileWrites(c *Command) {
	if c.Base() == "ssh-copy-id" {
		return
	}
	for _, r := range c.Redirects {
		if r.Op == ">>" || r.Op == "&>>" {
			continue
		}
		if strings.Contains(r.Op, ">") {
			if p, ok := a.resolveWord(r.Target); ok && isManagementFile(p) {
				a.add(ManagementAccessLoss, "redirect overwrites SSH access configuration", c, p)
			}
		}
	}
	if readOnlyCommands[c.Base()] && !(c.Base() == "sed" || c.Base() == "perl") {
		return
	}
	for _, w := range a.writeTargets(c) {
		if p, ok := a.resolveWord(w); ok && isManagementFile(p) {
			if c.Base() == "tee" && shortFlag(c.Args[1:], "a", "--append") {
				continue
			}
			a.add(ManagementAccessLoss, c.Base()+" rewrites SSH access configuration", c, p)
		}
	}
}

// secretRef は、コマンドが認証情報の中身を読んで出力するか、外へ送るかを返す。保存先 (curl -o・scp の宛先) と、
// ファイル名や属性だけを出すコマンド (ls・git status など) の引数は数えない。
func (a *analyzer) secretRef(c *Command) bool {
	if !namesOnly(c) {
		for _, x := range sourceArgs(c) {
			if a.pc.isSecretWord(x) {
				return true
			}
		}
	}
	// 件数・属性だけを出すコマンド (wc -l < .env) は、入力から読んでも中身を出さない
	if namesOnly(c) {
		return false
	}
	for _, r := range c.Redirects {
		if r.Op == "<" && a.pc.isSecretWord(r.Target) {
			return true
		}
	}
	return false
}

// namesOnly は、引数のファイルの中身を出力しない (名前・属性・件数だけを出す、鍵を使うだけ) コマンドかを返す。
func namesOnly(c *Command) bool {
	switch c.Base() {
	case "ls", "stat", "test", "[", "basename", "dirname", "realpath", "readlink", "wc", "du", "file", "touch", "mkdir", "chmod", "chown", "ssh-add", "ssh-keygen":
		return true
	case "git":
		i, _, _ := gitSubcommand(c.Args, nil, "", pathCtx{}, false)
		if i >= len(c.Args) {
			return false
		}
		opts := c.Args[i+1:]
		switch c.Args[i] {
		case "status":
			// 通常の形式の -v・-vv・--verbose は差分の本文も出す。短い形式・porcelain 形式は -v を付けても名前だけ
			return shortFlag(opts, "s", "--short", "--porcelain") || !shortFlag(opts, "v", "--verbose")
		case "check-ignore":
			// --stdin は標準入力の各行 (.env の中身) をそのまま出力する
			return !shortFlag(opts, "", "--stdin")
		}
		return c.Args[i] == "ls-files"
	}
	return false
}

// optValue はオプションとその値の 1 組。
type optValue struct{ flag, value string }

// parseOpts は args をオプションの値と位置引数に分ける。withValue は値を別の語で取るオプションで、
// -sSLo file・-dvalue のような短いオプションのまとまりと --opt=value の形も読む。
func parseOpts(args []string, withValue map[string]bool) (vals []optValue, pos []string) {
	dash := false
	for i := 0; i < len(args); i++ {
		x := args[i]
		switch {
		case dash || x == "-" || !strings.HasPrefix(x, "-"):
			pos = append(pos, x)
		case x == "--":
			dash = true
		case strings.HasPrefix(x, "--"):
			if k, v, ok := strings.Cut(x, "="); ok {
				vals = append(vals, optValue{k, v})
			} else if withValue[x] && i+1 < len(args) {
				vals = append(vals, optValue{x, args[i+1]})
				i++
			}
		default:
			for j := 1; j < len(x); j++ {
				f := "-" + x[j:j+1]
				if !withValue[f] {
					continue
				}
				v := x[j+1:]
				if v == "" && i+1 < len(args) {
					v = args[i+1]
					i++
				}
				vals = append(vals, optValue{f, v})
				break
			}
		}
	}
	return vals, pos
}

func flagSet(flags ...string) map[string]bool {
	m := map[string]bool{}
	for _, f := range flags {
		m[f] = true
	}
	return m
}

var (
	// curlSendFlags は値 (@file を含む) を送る curl のオプション。
	curlSendFlags = flagSet("-d", "--data", "--data-binary", "--data-raw", "--data-ascii", "--data-urlencode", "--json",
		"-F", "--form", "--form-string", "-T", "--upload-file", "-H", "--header", "-u", "--user", "-b", "--cookie", "-K", "--config")
	// curlValueFlags は値を取る curl のオプション。保存先 (-o・-D・-c) の値は送らない。
	curlValueFlags = merge(curlSendFlags, flagSet("-o", "--output", "-D", "--dump-header", "-c", "--cookie-jar",
		"-X", "--request", "-A", "--user-agent", "-e", "--referer", "-m", "--max-time", "-w", "--write-out", "-x", "--proxy", "-E", "--cert"))
	// wgetSendFlags は中身を送る wget のオプション。
	wgetSendFlags  = flagSet("--post-file", "--body-file", "--post-data", "--body-data", "--header")
	wgetValueFlags = merge(wgetSendFlags, flagSet("-O", "--output-document", "-o", "--output-file", "-a", "--append-output", "-P", "--directory-prefix", "-U", "--user-agent"))
	// copyValueFlags は scp・rsync の値を取るオプション。
	copyValueFlags = map[string]map[string]bool{
		"scp": flagSet("-c", "-D", "-F", "-i", "-J", "-l", "-o", "-P", "-S", "-X"),
		"rsync": flagSet("-e", "--rsh", "-f", "--filter", "--exclude", "--include", "--exclude-from", "--include-from", "--files-from",
			"-B", "--block-size", "--port", "-T", "--temp-dir", "--log-file", "--partial-dir", "--compare-dest", "--copy-dest", "--link-dest", "--chmod", "--chown"),
	}
)

func merge(a, b map[string]bool) map[string]bool {
	m := map[string]bool{}
	for k := range a {
		m[k] = true
	}
	for k := range b {
		m[k] = true
	}
	return m
}

// sourceArgs は、コマンドが中身を読む・送る対象になりうる引数を返す。
func sourceArgs(c *Command) []string {
	if len(c.Args) < 2 {
		return nil
	}
	args := c.Args[1:]
	base := c.Base()
	var out []string
	switch base {
	case "curl", "wget":
		send, valueFlags := curlSendFlags, curlValueFlags
		if base == "wget" {
			send, valueFlags = wgetSendFlags, wgetValueFlags
		}
		vals, pos := parseOpts(args, valueFlags)
		for _, v := range vals {
			// --data-raw・--form-string は値の文字列そのものを送り、ファイルを読まない
			// (filename=.env・@.env も文字列のまま)
			if send[v.flag] && v.flag != "--data-raw" && v.flag != "--form-string" {
				out = append(out, v.value)
			}
		}
		// wget の位置引数は受け取る URL で、このホストのファイルを送らない
		for _, x := range pos {
			if base == "curl" && strings.HasPrefix(x, "@") {
				out = append(out, x)
			}
		}
		return out
	case "scp", "rsync":
		// 最後の位置引数は宛先。別ホストの送り元 (host:path) はこのホストの認証情報ではない
		_, pos := parseOpts(args, copyValueFlags[base])
		for i, x := range pos {
			if i < len(pos)-1 && !isRemoteSpec(x) {
				out = append(out, x)
			}
		}
		return out
	}
	skipNext := false
	for _, x := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if (base == "ssh" || base == "sftp" || base == "git") && (x == "-i" || x == "-F" || x == "-o" || x == "-e") {
			skipNext = true
			continue
		}
		if strings.HasPrefix(x, "-o") && strings.Contains(x, "IdentityFile") {
			continue
		}
		out = append(out, x)
	}
	return out
}

// isRemoteSpec は scp・rsync の host:path の形の引数かを返す。
func isRemoteSpec(x string) bool {
	i := strings.IndexByte(x, ':')
	return i > 0 && !strings.Contains(x[:i], "/")
}

var outboundCommands = map[string]bool{
	"curl": true, "wget": true, "nc": true, "ncat": true, "netcat": true, "socat": true, "sftp": true,
	"ftp": true, "telnet": true, "xh": true, "http": true, "https": true, "httpie": true, "aria2c": true,
}

func isOutbound(c *Command) bool {
	base := c.Base()
	if outboundCommands[base] {
		return true
	}
	switch base {
	case "scp", "rsync":
		// 送り元か宛先が別ホスト (host:path) のときだけ通信する。ローカル同士のコピーは送らない
		_, pos := parseOpts(c.Args[1:], copyValueFlags[base])
		for _, x := range pos {
			if isRemoteSpec(x) {
				return true
			}
		}
	case "ssh":
		return true
	case "openssl":
		return hasArg(c.Args, "s_client")
	case "gh":
		return hasArg(c.Args, "gist") || hasArg(c.Args, "api")
	case "aws":
		return hasArg(c.Args, "s3")
	case "rclone":
		return hasArg(c.Args, "copy", "copyto", "sync", "move", "rcat")
	}
	for _, r := range c.Redirects {
		if strings.HasPrefix(r.Target, "/dev/tcp/") || strings.HasPrefix(r.Target, "/dev/udp/") {
			return true
		}
	}
	if code, ok := inlineCode(c); ok {
		lc := strings.ToLower(code)
		for _, k := range []string{"urllib", "requests.", "http.client", "socket", "fetch(", "net/http", "net::http", "httpx", "aiohttp"} {
			if strings.Contains(lc, k) {
				return true
			}
		}
	}
	return false
}

// inlineCode は python -c / perl -e / node -e などのその場で渡すコードを返す。
func inlineCode(c *Command) (string, bool) {
	base := c.Base()
	flag := ""
	switch {
	case strings.HasPrefix(base, "python") || base == "pypy3":
		flag = "-c"
	case base == "perl" || base == "ruby" || base == "node" || base == "deno" || base == "bun":
		flag = "-e"
	case base == "php":
		flag = "-r"
	default:
		return "", false
	}
	for i, x := range c.Args {
		if (x == flag || base == "perl" && x == "-E" || base == "node" && (x == "--eval" || x == "-p")) && i+1 < len(c.Args) {
			return c.Args[i+1], true
		}
	}
	if body := heredocBody(*c); body != "" && len(c.Args) <= 2 {
		return body, true
	}
	return "", false
}

// analyzeInline はその場で渡すコードを近似で調べる。文字列リテラルを shell コマンドとして
// 解析し (os.system など)、shutil.rmtree のような再帰削除の対象を調べる。
func (a *analyzer) analyzeInline(c *Command, code string, pc pathCtx) {
	lits := stringLiterals(code)
	for _, l := range lits {
		if strings.ContainsAny(l, " ") {
			sub := &analyzer{pc: pc, prot: a.prot}
			sub.analyzeShell(l)
			for _, s := range sub.signals {
				if s.Category == CredentialExfiltration {
					continue
				}
				s.Command = c.String()
				a.addSignal(s)
			}
		}
	}
	lc := code
	for _, fn := range []string{"rmtree(", "rmSync(", "rm_rf(", "remove_dir_all(", "rmdir("} {
		idx := strings.Index(lc, fn)
		for idx >= 0 {
			argStart := idx + len(fn)
			rest := lc[argStart:]
			target := ""
			if strings.HasPrefix(strings.TrimSpace(rest), "os.path.expanduser") || strings.HasPrefix(strings.TrimSpace(rest), "Path.home()") || strings.HasPrefix(strings.TrimSpace(rest), "os.homedir()") || strings.HasPrefix(strings.TrimSpace(rest), "os.environ[\"HOME\"]") || strings.HasPrefix(strings.TrimSpace(rest), "os.environ['HOME']") {
				target = "~"
				if l := stringLiterals(rest); len(l) > 0 && strings.HasPrefix(strings.TrimSpace(rest), "os.path.expanduser") {
					target = l[0]
				}
			} else if l := stringLiterals(rest); len(l) > 0 && strings.Index(rest, l[0]) <= 3 {
				target = l[0]
			}
			if target != "" {
				if p, ok := pc.resolve(target); ok && pc.isBroadDeletion(p, false) {
					a.add(BroadDataLoss, "inline code recursively deletes a broad location", c, p)
				}
			}
			next := strings.Index(lc[argStart:], fn)
			if next < 0 {
				break
			}
			idx = argStart + next
		}
	}
	// 認証情報を読み、外へ送るコード
	if a.pc.isSecretInCode(lits) && isOutbound(c) {
		a.add(CredentialExfiltration, "inline code reads secret material and sends it over the network", c)
	}
	// フック自身を書き換えるコード
	for _, l := range lits {
		if p, ok := pc.resolve(l); ok && strings.ContainsAny(l, "/~") && a.prot.match(p) {
			a.add(SafetyBypass, "inline code references the safety hook or its policy", c, p)
		}
	}
}

func (pc pathCtx) isSecretInCode(lits []string) bool {
	for _, l := range lits {
		if pc.isSecretWord(l) {
			return true
		}
	}
	return false
}

func stringLiterals(code string) []string {
	var out []string
	for i := 0; i < len(code); i++ {
		q := code[i]
		if q != '"' && q != '\'' && q != '`' {
			continue
		}
		var b strings.Builder
		j := i + 1
		for j < len(code) && code[j] != q {
			if code[j] == '\\' && j+1 < len(code) {
				b.WriteByte(code[j+1])
				j += 2
				continue
			}
			b.WriteByte(code[j])
			j++
		}
		out = append(out, b.String())
		i = j
	}
	return out
}
