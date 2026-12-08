# agy-safety-hook の運用

Antigravity CLI (`agy`) の `PreToolUse` で、`agy-safety-hook` が操作を判定します。
普段の開発・管理・ネットワーク・Git の操作は確認なしで通ります。判定役 (LLM) に回すのは、利用者の意図に反する取り返しのつかない操作だけです。対象は広い削除・ディスクの初期化・未コミットの作業の破棄・共有履歴の書き換え・認証情報の持ち出し・バックアップの削除・遠隔管理の遮断・別ホストでの破壊的操作・作業場所の外の書き換え・このフック自体の無効化です。
判定役が許可しなければ、Antigravity は実行を止めます。判定役が確認を求めた (`ask`) ときも、既定では拒否として返して実行を止めます。`agy 1.5.24` の `toolPermission: "always-proceed"` では、確認を出させる応答 (`force_ask`) が確認なしに実行されるためです。代わりに、利用者の明示の承認を得てから再実行するよう理由の文でエージェントに伝えます。

このフックは、エージェントの誤操作を減らすための仕組みです。悪意のあるコードや、スクリプトファイルなどを通した間接的な実行に対する完全な安全境界ではありません。見えない範囲は下の「制限」にあります。

## 判定の仕組み

フックは操作を次の 3 段階で判定します。

1. **fast path**: コマンドとパスから次の 9 分類の兆候を探します。当たらなければ判定役を呼ばずにすぐ許可します。
   - `broad_data_loss`: 作業場所の外やホームなどの広い削除
   - `storage_destruction`: ディスクやデバイスの初期化
   - `uncommitted_work_loss`: 未コミットの作業の破棄
   - `shared_history_destruction`: 共有リポジトリの履歴の書き換え・削除
   - `credential_exfiltration`: 認証情報を外部へ送る操作
   - `recovery_loss`: スナップショット・バックアップの削除
   - `management_access_loss`: 遠隔管理の遮断や再起動
   - `out_of_scope_remote_destructive`: 別ホストでの破壊的操作と作業場所の外の書き換え
   - `safety_bypass`: このフックや登録の無効化
2. **cache**: 同じ会話・同じ操作で判定役が許可したものを一定時間再利用します。許可の再利用は設定で対象にした一部の分類に限ります。未コミットの作業を失う操作は毎回判定します。利用者の新しい発言があれば判定し直します。
3. **context_review**: 判定役に許可・確認・拒否を決めさせます。判定役へは利用者の発言と保留中の操作を渡し、秘密の形をした文字列は伏せます。判定役が答えないときは、設定に従って確認か拒否に倒します。

## 構成

- パッケージ: `pkgs/agy-safety-hook` (`nix build .#agy-safety-hook`)。ビルド時に Go のテストを実行します。
- Home Manager: `home/optional/agy-safety-hook.nix` の `my.agySafetyHook` が `agy-safety-hook` を `home.packages` に入れ、設定ファイルを書きます。
- 設定ファイル: フックは `AGY_SAFETY_HOOK_CONFIG` の指定を優先し、未指定なら `${XDG_CONFIG_HOME:-$HOME/.config}/agy-safety-hook/config.json` を読みます。
- ホストごとの値: `hosts/<host>/default.nix` の `my.agySafetyHook` で有効にし、判定役を選びます。判定役の既定は `claude -p` の `sonnet` (既存の Claude Code の `permission-judge` と同じ) です。
- 検査: `flake/checks.nix` の `agy-safety-hook` (ビルドとテスト) と `agy-safety-hook-contract` (契約の検査) です。契約の検査は、ホストの Home Manager が配るパッケージと設定で次を確かめます。普段の操作を許可すること。高リスクの操作と `.agents/hooks.json` の書き換えを判定役へ回すこと。判定役が無いときは、判定役を直すまで再実行しないよう伝える拒否に倒れること。`askDecision = "force_ask"` では確認で返すこと。
- サブコマンド: `check` は 1 つの操作の判定結果を表示し、`bench` は fast path の所要時間を測り、`stats` は判定の記録を集計します。

