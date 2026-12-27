# 利用手順

## nix-config の準備

初回のリモート適用時や起動時に、`nix-config-checkout.service` が作業ツリーのないホストで公開リポジトリを clone する。失敗時は 1 分おきに再試行する。対象機で `systemctl status nix-config-checkout` を実行し、`active (exited)` を確認する。

既存の作業ツリーは自動更新されない。インストールやリモート適用に使った変更が GitHub の `main` に入る前に clone が済んだ場合は、その変更を `main` に統合して push する。続いて対象機で次のコマンドを実行し、変更を取り込んでから初期設定や自己適用に進む。以後も GitHub の更新を取り込むときに使う。

```bash
git -C "$NH_FLAKE" pull --ff-only
```

## jupiter

Slate の既存トンネルの入力・常駐化は [MCP トンネル手順](jupiter-mcp-runbook.md)を使う。
OpenWhispr の推論モデル常駐化は [OpenWhispr の運用手順](openwhispr-runbook.md)を使う。
honzin の更新・切り戻しは [honzin の運用手順](honzin-runbook.md)を使う。

### Flake app

| app | コマンド | 使う場面 |
|---|---|---|
| `jupiter-secrets` | `nix run .#jupiter-secrets` | SOPS ファイルを手作業で編集せず、Jupiter の秘密情報を一時領域で作成・更新して暗号化する |
| `jupiter-install` | `nix run .#jupiter-install -- --target-host root@<target> …` | Jupiter の構成を固定し、公開鍵配置(未配置なら root パスワードを 1 回)→ disko(ディスク全消去 + LUKS)→ 対象機上での Secure Boot 鍵生成 → install(秘密の配送 + NixOS 本体)→ 配送確認を固定順で実行する |
| `bootstrap` | `nix run github:shishi/nix-config#bootstrap` | dotfiles を配置し、NixOS の設定を適用する |
| `rust-bootstrap` | `nix run .#rust-bootstrap` | rustup の stable／nightly と管理対象の Cargo ツールを揃える。`-- --repair` は壊れた管理対象ツールを再導入し、この app が過去に導入して管理対象外になった crate を削除する |

### 初期構築

1. [秘密情報を準備する](#秘密情報)
2. [NixOS をインストールする](jupiter-install-runbook.md)
3. 初回起動後に [nix-config の準備](#nix-config-の準備)を済ませてから、次のコマンドを実行する。

```bash
nix run github:shishi/nix-config#bootstrap
```

4. [生体認証を登録する](#生体認証)
5. [Secure Boot と TPM2 自動解錠を設定する](jupiter-secure-boot-runbook.md)

### 設定の適用

```bash
nh os switch
```

### 秘密情報

管理用 age 鍵をパスワードマネージャーから復元する。

```bash
install -m 600 /path/to/management-age-key.txt secrets/management-age-key.txt
```

値を変更する場合だけ実行する。空 Enter は現在値を維持する。

```bash
nix run .#jupiter-secrets
git add secrets/jupiter/.sops.yaml secrets/jupiter/bootstrap.yaml secrets/jupiter/runtime.yaml
git check-ignore secrets/management-age-key.txt
git commit secrets/jupiter/.sops.yaml secrets/jupiter/bootstrap.yaml secrets/jupiter/runtime.yaml -m "chore(secrets): update encrypted inputs"
```

入力項目:

1. LUKS パスフレーズ
2. ログインパスワード
3. SMB パスワード（mars 接続用）
4. SMB パスワード（Jupiter 公開用）
5. Tailscale OAuth クライアントシークレット

初回作成、パスワード変更、鍵の復旧は
[秘密情報の手順書](jupiter-secrets-runbook.md)を使う。

### 生体認証

jupiter の実機で登録する。

```bash
sudo linux-enable-ir-emitter configure
sudo howdy add
sudo howdy -U shishi list
sudo fprintd-enroll shishi
fprintd-list shishi
```

## dns-osaka-1

| app | コマンド | 使う場面 |
|---|---|---|
| `dns-osaka-1-secrets` | `nix run .#dns-osaka-1-secrets` | DNS ホスト専用の Tailscale・FreshRSS 秘密情報を編集する |
| `dns-osaka-1-install` | `nix run .#dns-osaka-1-install` | 固定した Oracle VPS へ DNS ホスト構成をインストールする |

導入と運用は [dns-osaka-1 手順書](dns-osaka-1-runbook.md)を使う。

### 設定の適用

ビルドは対象機上で行う(手元は x86_64、対象は aarch64 のため)。

```bash
nixos-rebuild switch --flake .#dns-osaka-1 --target-host shishi@129.225.177.221 --build-host shishi@129.225.177.221 --use-remote-sudo
```

対象機で [nix-config の準備](#nix-config-の準備)を済ませる。

対象機で次のコマンドを実行すると、`nh` が `NH_FLAKE` の作業ツリーからホスト名に対応する構成を適用する。

```bash
nh os switch
```

## リポジトリ管理

| app | コマンド | 使う場面 |
|---|---|---|
| `update`（default） | `nix run .#update` | `yaskkserv2` を含む Flake input を更新し、`nix flake check` を実行する |

`update` は未コミットの変更がない checkout で実行する。更新結果は現在の checkout に未コミット差分として残るので、内容を確認してからcommitする。各ホストの完全なビルドと適用は、そのホストを更新するときに行う。
