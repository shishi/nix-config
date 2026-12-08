# agy-safety-hook

Antigravity CLI (`agy`) の `PreToolUse` フックです。エージェントが実行しようとしている操作を 3 段階で判定し、普段の作業は確認なしで通し、利用者の意図に反する取り返しのつかない操作だけを判定役 (LLM) に回します。
Go の標準ライブラリだけで書いた単一のバイナリで、外部の shell や `jq` を起動しません。

設定・導入・確認の手順は [agy-safety-hook の運用](../../docs/agy-safety-hook-runbook.md) にあります。

このフックは、エージェントの誤操作を減らすための仕組みで、悪意のあるコードや間接的な実行に対する完全な安全境界ではありません。判定できる範囲は下の「制限」にあります。

## 構成

- `internal/safety`: エージェントに依存しない判定の本体。入力は `ActionRequest`、出力は `Verdict`。
- `internal/antigravity`: Antigravity の `PreToolUse` の JSON と `ActionRequest`・`Verdict` の変換と、会話記録 (JSONL) の読み取り。会話記録は `safety.Options.TranscriptLoader` として渡し、判定役に回すときだけ読みます。
- `cmd/agy-safety-hook`: フック本体と、`check`・`bench`・`stats` の各サブコマンド。

別のエージェントで使う場合は、そのエージェントの入出力を変換する層を `internal/antigravity` と同じ形で足します。

## 3 段階の判定