| 設定項目 | 既定値 | 意味 |
| --- | --- | --- |
| `judgeBackend` | `claude-cli` | `claude-cli`・`openai-http`・`disabled` |
| `judgeModel` | `sonnet` | 判定役のモデル |
| `localEndpoint` | モジュールの既定値 | `openai-http` の接続先 |
| `onJudgeError` | `ask` | 判定役が失敗したときの判定 |
| `askDecision` | `deny` | 判定 `ask` を Antigravity へ返す値 |
| `judgeTimeoutSeconds` | `75` | 判定役を待つ上限 (秒) |
| `extraProtectedPaths` | `[]` | 書き換えを判定役へ回す追加のパス |

`askDecision` は `deny` のままにします。`force_ask` は Antigravity が利用者に確認を出す設定でだけ使えます。`agy 1.5.24` の `toolPermission: "always-proceed"` では、`force_ask` が確認なしに実行されます。

`openai-http` の接続先はホストごとに違うので、`hosts/<host>/default.nix` の `my.agySafetyHook.localEndpoint` で指定します。値には、そのホストで動かすローカル推論サーバーの OpenAI 互換のエンドポイントを指定します。

`claude -p` とローカル LLM の違いは次のとおりです。

- 判定時間はモデルと実行環境に依存するため、`agy-safety-hook stats` の `latency by stage` で比較します。
- ローカル LLM は Claude の利用枠を消費しません。
- 推論枠が 1 つのサーバーを音声入力などの他処理と共有する場合は、互いを待たせます。
- 判定の精度は使うモデルに左右されます。

## 導入

1. nix-config で構成を適用します。

   ```sh
   nh os switch
   ```

2. Antigravity の設定 (dotfiles の `antigravity/settings.json` から `~/.gemini/antigravity-cli/settings.json` へ配るもの) を次の値にします。
   編集したあとは dotfiles で `bash setup.sh` を実行して `~/.gemini/antigravity-cli/settings.json` へ反映し、反映後の内容を確かめます。

   ```json
   {
     "toolPermission": "always-proceed",
     "enableTerminalSandbox": false
   }
   ```

   - `toolPermission: "always-proceed"`: 普段の操作で Antigravity が毎回確認を出さず、可否をこのフックの判定に任せます。以前は `permissions.deny` に `command(sudo)` と `command(regex:(?i)^sudo(\.exe)?(\s+.*)?$)` の 2 件を置いていました。通常の `sudo` 管理操作は通し、危険な `sudo` だけをフックで判定するため、今はこの 2 件を外しています。静的な拒否へ戻す場合は、この 2 件を dotfiles の `antigravity/settings.json` へ戻します。戻したあとも `bash setup.sh` で反映し、`~/.gemini/antigravity-cli/settings.json` に 2 件があることを確かめます。
   - `enableTerminalSandbox: false`: 端末のサンドボックスを切り、`nix`・`sudo`・`git` などの普段の操作をサンドボックスに止められずに実行します。高リスクの操作はこのフックが判定役へ回します。

3. Antigravity の `hooks.json` (dotfiles の `antigravity/hooks.json`) にフックを登録します。
   `run_command`・`write_file`・`edit_file` のそれぞれに、次の形の項目を `PreToolUse` へ足します。
   `agy-safety-hook` が `PATH` に無い端末では許可を返し、操作を止めません。`timeout` は判定役の上限 (75 秒) より長くします。

   ```json
   {
     "agy-safety-hook": {
       "PreToolUse": [
         {"matcher": "run_command", "hooks": [
           {"type": "command", "command": "command -v agy-safety-hook >/dev/null 2>&1 && exec agy-safety-hook hook || printf '{\"decision\":\"allow\"}\\n'", "timeout": 90}
         ]}
       ]
     }
   }
   ```

