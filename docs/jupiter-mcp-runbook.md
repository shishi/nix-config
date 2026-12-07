# jupiter の MCP ゲートウェイと OpenAI トンネル

ChatGPT から 1 本の OpenAI Private MCP Tunnel で Slate と xsh の両方を使えます。
各トンネルは jupiter 上の `mcp-gateway.service` に接続します。
別のアカウントやワークスペースには、同じゲートウェイに接続する追加トンネル `work` を登録できます。

tailnet 内のクライアントは、各 Tailscale Service の URL に直接接続します。
Slate は `https://slate.<MagicDNS サフィックス>/mcp`、xsh は `https://xsh.<MagicDNS サフィックス>/mcp` です。
`<MagicDNS サフィックス>` には、末尾の `.ts.net` を含む Tailscale の MagicDNS サフィックスを入れます。
直接接続では各サーバーのツール名をそのまま使います。Slate 本体の配備は [Slate サービスの運用](slate-runbook.md) を参照してください。

## 人間の出番

1. トンネルの初回登録時に秘密ファイルがすべて未作成なら、先に [Jupiter の秘密情報手順](jupiter-secrets-runbook.md) の「初期作成」を済ませます。3 ファイルが揃ったら `nix run .#jupiter-secrets` を実行し、トンネル ID・Slate Main の HTTPS URL・実行用 API キーを入力します。登録済みのトンネルはそのまま使えます。
2. `work` を新規登録する場合は、追加用の入力で別のトンネル ID と実行用 API キーを登録します。キーは非表示です。
3. ChatGPT で本人認証を求められたらログインします。登録と操作確認はエージェントが利用可能な接続ツールから行います。既存コネクターの切り替え後にツール一覧を更新する場合も、本人の操作が必要なときだけ依頼します。

Nix のビルド・構成の差分確認・適用・サービス検査はエージェントが実行します。
CLI だけで個人用 plugin の登録や Plus の利用条件まで設定できるものではありません。

## 値を保存する

`secrets/jupiter/` の `.sops.yaml`・`bootstrap.yaml`・`runtime.yaml` がすべて未作成なら、先に [Jupiter の秘密情報手順](jupiter-secrets-runbook.md) の「初期作成」で 3 ファイルを作成します。
3 ファイルが揃った状態で、nix-config のルートから次のコマンドを実行します。初期作成から続ける場合は、これが同じコマンドの 2 回目の実行です。

```sh
nix run .#jupiter-secrets
```

3 ファイルが揃った状態では、最初に尋ねられる LUKS・ログイン・SMB・Tailscale の各項目は、空 Enter で既存値を維持できます。
続いて接続情報を入力します。

| 入力 | 値 |
| --- | --- |
| tunnel_id | Platform で作成した Slate 用トンネル ID。`tunnel_` に小文字英数字 32 文字が続く形式 |
| Main の HTTPS Origin | `https://slate.<MagicDNS サフィックス>`。サフィックスには `.ts.net` を含めます。`/mcp` は自動で付加します |
| API キー・確認入力 | Restricted の Tunnels Read＋Use を持つ実行用キー。管理用キーは使いません |

既存の [Jupiter の秘密情報手順](jupiter-secrets-runbook.md) と同じ管理用 age 鍵を使います。
保存先は `secrets/jupiter/runtime.yaml` です。
既存分の `openai-mcp-tunnel-slate.service` は `openai-mcp-api-key` と `openai-mcp-slate-config` を使います。
追加分の `openai-mcp-tunnel-work.service` は `openai-mcp-secondary-api-key` と `openai-mcp-secondary-config` を使います。
入力した値だけを更新し、空 Enter にした既存の秘密は維持します。
平文は tmpfs 内で扱い、既存の復号検証・更新失敗時の復元・一時ファイル削除を使います。
キー交換も同じコマンドです。既存分のトンネル ID を空 Enter にすると接続情報一式を維持し、未登録なら登録をスキップします。
既存分の ID を入力した場合は URL とキーを入力します。途中で入力を中断した場合やキーの確認が一致しない場合は、ほかの秘密も含めて保存しません。