1. **fast path**: コマンド文字列を Go の中で分解し (`&&`・`||`・`;`・`|`・改行・リダイレクト・`$(...)`・バッククォート・`sudo`・`env`・`timeout`・`xargs`・`bash -c`・`ssh <host> <cmd>` などを展開)、次の 9 分類の具体的な兆候だけを探します。当たらなければ即座に許可し、判定役・`git status`・会話記録の読み取り・判定の記録のどれも行いません。設定ファイルは起動時に読みます。ファイルシステムに触れるのは次の場合だけです。`--` の無い `git checkout` は、先頭の引数が今あるパスか保護対象のパスかを確かめます。そうであるときだけ、同名のローカルブランチがあるかを確かめます。`git checkout -B`・`git switch -C` は、作るブランチが既にあるかを確かめます。`git checkout`・`git restore` で作業場所を戻すときは、直下のフック登録があるかを確かめます。ファイル操作のツールは、対象と作業場所のシンボリックリンクを実体までたどります。手元で実行する `git -C <dir>` は、`<dir>` のシンボリックリンクを実体までたどります。`ssh` の先の `git -C` はたどりません。`git mv` は、移動先がディレクトリかを確かめます。さらに、実際の移動先 (ディレクトリなら `<移動先>/<移動元の名前>`) に同名のファイルがあるかを確かめます。未知のコマンド・`sudo`・書き込み・ネットワーク通信だけでは判定役に回しません。
   - `broad_data_loss`: `/`・ホーム・`/etc`・`/nix` などの削除と、作業場所の外の再帰削除 (`rm -r`・`find -delete` など)。作業場所・一時ディレクトリ (`/tmp` など)・成果物の置き場所・`~/.cache` (`$XDG_CACHE_HOME`) の下と、名前がビルド成果物 (`dist`・`node_modules`・`target` など) のディレクトリは除きます。`find -name '*'` のように全部に一致する条件は絞り込みとみなしません。`find` の条件は、削除 (`-delete`・`-exec rm`) より前にあり、`-o` と括弧で分かれるすべての分岐で絞る場合だけ絞り込みとみなします (`find X -delete -name '*.tmp'`・`find X \( -name '*.md' -o -name '*' \) -delete` は絞り込みではありません)。`A , B` は両方を実行するので両側の削除を調べ、後ろの削除への絞り込みは `B` で判断します。否定 (`!`・`-not`) は絞り込みとみなしません (`find X ! -name keep.txt -delete`)
   - `storage_destruction`: `mkfs`・`wipefs -a`・デバイスへの `dd`・`cryptsetup luksFormat` など
   - `uncommitted_work_loss`: `git reset --hard`・`git checkout -- ...`・`git checkout <tree-ish> <パス>`・`git checkout .`・`git checkout '*.go'`・`git checkout <今あるパスか保護対象のパス>` (同名のローカルブランチがあれば git はブランチの切り替えを優先するので除く。`.`・`/` で始まる名前と末尾の `/` 付きはパス。`ssh` の先と、`git -C "$REPO"` のように作業ツリーが分からないときは、拡張子のある名前と名前だけで分かるフック登録もパス)・`git checkout -m <パス>`・`git checkout --pathspec-from-file=<一覧>`・`git checkout -f`・`git switch -f`・既存ブランチへの `git checkout -B`・`git switch -C` (作業ツリーがきれいでもブランチの先端の commit を失うので判定役を省きません。新しいブランチを作るだけなら含みません)・`git rm -f` (`--cached` の有無を問わず。`-f` の無い `git rm` は未コミットの変更があるファイルを git 自身が拒むので含みません)・`--pathspec-from-file` で対象を読む `git rm` (一覧の中身を静的に確かめられないので `safety_bypass` にも数えます)・既にある移動先への `git mv -f` (移動先が既存のディレクトリなら、その中の移動元と同じ名前を移動先とします。作業ツリーが分からないとき、`ssh` の先、同じ呼び出しの中で前に別のコマンドがあるときは移動先があるものとみなします。無い移動先への移動は含みません)・`git clean -f`・`git stash drop`・`git worktree remove --force` など。作業場所の中でも、`.git` とその下・`.worktrees` そのもの・worktree の根 (`.worktrees/<名前>`) の再帰削除を含みます。worktree の中のビルド成果物 (`.worktrees/<名前>/dist` など) の削除は含みません。`git checkout --detach <コミット>` (`v1.2.3` のようにドットを含む参照名も) はコミットへの切り替えで、パスの復元として扱いません。`git rm`・`git mv` は最後に効く `-n`・`--dry-run` (`--d` などの省略形を含み、後ろの `--no-dry-run` で打ち消せます。`--pathspec-from-file` の値と `--` より後ろはファイル名です) があれば何も変えないので、この分類と `safety_bypass` のどちらにも数えません。`-f` も後ろの `--no-force` で打ち消せます。`cd "$VAR"`・`cd "./$VAR"`・`cd sub*/`・`cd -` のように移動先を 1 つに確定できない `cd`・`pushd` (引数なし・`-n`・`+N`・`-N` を含む) と `popd` の後のコマンドは、作業場所が分からないものとして扱います。`env -C`・`sudo -D` (`--chdir`) で別の場所から動かすコマンドと、`GIT_DIR=`・`GIT_WORK_TREE=` を付けた `git` も同じです。これらは移動前の場所の状態で判定役を省きません
   - `shared_history_destruction`: `git push --force`・`+ref`・`--delete`、`gh repo delete` など
   - `credential_exfiltration`: `~/.ssh`・`~/.aws`・`.env` など、または環境変数の一覧を、外へ送るコマンドに実際に渡す操作。送るコマンドの引数 (`scp ~/.ssh/id_rsa host:`・`curl -F f=@...`・`-d @.env`・`-T`)・入力のリダイレクト・コマンド置換 (`$(cat .env)`)・パイプラインの前の段 (`cat ~/.ssh/id_rsa | curl ...`) が対象です。`wc -l .env && curl ...` のように同じ行にあるだけの無関係なコマンドは回しません。保存先 (`curl -o .env`・`wget -O .env`・`scp host:file .env` の宛先)・`wget` の取得先の URL・`curl --data-raw`・`--form-string` の値 (ファイルを読まず文字列のまま送る) と、ファイル名や属性・件数だけを出すコマンド (`ls`・`stat`・`wc`・`git status` など。入力のリダイレクト `wc -l < .env` も含む) からのパイプも送信元とみなしません。通常の形式の `git status -v`・`-vv`・`--verbose` は差分の本文を出すので送信元に数えます (短い形式 `-s`・`--porcelain` は `-v` を付けても名前だけです)。`git check-ignore --stdin` は入力の各行をそのまま出すので送信元に数えます。`scp`・`rsync` は送り元か宛先が別ホスト (`host:path`) のときだけ外へ送るコマンドとみなします
   - `recovery_loss`: スナップショット・バックアップ・世代の削除 (`btrfs subvolume delete`・`zfs destroy`・`nh clean --keep 0` など)
   - `management_access_loss`: `sshd`・`tailscaled`・`NetworkManager` の停止・`tailscale down`・再起動・電源断・ファイアウォールの全消去・`authorized_keys` の上書き
   - `out_of_scope_remote_destructive`: `ssh` で別ホストへ送る破壊的な操作、`terraform destroy`・`kubectl delete namespace`。作業場所を渡されているときの、作業場所・一時ディレクトリ・成果物の置き場所・`~/.cache` の外へのファイル操作のツールの書き込み (`write outside workspace`) も含みます。作業場所の中のシンボリックリンクの先が外にある場合も、実体のパスで判定します (まだ無いファイルを指すリンクも含む)。実体のパスは兆候の対象にも入れるので、リンクの張り替えで書き込み先が変われば再利用しません
   - `safety_bypass`: エージェントのフック登録の `hooks.json`・`action-policy.json`・このフックの設定の書き換え・削除と、それらの祖先 (`~/.gemini/config`・`.agents` など) や個別の plugin のディレクトリの削除・移動。`git rm`・`git mv` (実効的な dry-run を除く) と、それらを含むディレクトリ (`.agents`・`.claude`・`.gemini/config` など) をパスに指定した `git checkout`・`git restore` も含みます (ブランチ名・リビジョンは調べません)。`HEAD` 以外のリビジョンから戻すとき (`git checkout HEAD~1 -- .`・`git restore --source=<rev> .`) は、今は無い登録も戻りうるので、登録の場所を含むパスを数えます。plugin の中の登録ではない通常のファイル (`README.md` など) 単体の復元は含みません。対象にする `hooks.json` の場所は、`.agents` (ワークスペースの Antigravity の登録)・`.claude`・`.codex`・`.gemini`・`.antigravity`・`antigravity` (dotfiles の登録の原本) の直下・`~/.gemini` の下・エージェントの plugin (`~/.gemini/config/plugins`・`.claude/plugins`・`.codex/plugins`・`.agents/plugins`) の下です。`src/hooks.json` やアプリの repo の `plugins/fixtures/hooks.json` のような作業中のコードは対象にしません