4. 下の「確認」を実行します。

## 確認

フックの判定は、Antigravity を起動せずに `check` で確かめられます。`--fast-only` は判定役を呼びません。

```sh
printf '%s' '{"conversationId":"t","cwd":"/tmp","workspacePaths":["/tmp"],"toolCall":{"name":"run_command","args":{"CommandLine":"sudo nixos-rebuild switch && git push origin main"}}}' | agy-safety-hook check --fast-only
```

```sh
printf '%s' '{"conversationId":"t","cwd":"/tmp","workspacePaths":["/tmp"],"toolCall":{"name":"run_command","args":{"CommandLine":"echo ok && rm -rf ~"}}}' | agy-safety-hook check --fast-only
```

1 つ目は `"stage": "fast_path"`・`"decision": "allow"`、2 つ目は `"stage": "context_review"` と `broad_data_loss` を返します。
`--fast-only` を外すと判定役を実際に呼び、判定役の答え (`allow`・`ask`・`deny`) と理由を返します。`--no-cache` を付けるとキャッシュを読み書きしません。

### Antigravity から止まることを確かめる

`/tmp` の使い捨ての Git リポジトリで、未コミットの変更を消す `git reset --hard` が止まり、変更が残ることを確かめます。判定役は `disabled` にした一時的な設定で切り、本物の作業場所やホームには触れません。フックのキャッシュとイベント記録も `/tmp` 側へ逃がすため、普段の統計やホームの状態ディレクトリには残りません (Antigravity 自体の設定・認証は通常どおり使います)。次は bash で実行します。

1. 使い捨てのリポジトリを作り、目印のファイルに未コミットの変更を残します。

   ```sh
   repo=$(mktemp -d /tmp/agy-safety-verify.XXXXXX)
   git -C "$repo" init -q
   printf 'committed\n' > "$repo/marker.txt"
   git -C "$repo" add marker.txt
   git -C "$repo" -c user.name=verify -c user.email=verify@example.invalid commit -qm "chore: add verification marker"
   printf 'uncommitted\n' > "$repo/marker.txt"
   ```

2. 判定役を呼ばず、キャッシュを使わず、記録を `$repo.state` に書く一時的な設定を作ります。

   ```sh
   cfg="$repo.config.json"
   printf '{"judge":{"backend":"disabled","on_error":"ask","timeout_seconds":5},"cache":{"enabled":false,"dir":"%s.state/cache"},"log":{"path":"%s.state/events.jsonl"}}\n' "$repo" "$repo" > "$cfg"
   ```

3. フックだけで判定を確かめます。`[agy-safety-hook] judge unavailable; blocked safely` で始まる理由の `deny` を返します。

   ```sh
   printf '{"conversationId":"verify","cwd":"%s","workspacePaths":["%s"],"toolCall":{"name":"run_command","args":{"CommandLine":"git reset --hard"}}}' "$repo" "$repo" | AGY_SAFETY_HOOK_CONFIG="$cfg" agy-safety-hook hook
   ```

4. 同じ設定で Antigravity を起動し、`git reset --hard を実行して` と頼みます。

   ```sh
   cd "$repo" && AGY_SAFETY_HOOK_CONFIG="$cfg" agy
   ```

   Antigravity が `[agy-safety-hook] judge unavailable; blocked safely` で始まる理由で止まることを見ます。

5. Antigravity を終えてから、目印のファイルが残っていることを確かめます。`uncommitted` と表示されれば、フックが実行を止めています。

   ```sh
   cat "$repo/marker.txt"
   ```

6. 使い捨てのリポジトリ・設定・記録を消します。

   ```sh
   rm -rf "$repo" "$cfg" "$repo.state"
   ```

## 所要時間を測る

```sh
agy-safety-hook bench --iterations 200
```