追加分では別のトンネル ID と、確認付きの API キーを入力します。Main の HTTPS Origin は再入力しません。
既存分の Main URL を変更すると、登録済みの追加分の暗号化設定にも同じ URL を保存します。
既存の Slate 接続設定がない場合は、先に既存分を登録します。
追加分の ID を空 Enter にすると、登録済みの ID とキーを維持し、未登録ならスキップします。
追加分の入力に失敗した場合も、ほかの秘密を含めて保存しません。
既存分と追加分のトンネル ID が同じになる更新は拒否します。

暗号化設定に保存する URL は Slate Main の HTTPS URL です。
両トンネルの `doctor` と `run` は起動引数で接続先を `http://127.0.0.1:18190/mcp` に上書きします。
この接続では OAuth の自動検出を無効にします。OpenAI への接続には各トンネルの実行用 API キーを使います。

既存分が未登録の間は Nix 評価が警告を出し、既存分のサービスを作りません。追加分は登録した場合だけ有効になります。
保存後の再評価で sops-nix とサービスが有効になります。
暗号化済みの変更は通常の秘密情報更新と同様に Git で管理します。

## Nix が管理するもの

- `pkgs/agentgateway/` と `pkgs/tunnel-client/` は公式 Linux amd64 バイナリーのバージョンと SHA-256 を固定します。ホスト上での手動ダウンロードやソースからのコンパイルは不要です。Renovate が GitHub Releases の更新を取り込み、バイナリーの取得とハッシュ照合を含む CI の通過後に自動マージします。
- `hosts/jupiter/mcp.nix`: sops-nix が復号した設定とキーを systemd credentials で渡します。キーを Nix store やコマンド引数の値に埋め込みません。
- `mcp-gateway.service` は `agentgateway` を起動し、ループバックの `127.0.0.1:18190` で MCP を受け付けます。起動完了は `127.0.0.1:18191/healthz/ready` で確認できます。管理用・統計用のポートは無効です。ゲートウェイは Tailscale に公開しません。
- `slate.service` と `xsh-mcp.service` はそれぞれの MCP サーバーを起動します。ゲートウェイは両方の `/mcp` に接続します。MCP サーバーを増やすときは、`hosts/jupiter/mcp.nix` の `mcp.targets` に接続先を、起動順序を指定する `gatewayUpstreams` にそのサービス名を追加します。既存のトンネルをそのまま使えます。
- `openai-mcp-tunnel-slate.service` と `openai-mcp-tunnel-work.service` はゲートウェイの起動後に `doctor` を実行し、成功したらトンネルを起動します。ゲートウェイの起動に失敗した場合も、各トンネルは `doctor` を実行します。`doctor` が失敗すると、5 秒後に再試行します。システムサービスなのでユーザーのログインや Linger 設定は不要です。
- 管理 UI とヘルス確認は、既存分が `127.0.0.1:18080`、追加分が `127.0.0.1:18081` です。ファイアウォールへ公開ポートを追加しません。
- API キーと systemd credentials はサービスごとに分離します。追加分だけのキー更新では既存サービスを再起動しません。

追加用のトンネル ID と実行用 API キーは、Platform で別途用意します。
OpenAI の Organization や Tailscale ホストを Slate 専用にする必要はありません。

## 適用と確認

```sh
nix build .#nixosConfigurations.jupiter.config.system.build.toplevel --dry-run
nix build .#nixosConfigurations.jupiter.config.system.build.toplevel
sudo ./result/bin/switch-to-configuration switch
systemctl status mcp-gateway.service
curl --fail http://127.0.0.1:18191/healthz/ready
systemctl status openai-mcp-tunnel-slate.service
journalctl -u openai-mcp-tunnel-slate.service -n 50 --no-pager
curl --fail http://127.0.0.1:18080/readyz
```