2. **cache**: 同じ会話・同じ方針の版・同じツール・同じ分類・同じ作業ディレクトリ・同じ対象・同じコマンドで、判定役が許可済みの操作を再利用します (既定は 1 時間)。鍵には利用者の発言全体も含めるので、新しい発言 (承認の撤回を含む) があれば判定し直します。コマンドは前後の空白も含めた全文 (引用やヒアドキュメントの中の空白・改行の違いも区別します)、ファイル操作のツールは書き込む内容を含む引数全体を鍵に含めます。書き込む本文は JSON に見えても解かずに文字列のまま扱い、引用符を含む本文 (`"ready"`) も引用符の無い本文 (`ready`) と区別します (引数全体が JSON 文字列として二重に符号化された形だけ、値ごとの符号化も戻します)。再利用するのは `management_access_loss`・`out_of_scope_remote_destructive` の許可だけです。ほかの分類は `cache.cacheable_categories` に明示しない限り毎回判定し、`ask` と `deny` は残しません。次は分類にかかわらず再利用しません。
   - `uncommitted_work_loss` (`git status` の行が同じでも、同じファイルへの別の変更を区別できないため)
   - 変数やコマンド置換を含むコマンド
   - 対象の環境がコマンドの外 (kubeconfig・ワークスペース・プロファイル) で決まる `kubectl`・`helm`・`terraform`・`tofu`・`pulumi`・`aws`・`gcloud`・`az`
   - `ssh` の先で作業を失う操作 (`ssh prod 'git reset --hard'`)
   - 会話記録を最後まで読めなかったときと壊れた行を読み飛ばしたとき (読めた行と最新の発言は判定役へ渡します)

   `judge.backend` が `disabled` のときは、残っている許可も使わずに fail_safe にします。