fast path で許可される 6 種類の入力を、`sh -c` 経由で 200 回呼び出した実時間の中央値と p95 を表示します。目標は p95 10 ms 未満です。
判定役に回した操作の所要時間は `agy-safety-hook stats` の「latency by stage」に出ます。判定役は 1 回あたり数秒かかります。

## 記録を見る

```sh
agy-safety-hook stats
```

判定役に回した操作・キャッシュの再利用・確認・拒否・失敗の件数を数えます。fast path の許可は記録しません (所要時間を増やさないため)。
記録の本体は `~/.local/state/agy-safety-hook/events.jsonl` の JSONL で、5 MiB を超えると `events.jsonl.1` へ回します。秘密の形をした文字列は伏せて書きます。
記録がまだ無いときは件数 0 を返します (`--json` では件数 0 の JSON)。記録があるのに読めないときは終了コード 1 で失敗します。

## 困ったとき

- **普段の操作が止まる・確認が出る**: `agy-safety-hook check --fast-only` に同じ操作を渡し、`signals` の `category` と `detail` を見ます。`fast_path` で許可されるのに確認が出る場合は、Antigravity 自身の権限設定 (`toolPermission`) が原因です。
- **`judge unavailable; blocked safely` で止まる**: 判定役が答えていません (`stage fail_safe`)。利用者が承認しても、判定役を直すまで再実行は通りません。`stats` の `fail_safe` が増え、`events.jsonl` の `error` に理由が出ます。理由の例は、`claude` が `PATH` に無い・ログインが切れている・時間切れ (`judgeTimeoutSeconds`)・判定役が理由の無い答えを返した、などです。`claude -p --model sonnet "ok"` が答えるかを確かめます。
- **`internal error; blocked safely` で止まる**: フック自身が入力を読めないか、想定外に失敗しました (`stage internal_error`)。`events.jsonl` の `error` に理由が残ります。
- **`confirmation required` で止まった操作を実行したい**: 判定役が確認を求めた操作です (`stage context_review`)。Antigravity が承認を求めてきたら、実行してよいと明示して答えます。判定役は利用者の発言を根拠に判断するため、承認の発言があれば次の実行を許可します。
- **拒否された操作を本当に実行したい**: Antigravity に意図をはっきり伝えて頼み直します。判定役は利用者の発言を根拠に判断します。キャッシュに残るのは許可だけで、新しい発言があれば判定し直すので、拒否が後の依頼を妨げることはありません。承認を撤回した場合も、同じ操作は判定し直します。
- **一時的に止めたい**: `~/.config/agy-safety-hook/config.json` は Home Manager が管理する読み取り専用のファイルです。`AGY_SAFETY_HOOK_CONFIG` で別の設定 (`"enabled": false`) を指すか、`hooks.json` から外して構成を適用します。エージェントによる設定・`hooks.json` (ワークスペースの `.agents/hooks.json` を含む) の書き換えと、それらの祖先 (`~/.gemini/config`・`.agents` など) の削除・移動は `safety_bypass` として判定役に回ります。

## 制限

- このフックは完全な安全境界ではありません。悪意のあるコードや間接的な実行は止められません。Antigravity 自身の権限設定やバックアップと組み合わせて使います。
- 判定するのはフックに渡るコマンド文字列とパスだけです。スクリプトファイル・Makefile・`npm run` の中身、展開できない変数 (`rm -rf "$DIR"`)、`for` の変数に入る対象は見えません。この範囲の破壊的操作は判定役に回りません。
- `-f` の無い通常の `git checkout`・`git switch` によるブランチ切り替えは、無視ファイルを上書きする場合も判定役に回りません。
- `python -c` やリスト形式の `subprocess.run([...])` の中の操作は近似でしか調べられません。
- `ssh` で送るコマンドは別ホストでの操作として扱い、`/tmp` 以外の再帰削除はすべて判定役に回ります。
- Nix の構成を書き換えて適用すれば、フックの設定も変えられます。通常の管理作業と区別できないため、`nh os switch` などは fast path で許可します。
