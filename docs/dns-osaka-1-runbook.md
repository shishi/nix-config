# dns-osaka-1 導入・運用手順

## OCI Console での手作業(全一覧)

コードや SSH で代替できない Oracle 画面の操作はこれだけで、これ以外に無い。
それぞれの詳細は参照先の節にある。

| いつ | 操作 | 詳細 |
|---|---|---|
| インストール前 | Boot Volume Backup を手動で 1 個作成 | [導入前](#導入前) 手順 1 |
| 一度だけ(未実施なら) | IPv6 の開通(VCN → サブネット → ルート → セキュリティリスト → VNIC) | [IPv6](#ipv6) |
| 一度だけ(CLI/Terraform を使う前) | API 署名鍵の発行 | [API 署名鍵](#api-署名鍵) |
| 初回起動後 | Metrics Explorer で `MemoryUtilization` の到着確認(届かないときだけ Agent 設定を確認) | [NixOS 起動後](#nixos-起動後) |
| 全チェック green 後 | 導入前バックアップの削除 | [バックアップ削除条件](#バックアップ削除条件) |

## 導入前

対象は OCI の `VM.Standard.A1.Flex`（2 OCPU、メモリ 12 GB、Boot Volume 200 GB、
Public IP `129.225.177.221`）である。`nixos-anywhere` は `/dev/sda` を全消去する。

1. OCI Console で Boot Volume Backup を作成し、`Available` になるまで待つ。
   - **Storage → Block Storage → Boot Volumes** の一覧から `dns-osaka-1 (Boot Volume)` を開く
     (インスタンス詳細の Storage タブにあるボリューム名リンクは反応しないことがあるため、
     一覧ページ経由で入る)
   - 上部タブ **Backups** → **Create boot volume backup**
   - Name: `dns-osaka-1-boot-manual-<日付>`、Backup type: **Full backup**(既定)、
     Data retention: **No retention period (keep until deleted)**(既定)、Tags: なし
   - 実行後、State が `Request received` → `Available` になるのを待つ
   - Always Free のボリュームバックアップ枠は 5 個。Bronze/Silver/Gold の
     バックアップポリシーは世代数が 5 個を超えるため割り当てない。
     手動 1 個だけ作り、[バックアップ削除条件](#バックアップ削除条件)を満たしたら削除する
2. SSH ホスト鍵の登録は `dns-osaka-1-install` が自動で行う。処理は `known_hosts` の登録状況で次の 3 通りに分かれる。
   - 対象ホストの RSA ホスト鍵が登録済みなら何もしない。
   - 対象ホストのホスト鍵が 1 件も登録されていなければ、インスタンス作成時に登録した公開鍵(`~/.ssh/id_rsa.pub`)が
     サーバーの `authorized_keys` にあることを機械照合してから RSA ホスト鍵を記録する。
     照合が通らなければ何も記録せず停止する。
   - `Ed25519` など別種のホスト鍵だけが登録済みなら、登録済みのホスト鍵で厳格に検証した SSH 接続
     (`StrictHostKeyChecking=yes`)から RSA ホスト鍵を取得して追記する。

   以降の `nixos-anywhere` 本体の接続はこの記録と厳格に照合され、不一致なら拒否される。
   未登録時の `authorized_keys` 照合と `ssh-keyscan` による初回のホスト公開鍵の取得は、どちらもホスト鍵を記録する前の処理である。
   このため登録済みホスト鍵による厳格な照合の対象外である。
3. `tailscale-config` の `tag:dns` 追加を適用し、Tailscale で `auth_keys` scope と
   `tag:dns` を持つ、このホスト専用 OAuth client を作る。
4. FreshRSS の Google Reader API を有効にし、API password を発行する。
5. `secrets/management-age-key.txt`(または `SOPS_AGE_KEY_FILE` の指す先)に
   管理用 age 鍵を用意する。この鍵は Git 追跡外で、jupiter の秘密情報と共通である
   ([usage.md の秘密情報の節](usage.md#秘密情報)を参照)。
6. 次を実行し、暗号化された `runtime.yaml` の4項目を実値へ置換する。

```console
nix run .#dns-osaka-1-secrets
```

- `tailscale-oauth-secret`: `tskey-client-` で始まる OAuth client secret
- `freshrss-api-url`: FreshRSS のルートURL（末尾の `/api/greader.php` は含めない）
- `freshrss-api-username`: FreshRSS username
- `freshrss-api-password`: FreshRSS API password

暗号文3ファイルをコミットしてからインストールする。

```console
git add secrets/dns-osaka-1/.sops.yaml secrets/dns-osaka-1/bootstrap.yaml secrets/dns-osaka-1/runtime.yaml
git commit
```

## NixOS インストール

バックアップが `AVAILABLE` であることを再確認してから実行する。

```console
nix run .#dns-osaka-1-install
```

ラッパーはホスト鍵の登録後、`nixos-anywhere` が行う対象ホストへの接続に `StrictHostKeyChecking=yes` を強制する。引き継ぐホスト鍵は OCI が管理する鍵ではなく、
Ubuntu イメージの初回起動時に VPS 内の OpenSSH が生成したサーバー固有の鍵である。
通常稼働時のホスト秘密鍵は VPS の `/etc/ssh/` に置かれ、導入前に作る Boot Volume Backup を削除するまでは
そのバックアップにも含まれる。クライアントの `known_hosts` に記録するのはホスト公開鍵である。
`nixos-anywhere` が使う kexec イメージは Ubuntu の SSH ホスト鍵を NixOS インストーラーへ引き継ぎ、
`nixos-anywhere --copy-host-keys` が完成後の NixOS の `/etc/ssh/` へ同じホスト鍵をコピーするため、
`nixos-anywhere` の全工程を登録済みのホスト鍵で検証する。NixOS の `sshd-keygen` は引き継いだ空でない鍵ファイルを上書きせず、
未生成の鍵種別だけを作成する。
管理用 age 鍵でホスト専用 age 鍵を tmpfs に復号し、インストール先の
`/var/lib/sops-nix/dns-osaka-1-age-key.txt` へ配送する。FreshRSS と Tailscale の秘密値は
ホスト上で sops-nix が `/run/secrets` へ復号する。

## NixOS 起動後

Public SSH は Tailscale と独立している。

```console
ssh shishi@129.225.177.221
```

次を確認する。

```console
sudo systemctl --failed
```

```console
sudo systemctl status adguardhome ollama ollama-model-loader ollama-warm nginx oracle-cloud-agent tailscaled
```

```console
tailscale ip -4
```

Oracle の Tailscale IP が確定したら `tailscale-config` の `dns.json` を更新し、Oracle だけを
Global nameserver にして Override local DNS を有効化する。Synology (`100.71.227.37`) は
`standby.invalid` 宛の Split DNS として登録するだけで、通常時は使わない
(query log を Oracle 側に集約するため)。Oracle 障害時は Global nameserver を
Synology へ手動で切り替える。
DNS、AdGuard管理画面、Ollama API、Atom feed の公開先は `tailscale0` だけである。

```console
dig @<oracle-tailscale-ip> example.com
```

```console
curl http://<oracle-tailscale-ip>:11434/api/tags
```

OCI Console の Observability → Metrics Explorer で、`oci_computeagent` namespace の
`MemoryUtilization` が届くことを確認する(エージェントは構成が自前で動かしており、
届かないときだけインスタンスの Oracle Cloud Agent タブで
`Compute Instance Monitoring` が Enabled かを確認する)。
12 GBの20%は2.4 GBである。`qwen3:4b-instruct-2507-q4_K_M` は2.5 GBのモデルで、
`ollama-warm` が常駐させるが、判定に使われる実測値が20%を超えることはグラフで確認する。

## FreshRSS digest

タイマーは毎日06:00 JSTに、FreshRSSの `news` と `computer` カテゴリへ過去24時間に
入った記事(既読・未読を問わない)から、未処理のものを無作為に最大20件選ぶ
(全量ではなく傾向をつかむ標本。この箱のOllamaは読み込み毎秒約9トークンで、
全件要約は物理的に不可能)。
ID一覧を先に取得し、選ばれた記事の本文だけを取得する。記事ごとに本文の先頭3,000字を
Ollamaで要約し、90分の時間予算を使い切ったら残りを打ち切って、要約が完了した分だけを
カテゴリ別にAtomへ公開し、処理済みIDを記録する。HTTP/API失敗は最大3回まで試し、
途中で失敗した実行は公開も処理済み化もしない。対象カテゴリは `services.nix` の
`DIGEST_LABELS` で変える。

FreshRSS(Synology Docker)は tailnet へ出る経路を持たないため、feed は
Tailscale Funnel の公開URLで登録する。Basic 認証のユーザー名は `digest`、
パスワードは `runtime.yaml` の `digest-feed-password`
(`nix run .#dns-osaka-1-secrets` で閲覧)。

```text
https://dns-osaka-1.cougar-hydra.ts.net:8443/digest.atom
```

tailnet 内からは認証なしの `http://<oracle-tailscale-ip>:8080/digest.atom` も使える。
生成entryのtitle prefixを入力時に除外するため、digest feed自身は再要約されない。

## Synology の二台目 AdGuard Home

Container Manager のプロジェクトは `/volume1/docker/adguard/compose.yaml` を使います。
設定ファイルはリポジトリの `deploy/synology-adguardhome/` にあります。
DNS と同期 API は NAS のループバックと Tailscale IPv4 で待ち受けます。
Container Manager がコンテナーを起動するときは、Tailscale IP が割り当て済みである必要があります。

### 同期 API の接続制限

TCP 3001 の管理 API を公開する前に、Oracle の Tailscale IPv4 にだけ受信を許す規則を NAS に適用します。
`adguard-sync-firewall.sh` を `/usr/local/libexec/adguard-sync-firewall` へ、
`dockerd-adguard-sync.conf` を
`/etc/systemd/system/pkg-ContainerManager-dockerd.service.d/adguard-sync-firewall.conf` へ配置します。
root で `systemctl daemon-reload` を実行した後、`/bin/sh /usr/local/libexec/adguard-sync-firewall` で規則をその場で適用します。
`dockerd` の次回起動時は、コンテナーの復元前に同じ規則を適用します。
規則の適用が失敗すると `dockerd` の起動は止まります。

規則の適用が成功してから NAS の Compose を更新し、AdGuard のコンテナーを再作成します。
Renovate はリポジトリのイメージ指定を更新します。NAS の実行イメージを更新する際は、
Oracle 側とバージョンがずれる場合があるため、反映する版を確認します。
配備後は Oracle の同期が完了し、ほかの端末から TCP 3001 へ接続できないことを確認します。

1. `/volume1/docker/adguard/data` と `/volume1/docker/adguard/config` を作り、
   同じディレクトリへComposeファイルを置く。
2. Oracle側のAdGuard Homeを停止する。
3. `/var/lib/AdGuardHome/AdGuardHome.yaml` を
   `/volume1/docker/adguard/config/AdGuardHome.yaml` へ一度だけコピーする。
4. Oracle側を再開する。
5. 上の「同期 API の接続制限」に従い、NAS に規則を適用する。
6. 規則の適用が成功してから、Container Manager でプロジェクトを起動する。

`AdGuardHome.yaml` だけでDNS・フィルタ・ユーザールールを再現できる。
`data` はquery log、統計、取得済みフィルタの保存先なので、Synology側では新規に開始する。
同期サービスはフィルター、ユーザールール、保護設定を起動時と 1 時間ごとに同期する。
同期先に名前付きのユーザープロフィールがある場合、同期元で指定した管理画面の言語も同期する。
接続に失敗した場合は次回の同期で再試行する。問い合わせログと統計データは同期せず、
各ホストで別々に保持する。
同期の実行結果は `journalctl -u docker-adguardhome-sync` で確認する。

## IPv6

OS 側は `networking.useDHCP` の dhcpcd が DHCPv6 で自動取得するため、必要なのは
Oracle 側の設定だけである。順序は依存関係で決まっており、上位が空だと次の画面の
選択肢が出ない。

1. **対象 VCN(仮想クラウドネットワーク)の特定**: 同名の VCN があるため名前で選ばない。
   インスタンスの Internal FQDN に含まれる VCN 名と、VCN Details の
   **DNS Domain Name** を照合する。
2. **VCN に /56 を追加**: VCN 詳細 → IP administration → Add CIDR Block/Prefix →
   「Assign an Oracle allocated IPv6 /56 prefix」を ON(BYOIP・ULA は使わない)。
   既存の IPv4 通信は切れない。
3. **サブネットに /64 を切る**: サブネット → IP administration → Add IPv6 Prefix →
   下位 8 ビットを 16 進 2 桁で指定(サブネットが 1 個なら `00`)。
4. **ルート表に IPv6 デフォルトルート**: Add Route Rule → Destination `::/0` →
   Target は v4 の `0.0.0.0/0` と同じ Internet Gateway(IPv6 に NAT は無い)。
5. **セキュリティリスト**: Egress に `::/0`・All Protocols を追加(ステートフルなので
   外向き用途に ingress は不要)。Ingress は次の 2 つだけ:
   `::/0` IPv6-ICMP All(経路 MTU 探索・近隣探索に実質必須)、
   `::/0` と `0.0.0.0/0` の UDP 41641(Tailscale の WireGuard 直結。
   無くても中継サーバー経由で動くが遅くなる)。
   **53/853 の ingress は開けない** — Tailscale の DNS はトンネル内を通って
   `tailscale0` に出るため VNIC のポートには届かず、開けても
   オープンリゾルバを公開するだけになる。
6. **VNIC(インスタンスの仮想 NIC)にアドレス割当**: インスタンス → Attached VNICs →
   primary → IP administration → IPv6 Addresses → Assign(subnet prefix から自動割当)。
7. **OS 側の操作は不要**。確認は `ip -6 addr show scope global` と
   `ping -6 -c2 2606:4700:4700::1111`。

割り当てられるアドレスは Ephemeral で、VNIC を作り直すと変わる。
DNS レコードへ直接書く場合は Reserved 化するか、変更前提の運用にする。

## API 署名鍵

OCI CLI と Terraform の認証に使う鍵で、発行は Console 画面でしかできない。
SSH 鍵と同じ公開鍵暗号のペアだが用途は別物で、API リクエストへの署名に使う。
インスタンスの SSH 鍵とは無関係である。

1. Console 右上の人型アイコン → **My profile** を開く
2. **Tokens and keys** タブ(または左メニューの **API keys**)→ **Add API key**
3. **Generate API key pair** を選び、**Download private key** を必ず実行する
   (この画面を閉じると秘密鍵は二度と取得できない)→ **Add**
4. 追加後に表示される **Configuration file preview** を控える
   (user/tenancy の OCID、fingerprint、region。秘密情報は含まれない)

秘密鍵(`*.pem`)は作業マシンの `~/.oci/` に権限 600 で置き、preview の内容から
`~/.oci/config` を作る。どちらも Git に入れない。

## バックアップ削除条件

Public SSH、二台のDNS応答、AdGuard管理画面、Ollama常駐、FreshRSS digest、OCIの
`MemoryUtilization` 到着を確認した後にだけ、導入前のBoot Volume Backupを削除する。

Tailscaleが停止した場合もPublic SSHは利用できる。モバイルの広告除去DNSは利用できなくなり、
端末はTailscaleを切れば端末側の通常DNS（設定していればNextDNS）へ戻る。