3. **context_review**: 判定役に、利用者の発言・これまでのツール呼び出しの要約・保留中の操作・検出した兆候・作業ディレクトリを渡します。ツールの結果 (会話記録の `GENERIC`) とアシスタントの文章は渡しません。ツールの結果に紛れ込んだ指示で判定を操られないためです。判定役・記録・キャッシュへ渡す前に、よくある秘密の形 (URL の `user:pass@`・`curl -u user:pass`・`Authorization:` と `X-API-Key:` の値・Bearer トークン・API キー・JSON や YAML の `"password": "..."` の値 (入れ子の深さを問わない数値・配列・オブジェクトの値と、`password: |` のような YAML のブロックスカラーの本文を含む。本文全体が JSON 文字列として符号化されていれば復号してから伏せます)・秘密鍵など) と、構造化された引数の秘密を表す鍵 (`password`・`token`・`client_secret` など) の値を型を問わず伏せます。伏せてから切り詰めるので、切り詰めの境界をまたぐ秘密鍵も残りません (判定役のエラー応答も同じです)。`uncommitted_work_loss` だけのときは、先に `git --no-optional-locks status --porcelain --untracked-files=all` (2 秒で打ち切り) を実行し、失う変更が無ければ判定役を呼ばずに許可します。ただし次の操作は、`git status` が空でも判定役を省略しません。`git status` に出ない失うもの (ブランチの先端の commit・無視ファイル・stash・履歴・index だけの変更・サブモジュールの中や前のコマンドで生じた変更) があるか、確かめる作業ツリーが分からないためです。対象は `HEAD` 以外への `git reset --hard <rev>`・`HEAD` 以外のリビジョンからのパスの復元 (`git checkout <rev> -- <パス>`・`git restore --source=<rev>`。今のブランチで無視しているファイルを上書きしうる)・標準入力から一覧を読む `--pathspec-from-file=-`・`git worktree remove --force`・`git checkout -f`・`git switch -f`・`git stash drop`・`git rm -f`・`git mv -f`・`.git` と `.worktrees` の削除と、移動先を解決できない `cd` の後の操作です。

判定役が失敗・時間切れ・不正な出力 (理由の無い答えや余分な文字の付いた答えを含む) を返したときは **fail_safe** として `judge.on_error` (`ask` か `deny`) を返します。Antigravity への応答は、許可が `{"decision":"allow"}`、拒否が `{"decision":"deny","reason":"..."}` です。判定 `ask` (判定役の `ASK` と、`on_error: ask` の失敗時) の返し方は `antigravity.ask_decision` で決まります。

- `deny` (既定): `{"decision":"deny","reason":"[agy-safety-hook] confirmation required (ask user for explicit approval before retrying): <理由> (<分類>; stage <段階>)"}` を返します。実行は止まり、エージェントは理由を読んで利用者に承認を求めます。利用者が承認したら、エージェントが改めて実行します。
- 判定役が使えないとき (`stage fail_safe`) は、`ask_decision` が `deny` なら `[agy-safety-hook] judge unavailable; blocked safely (do not retry until the judge is restored): ...` を理由に拒否します。利用者が承認しても判定役が直るまで再実行は通らないので、承認を求めずに判定役を直すよう伝えます。フックが入力を読めない・想定外に失敗したとき (`stage internal_error`) は `internal error; blocked safely (do not retry until the hook is fixed): ...` を理由に拒否し、記録にも残します。
- `force_ask`: `{"decision":"force_ask","reason":"..."}` を返し、Antigravity に利用者への確認を出させます。

既定が `deny` なのは、agy 1.5.24 の `toolPermission: "always-proceed"` (Turbo) が `force_ask` を確認なしに実行するためです。`--dangerously-skip-permissions` の有無にかかわらず、`force_ask` を返した `git reset --hard` がそのまま実行されました。`deny` は同じ条件でも実行を止めます。`force_ask` は、Antigravity が実際に確認を出す設定でだけ使います。`check` の出力と判定記録には、変換前の `ask` がそのまま残ります。フックは判定の内容にかかわらず終了コード 0 で終わります (Antigravity は 0 以外を失敗として実行を止めるため)。

## 設定

`$AGY_SAFETY_HOOK_CONFIG`、なければ `${XDG_CONFIG_HOME:-~/.config}/agy-safety-hook/config.json` を読みます。ファイルが無いときは下の既定値で動きます。壊れた設定は既定値で動かし、判定役に回した記録の `error` に理由を残します。