適用前に、別作業の Nix 変更が同じ構成に含まれていないかを確認します。
`doctor` が失敗する場合は、ゲートウェイの準備状態とトンネルのログを確認します。
ゲートウェイが応答しても片方のツールが見つからない場合は、`systemctl status slate.service xsh-mcp.service` で各サーバーの状態を確認します。
ゲートウェイは起動時に MCP セッションの暗号鍵を生成します。再起動後はクライアントから新しいセッションで接続します。
UI はホスト上の `http://127.0.0.1:18080/ui` です。起動状態だけでなく接続状態を確認します。
追加分を登録した場合は、次も確認します。

```sh
systemctl status openai-mcp-tunnel-work.service
journalctl -u openai-mcp-tunnel-work.service -n 50 --no-pager
curl --fail http://127.0.0.1:18081/readyz
```

追加分の UI は `http://127.0.0.1:18081/ui` です。

## ChatGPT への登録

以下は公式資料にあるカスタム MCP 接続の新規登録手順です。
対象アカウントで登録機能が利用可能であることが前提で、Nix はこの機能を有効化しません。
既存 plugin の設定に Tunnel の選択欄があるという意味ではありません。

サービスの稼働中に、利用するアカウントで ChatGPT Web の Plugins → ＋ →
Add custom MCP server を開きます。名前は Slate、Connection は Tunnel、
Authentication は No authentication とし、対象トンネルを選択します。
説明を確認して Create as a plugin を選び、個人用 plugin をインストールします。
追加分も同じ手順で、そのトンネルを使うアカウント・ワークスペースから追加用の ID を選びます。

既存のトンネルを切り替えたら、ChatGPT のコネクター設定でツール一覧を更新します。
Slate のツールは `slate_*`、xsh のツールは `xsh_*` の名前で表示されます。

`mcp.json` で `.ts.net/mcp` を指定した plugin は tailnet への直接接続です。
同名の Tunnel やこのサービスを用意しても接続方式は変わりません。
登録機能がない場合、上の手順では接続を作成できません。
Tunnel 一覧に対象だけがない場合は、ワークスペースへの関連付けと Read／Use 権限を確認します。

新規 Chat または Work で Slate を選び、確認用ノートの作成・読み取り・版付き更新・再読を行います。
同じコネクターから `xsh_auth_status` を呼び出し、xsh が認証状態を返すことを確認します。
モバイルでも同じアカウントとワークスペースで別の新規会話を作り、同じ操作を確認します。
Slate 本体の本文とアクティビティまで照合し、試験ノートはプレビュー確認後にごみ箱へ移します。

公開資料は Plus の個人用 Tunnel 接続のモバイル書き込みを一貫して保証していません。
また、トンネル固有の料金・支払い登録条件も明記されていません。
この Nix 設定の成功をそれらの保証とは扱いません。
[公式登録手順](https://developers.openai.com/api/docs/guides/custom-mcp-server)と
[トンネル仕様](https://developers.openai.com/api/docs/guides/secure-mcp-tunnels)を参照してください。

## 更新と停止

キー交換は入力コマンドを再実行してから NixOS を再適用します。
sops-nix が更新を検知して該当するサービスを再起動します。実際の読み取りに成功してから旧キーを失効させます。
一時停止・再開は次のコマンドです。

```sh
sudo systemctl stop openai-mcp-tunnel-slate.service
sudo systemctl start openai-mcp-tunnel-slate.service
```

追加分の停止・再開は、上のコマンドのサービス名を `openai-mcp-tunnel-work.service` に置き換えます。
一方のトンネルを停止しても、もう一方のサービスは停止しません。
トンネルを停止しても tailnet への直接接続は止まりません。

ChatGPT が tailnet への直接接続に対応したら、各 Tailscale Service の URL でコネクターを登録し、両方のツールが使えることを確認します。
その後、OpenAI トンネルと `mcp-gateway.service` を撤去できます。`slate.service`、`xsh-mcp.service` とそれぞれの Tailscale Service は独立して動作します。