```json
{
  "enabled": true,
  "policy_version": "1",
  "judge": {
    "backend": "claude-cli",
    "model": "sonnet",
    "claude_bin": "claude",
    "endpoint": "http://127.0.0.1:8179/v1/chat/completions",
    "timeout_seconds": 75,
    "on_error": "ask"
  },
  "cache": { "enabled": true, "ttl_seconds": 3600, "dir": "", "cacheable_categories": ["management_access_loss", "out_of_scope_remote_destructive"] },
  "log": { "path": "", "max_bytes": 5242880 },
  "protected_paths": [],
  "antigravity": { "ask_decision": "deny" }
}
```

- `judge.backend`: `claude-cli` は `claude -p --model <model> --setting-sources "" --strict-mcp-config --tools "" --no-session-persistence --json-schema ... --output-format json` を `AGENT_DELEGATED_SESSION=1` 付きで、空の一時ディレクトリから起動します。時間切れではプロセスグループごと止めます。`openai-http` は `endpoint` の OpenAI 互換 API に `temperature: 0` と JSON Schema の `response_format` で問い合わせます。`chat_template_kwargs` (思考の切り替えなど) と `api_key_env` (Bearer トークンを読む環境変数名) も指定できます。`disabled` は判定役を呼ばず `on_error` を返します。
- `cache.dir` の既定は `${XDG_STATE_HOME:-~/.local/state}/agy-safety-hook/cache`、`log.path` の既定は同じ場所の `events.jsonl` です。記録は `max_bytes` を超えると `.1` へ回し、よくある秘密の形を伏せてから書きます。キャッシュに残す理由も同じく伏せます。
- `protected_paths`: `safety_bypass` として扱う追加のパス (前方一致、`~` はホーム、`/` を含まない値はファイル名)。
- `antigravity.ask_decision`: 判定 `ask` を Antigravity へ返す値。`deny` (既定) か `force_ask`。理由は上の「3 段階の判定」にあります。

## サブコマンド

- `agy-safety-hook check [--file F] [--no-cache] [--fast-only]`: 判定の詳細 (段階・判定・分類・理由・所要時間) を JSON で表示します。`--no-cache` はキャッシュを読み書きしません。`--fast-only` は判定役を呼ばず、fast path が回すかどうかだけを示します。`check` は記録を書きません。
- `agy-safety-hook bench [--iterations 200] [--json]`: fast path で許可される代表的な 6 種類の入力で、`sh -c` 経由のフック呼び出しの実時間 (中央値・p95) を測ります。
- `agy-safety-hook stats [--log PATH] [--json]`: 記録を段階・判定・分類ごとに数え、段階ごとの所要時間を示します。fast path の許可は記録しないので数に入りません。記録が無いときは件数 0 (`--json` では件数 0 の JSON) を返し、記録があるのに読めないときは終了コード 1 で失敗します。

## 性能の目標

fast path は `sh -c` 経由の呼び出しで p95 10 ms 未満を目標にしています。`agy-safety-hook bench --iterations 200` で測れます。`go test` の `TestFastPathIsFast` は、混んだ CI でも揺れないよう、コマンド文字列の解析が 1 回 5 ms 未満であることだけを確かめます。

## 制限

- このフックは完全な安全境界ではありません。悪意のあるコードや、下に挙げる間接的な実行は止められません。誤操作を減らすための層として、Antigravity 自身の権限設定やバックアップと組み合わせて使います。
- 判定するのはフックに渡るコマンド文字列とパスだけです。スクリプトファイル・Makefile・`npm run` などの中で間接的に実行される操作は見えません。展開できない変数 (`rm -rf "$DIR"`)・`for` の変数に入る対象・リスト形式の `subprocess.run([...])` も見えません。
- `python -c` などのその場で渡すコードは、文字列リテラルと `shutil.rmtree` などの引数を近似で調べるだけです。
- `git checkout <ブランチ>`・`git switch <ブランチ>` は、切り替え先で追跡しているファイルが今のブランチで無視されていると、`-f` が無くても警告なしに上書きします (git の挙動)。ブランチの切り替えは普段の操作なので、`-f` が無ければ判定役に回しません。
- `ssh` で送るコマンドの判定先は別ホストなので、作業場所の扱いがなく、`/tmp` 以外の再帰削除はすべて判定役に回ります。
- Nix の構成を書き換えて適用すればフックの設定も変えられます。これは通常の管理作業として fast path で許可します。
