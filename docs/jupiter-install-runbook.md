# jupiter: NixOS 初期インストール手順書

## 0. 目的と完了条件

未インストールの Jupiter に NixOS を配置し、LUKS で暗号化されたシステムを
初回起動できる状態にする。Secure Boot の鍵と initrd SSH ホスト鍵は
インストール中に作成するが、Secure Boot の有効化と LUKS2 ボリュームへの TPM2 登録は扱わない。

この手順書の完了後は
[Secure Boot／TPM2 手順書](jupiter-secure-boot-runbook.md)へ進む。
秘密情報の作成と更新は
[Jupiter の秘密情報手順書](jupiter-secrets-runbook.md)を使う。

コマンドブロックは Bash 構文で記載する。現在のシェルが fish の場合は、
先に `bash` を起動してから実行する。

## 1. 前提と対象の確認

次の実機情報は 2026-08-22 に確認済みである。

- `hosts/jupiter/hardware-configuration.nix` は実機の
  `nixos-generate-config --show-hardware-config --no-filesystems` の出力そのもの。
  スタブではない
- ディスクは `nvme0n1`(KINGSTON OM8PGP41024Q-A0 / 953.9 GB)1 本。
  `hosts/jupiter/disko.nix` の `device` と一致している。**§2.3 の `disko` フェーズは
  これを実際に消去する。**別のディスクを指していれば取り返しがつかないので、
  機体を変えるときはここだけ確認し直す
- USB イーサは `enp198s0f3u1`、ドライバーは `r8152`。`boot.initrd.availableKernelModules`
  に含まれている
- TPM は `/dev/tpm0`、メジャーバージョン 2。Secure Boot は `disabled`

**USB イーサネットアダプタは挿しっぱなしにする。** 「復旧が要るときに挿す」は
成立しない — 復旧が要るのは TPM 解錠に失敗して遠隔にいるときで、その瞬間に挿す手は
そこに無い。少なくとも、失敗しうる再起動
([Secure Boot／TPM2 手順書 §6](jupiter-secure-boot-runbook.md) が挙げる操作)の
**前**には挿してあること。挿さっていなければ initrd のリンクは
上がらず、復旧手段は物理コンソールだけになる。内蔵は Intel AX210 の無線のみで、
initrd に無線を入れると wpa_supplicant と資格情報を initrd へ持ち込むことになる
ため、そこまではしない。

この手順書は、対象マシンにまだ NixOS がインストールされていない場合だけ使う。

フェーズ分割と対象機上での鍵生成は 2026-08-21 に検証用 VM で通しリハーサルした。
SOPS を使う現行ラッパーはフィクスチャで自動テストしているが、実機への現行
`nixos-anywhere` は未確認である。確認済みの範囲は後段に明記する。

### なぜ素直に流すと失敗するか

`boot.lanzaboote.enable = true;` と
`hostKeys = [ "/var/lib/initrd-ssh/ssh_host_ed25519_key" ];` はどちらも、
対象マシンに既に `/var/lib/sbctl`(sbctl の鍵)と
`/var/lib/initrd-ssh/ssh_host_ed25519_key`(initrd SSH のホストキー)が
存在することを前提にしている。lanzaboote の `lzbt install` は
`--public-key` / `--private-key`(既定値 `/var/lib/sbctl/keys/db/db.{pem,key}`)を
渡され、nixpkgs の `initrd-ssh.nix` は `boot.initrd.secrets` 経由で
`append-initrd-secrets` に `cp -a` させる。新規インストール先にはどちらも
無い。しかも **disko がディスクを消去・暗号化し root ファイルシステムを展開した後**の
ブートローダ設置段で落ちるため、ブート不能な中途半端な状態で止まる。

稼働中の Jupiter に sudo で入って鍵を生成する通常の経路
([Secure Boot／TPM2 手順書 §2.1・§2.2](jupiter-secure-boot-runbook.md))は、
初回インストールでは前提が崩れる。鍵が無いと起動できず、鍵を作るには
そのマシンに到達している必要がある、という循環になるため。

### 採る方法と、採らなかった方法

**ラッパーが `nixos-anywhere` を phase で 2 回に分け、その間に対象機上で鍵を
`/mnt` へ作る。**

- 初期インストール用の秘密は SOPS で暗号化して Git 管理する。
- リポジトリのラッパーは `secrets/jupiter/bootstrap.yaml` 全体を tmpfs へ復号・検証し、フェーズごとに
  配送する秘密だけを絞る。手動の秘密配送オプションは受け付けない。
- sbctl の鍵と initrd ホスト鍵は対象機上で生成する。Secure Boot の秘密鍵を
  ワークステーションへ経由させず、ディスク上の配置も手作業しない。
- **任意コマンドを実行するフックは無い**(nixos-anywhere 1.13.0)。対象機上で
  処理を挟むには phase を分割するしかないため、ラッパーが disko と install の
  間に SSH で鍵生成を差し込む。
- **`boot.lanzaboote.enable` や `hostKeys` を初回だけ外す案は採らない。**
  宣言を成立させられないのは設計が間違っているサインなので、宣言の方を
  そのまま通す。

## 2. インストール手順

ワークステーションと秘密の準備(§2.0・§2.1)を除くと、人間の操作は次の 3 か所だけで、間はすべて
`jupiter-install` が自動で進める。ラッパーも操作が要る箇所では `[操作]` を
先頭に付けた案内を出すので、画面の案内とこの一覧は一致する。

1. **コンソール**(§2.2): インストーラーを起動し、`sudo passwd root` と IP の確認
2. **ワークステーション**(§2.3): `nix run .#jupiter-install ...` を実行し、
   直後に root パスワードを 1 回入力する。以降、完了表示まで操作は無い
3. **完了表示**(§2.3〜§2.4): fingerprint の保存、配送一覧の照合、
   表示された停止コマンドの実行

### 2.0 ワークステーションを用意する

ワークステーションは、nix-config のチェックアウトで `jupiter-install` を実行し、
対象機のインストーラーへ SSH で接続する機械である。Nix の使える Linux 機が
あればそれを使い、この節は飛ばす。

無ければ、別の機械の VM で §2.2 と同じ NixOS インストーラー ISO をライブ起動し、
ワークステーションにする。仮想ディスクは要らない。VM から対象機へ SSH が通れば
足りるので、VM のネットワークは NAT でよい。メモリは 8 GiB を割り当てる。ライブ
起動ではストアの書き込み先が tmpfs になり、上限は搭載メモリの半分である。そこへ
flake の input と Jupiter の `.drv` 一式(約 0.8 GiB)とラッパーの依存が載る。加えて評価そのものが
約 2 GiB を使う(どちらも 2026-12 に稼働中の Jupiter で測った値で、ISO 上では測っていない)。
足りなければ `df -h /nix/.rw-store` と `free -h` で残りを確かめて増やす。

§2.1 は VM に入る前に済ませ、暗号化済みファイルを含むコミットを GitHub へ push して
おく。VM は GitHub から clone するので、push していない変更は VM に届かない。
VM 上で §2.1 を行う場合は Git のユーザー名とメールアドレスの設定から必要になる。

通常のワークステーションとは次の点が異なる。

- **§2.3 のコマンドに `--build-on remote` を付ける。** `nixos-anywhere` は既定で
  システム一式をワークステーションのストアに揃えてから対象機へ送る。ライブ起動の
  ストアはメモリ上にあり、Jupiter の一式(2026-12 時点で約 35 GiB)は収まらない。
  `--build-on remote` なら対象機がバイナリキャッシュから `/mnt` へ直接取り込む。
  `jupiter-install` はこの引数をそのまま `nixos-anywhere` へ渡す。
- **`NIX_CONFIG` で Nix の設定を足す。** ISO では `nix-command` と `flakes` が
  有効になっていない(§2.2 末尾)。また、この flake は `nixConfig` で追加の
  バイナリキャッシュを宣言しており、許可を保存していない環境では flake を読むたびに
  Nix が採用するかを `(y/N)` で尋ねる。`nixos-anywhere` の内部の `nix` 呼び出しでも
  尋ねるため、§2 冒頭で操作が無いとした区間で入力待ちのまま止まる。下の `export` で
  両方を有効にすると、ラッパーと `nixos-anywhere` の子プロセスにも届く。
- **電源を切ると、管理用 age 鍵とチェックアウトも消える。** 鍵がディスクに残らない
  代わりに、VM を起動し直したら以下の準備をやり直す。

準備は VM 外の端末から SSH で行う。管理用 age 鍵やコマンドを貼り付けられるためで、
VM のコンソールへ長い鍵を手で打つと誤入力しやすい。VM のコンソールで `passwd` を
実行して `nixos` ユーザーにパスワードを設定し、VM 外から `nixos@` で接続する
(NAT なら VM の 22 番へのポート転送を設定する)。接続後、次を実行する。

```bash
export NIX_CONFIG=$'extra-experimental-features = nix-command flakes\naccept-flake-config = true'
nix shell nixpkgs#git -c git clone https://github.com/shishi/nix-config.git
cd nix-config
umask 077
cat > secrets/management-age-key.txt
```

`cat` が入力を待つので、パスワードマネージャーに控えた管理用 age 鍵を貼り付け、
Enter を押してから Ctrl+D で閉じる(改行で終わらない行は Ctrl+D 1 回では閉じない)。
続けて、貼り付けた鍵が `bootstrap.yaml` の暗号化に使われた鍵と一致することを確かめる。
1 行目の出力と、2 行目の出力の `recipient:` の値が同じならよい。違う鍵でも
ラッパーはディスクを消す前の復号で止まるが、ここで確かめれば準備の段階で気づける。

```bash
nix shell nixpkgs#age -c age-keygen -y secrets/management-age-key.txt
grep recipient secrets/jupiter/bootstrap.yaml
```

最後に、`jupiter-install` の `ssh-copy-id` が対象機へ置く SSH 鍵を作る。この鍵は
インストーラーへの接続にだけ使い、VM と一緒に消える。

```bash
ssh-keygen -t rsa -b 4096 -N '' -f ~/.ssh/id_rsa
```

### 2.1 暗号化済みの秘密を準備する

[秘密情報手順書](jupiter-secrets-runbook.md) に従い、暗号化済みの
`secrets/jupiter/.sops.yaml`、`secrets/jupiter/bootstrap.yaml`、`secrets/jupiter/runtime.yaml` と、
Git 管理対象外の管理用 age 鍵を準備する。3 つの暗号化済みファイルを
同じコミットに含めてから次へ進む。

### 2.2 インストーラーを起動して root パスワードを設定する

**USB イーサネットアダプタを挿してから起動する。** この機体に有線 LAN ポートは
無く、`nixos-anywhere` はワークステーションから対象機の sshd へ繋ぐので、対象機が
先に IP を持っている必要がある。アドレスを配るのは **NetworkManager**
(上流 `installation-cd-minimal.nix` の既定。生成された toplevel の
`multi-user.target.wants/` に `NetworkManager.service` があること、`dhcpcd` の
ユニットは無いことを実測)なので、アダプタが挿さっていれば DHCP で付く。
無線しか無い状態だと、コンソールで `nmtui` などを手で叩くまでネットワークに
出られない。

起動したらコンソールで IP を確認する。インストール中に画面を見るのは通常ここ
だけである。途中で再起動してアドレスが変わった疑いが出たら、`install` フェーズの前に
もう一度確認する。インストーラー起動前の Secure Boot 無効化、初回起動での LUKS
パスフレーズ入力、Secure Boot／TPM2 手順書 §2.5・§2.7 のファームウェア操作には
別途コンソールが要る。

```bash
ip -brief addr show
```

以降の `<target>` はこの IP。`<port>` は対象機の sshd のポートで、既定の 22 なら
`--ssh-port` / `-p` は省いてよい(リハーサルでは VM の NAT ポート転送を挟んだ
ため明示した)。

**コンソールで `nixos` として `sudo passwd root` を 1 回実行する。**
`nixos-anywhere` は disko と install の両フェーズで `root@` へ接続するが、素の
`nixos-minimal` ISO には root の `authorized_keys` が無い。インストーラーの `root` と
`nixos` は空パスワードで、空パスワードでの SSH ログインは sshd が拒否される。
公開鍵の配置は `jupiter-install` が冒頭に `ssh-copy-id` で行い、いま設定した root の
パスワードをそのとき 1 回だけ尋ねられる。以降の SSH 接続はすべて鍵で認証する。
接続先は常に `root@` である。disko と対象機上の鍵生成が root 権限を要るためで、
`nixos` ユーザーで繋いで `sudo` する形は採らない(人間の手順は減らず、
遠隔コマンドすべてに sudo の配管が増えるだけ)。ラッパーも `root@` 以外を拒否する。

インストーラーの `nixos` は wheel に属し `security.sudo.wheelNeedsPassword` が false
なので、`sudo` はパスワードを聞かない。実機で打つのは `sudo passwd root` だけになる。

インストーラーへ繋ぐ SSH 接続はすべて `jupiter-install` が行い、
`StrictHostKeyChecking=no` と `UserKnownHostsFile=/dev/null` を wrapper が固定で
付ける(`--ssh-option` は受け付けない)。ISO の `/etc/ssh` は tmpfs で
**インストーラーのホスト鍵は起動のたびに作り直される**ため、`known_hosts` に
記録するとインストーラーの 2 回目の起動でも、インストール後の jupiter へ
同じアドレスで繋ぐときにも `REMOTE HOST IDENTIFICATION HAS CHANGED` になる。
記録しなければどちらも起きない。手で `ssh` する場合も同じ 2 つを付ける。

この手順は自宅 LAN を信頼境界に含め、初回の SSH ホスト鍵を別経路では照合しない。
信頼できないネットワーク越しのインストールは、この手順と `jupiter-install` の
対象外である。

ラッパーは対象機上の鍵生成に `nix run` を使うため、`nix-command` と `flakes` を
コマンドで明示している。素の `nixos-minimal` ISO ではどちらも有効になっていない
(実測: `nix config show` が `nix-command` 不足で失敗する)。

### 2.3 インストールを実行する(鍵配置 → disko → 鍵生成 → install → 配送確認)

ワークステーション側の nix-config チェックアウトで実行する。ラッパーは次の固定順で
進める。順序と秘密の配送はラッパーが所有し、`--phases` や秘密配送の引数は受け付けない。

1. `ssh-copy-id` で自分の公開鍵を対象機の root へ置く。未配置なら §2.2 で設定した
   root パスワードをここで 1 回だけ聞かれる(配置済みなら何も聞かれない)
2. `secrets/jupiter/bootstrap.yaml` を管理用 age 鍵で tmpfs 上へ復号・検証し、`disko` フェーズへ
   LUKS パスフレーズだけを渡してディスクを消去・暗号化・マウントする
   (`hosts/jupiter/disko.nix` の `passwordFile = "/tmp/secret.key"` に対応する引数は
   内部で追加する)。値を引数、ログ、Nix ストア、永続ファイルへ出さない
3. 対象機上で sbctl の鍵(`GUID` と `keys/{PK,KEK,db}/*.{key,pem}`)と initrd SSH
   ホスト鍵を生成し、`/mnt/var/lib` へ置く。Secure Boot の秘密鍵はワークステーションを
   経由しない
4. `install` フェーズで SSH 鍵、GPG エクスポート、ログイン用 yescrypt ハッシュ、
   Jupiter 用 age 鍵を配送し、NixOS 本体をインストールする。`secrets/jupiter/runtime.yaml` も
   Jupiter 用鍵で復号検証してから進む。一時平文は成功時と失敗時の両方で削除する
5. 配送された秘密の所有者・mode の一覧を表示し、空のファイルがあれば失敗にする
   (値そのものは表示しない)

```bash
nix run .#jupiter-install -- --target-host root@<target> --ssh-port <port>
```

§2.0 のライブ起動の VM から実行する場合は、§2.0 の `NIX_CONFIG` を export した
シェルで次の形にする。

```bash
nix run .#jupiter-install -- --target-host root@<target> --ssh-port <port> --build-on remote
```

`Successfully installed Lanzaboote.` と `installation finished!` が出れば、
初回インストールで鍵が存在しない問題は通過している。

ラッパーが出力する initrd SSH ホスト鍵のフィンガープリントは
[Secure Boot／TPM2 手順書 §5.2](jupiter-secure-boot-runbook.md) の照合に使う。
パスワードマネージャーなど、復旧時に Jupiter 以外から読める場所へ保存する。
公開鍵の指紋は秘密ではないが、機体を特定する情報なので公開リポジトリには
入れない。`/var/lib` は暗号化された `/` の上にあり、initrd で止まった状態では
参照できない。

**途中で失敗・中断した場合は、対象機のコンソールで `ip -brief addr show` を見て
`<target>` がそのインストーラーの現在のアドレスであることを確かめてから、同じ
コマンドを再実行する。** `disko` からやり直され、鍵も作り直される
(フィンガープリントは新しい出力で保存し直す)。DHCP でアドレスが移り、
旧アドレスを別のホストが取っていることがある。**disko は再フォーマットなので、
別のホストに対して実行してはならない。** 対象機が再起動していた場合は、
インストーラーの tmpfs(root のパスワードと `authorized_keys`)も消えているため
§2.2 からやり直す。

最後にラッパーが配送された秘密の一覧を表示する。期待: shishi の `.ssh` と秘密鍵は
`1000:100`、Jupiter 用 age 鍵とログイン用ハッシュは `root:root` である。秘密鍵、
age 鍵、GPG エクスポート、ハッシュのパーミッションは `0600`、SSH 公開鍵は `0644`
である。空のファイルはラッパーが失敗にするので、人間が照合するのは所有者と
mode だけである。

### 2.4 停止してインストーラーメディアを外す

ラッパーが完了時に `<target>` と `<port>` を埋めた停止コマンドを表示するので、
一覧を確認できたらそれを実行する。

```bash
ssh -p <port> -o UserKnownHostsFile=/dev/null -o StrictHostKeyChecking=no root@<target> 'swapoff -a; umount -R /mnt && cryptsetup close cryptroot'
```

`umount` と `cryptsetup close` が成功したことを確認してから再起動する。
**`--phases reboot` は使わない**(下の起動項目の始末をする前に再起動すると
インストーラーが再び立ち上がる)。

**`nixos-install` は EFI の起動項目を作らない。** 実機(2026-08-22)の
`efibootmgr` は `BootOrder: 0002,0003` で、0002 は disko が消した Windows の
項目、0003 がインストーラーの USB だった。NixOS の項目は無い。ESP には
フォールバック経路(`EFI/BOOT/BOOTX64.EFI`)が置かれるので、**USB を抜けば**
0002 が失敗してフォールバックでディスクから起動する。

USB を抜かずに済ませるなら、ファームウェア変数に項目を作る。ローダーは
`EFI/systemd/systemd-bootx64.efi`(lanzaboote が署名版に差し替えたもの)。

```
efibootmgr
efibootmgr -c -d /dev/nvme0n1 -p 1 -L 'NixOS Boot Manager' -l '<systemd-boot のパス>'
efibootmgr
```

`-l` に渡すパスは ESP からの相対で、区切りはバックスラッシュ。
新しい `NixOS Boot Manager` が BootOrder の先頭にあることを確認する。
消去済み OS の起動項目は起動に必須ではない。削除する場合は、表示された
ラベルと対象ディスクを照合してから、実際の起動項目 ID を `efibootmgr -b <ID> -B`
へ渡す。過去の実測 ID を再利用しない。

## 3. 初回起動後の確認

初回起動では TPM2 がまだ未登録なので、コンソールで LUKS パスフレーズを
聞かれる。秘密情報手順書で登録した値を使う。

ラッパーの一時平文は終了時の処理が削除する。ワークステーション側に手動で消す平文
ファイルは無い。

**`known_hosts` にインストーラーの鍵が残っていたら消す。** インストール後の機体は
インストーラーとは別のホスト鍵を出すので、素の `ssh` は
`REMOTE HOST IDENTIFICATION HAS CHANGED` で止まる。

```bash
ssh-keygen -R <target>
```

消したあと接続すると新しい鍵の受理を聞かれる。**受理する前に、対象機が出している
指紋と照合する。**

```bash
ssh-keyscan <target> | ssh-keygen -lf -
```

初回起動時に `import-shishi-gpg-secret.service` が GPG エクスポートを自動インポートする。
ユニットは ownertrust を設定して実際のクリア署名を検証し、成功した場合だけエクスポートを
削除する。手動インポートは不要である。失敗時はユニットを失敗状態にしてエクスポートを残す。

```bash
systemctl show import-shishi-gpg-secret.service --property=Result --value
test ! -e ~/gpg-secret.asc
```

期待値は `success` で、GPG エクスポートは存在しない。`failed` の場合は
エクスポートが残るので、ユニットのジャーナルを調べてから再実行する。

ログインパスワードから生成した yescrypt ハッシュを使うのは、shishi の初回作成時だけ
である。`mutableUsers = true` なので、暗号文のログインパスワードを変えても
既存ユーザーには反映しない。インストール後は
[秘密情報手順書 §5.1](jupiter-secrets-runbook.md) に従い、Jupiter 上のパスワードと
暗号文を別々に同じ値へ更新する。

Jupiter は起動時に SMB 資格情報を `/run/secrets/smb-mars-shishi` へ復号する。
`/mnt/mars/shishi` へのアクセスが systemd の自動マウントを起動するため、NAS が停止中でも
Jupiter の起動は継続する。資格情報の内容は表示せず、パーミッションと接続だけを確認する。

```bash
sudo stat -c '%a %U:%G %n' /run/secrets/smb-mars-shishi
ls /mnt/mars/shishi >/dev/null
```

期待するパーミッションと所有者は `400 root:root` である。実 NAS 接続は手動確認であり、
このリポジトリの自動テストでは未確認である。

## 4. Secure Boot／TPM2 手順への引き継ぎ

インストール時に sbctl 鍵と initrd SSH ホスト鍵を作成し、Lanzaboote まで
適用している。この経路では、[Secure Boot／TPM2 手順書](jupiter-secure-boot-runbook.md)
の鍵生成と `nixos-rebuild switch` を繰り返さない。

初回起動時点では Secure Boot は無効で、TPM2 も未登録である。
LUKS パスフレーズで起動した後、Secure Boot／TPM2 手順書の
「セットアップモードに入る」から続ける。既にセットアップモードの場合は、PK を消去せず
鍵の登録へ進む。

## 5. 検証済み範囲と制限

フェーズ分割と対象機上での鍵生成は VirtualBox VM で確認済みである。
SOPS を使うラッパーはフィクスチャで自動テストしている。
現行ラッパーによる実機の `nixos-anywhere` は未確認である。
§2.0 のライブ起動の VM から `--build-on remote` で入れる経路は、
この引数の渡り方と `nixos-anywhere` の取り込み先をコードで確かめただけで、
通しでは実行していない。

実機では `<target>` と `<port>` を実際の値へ置き換える。
インストーラー起動前は Secure Boot を無効にする。ファームウェアメニューの操作は
ベンダー依存であり、この手順書では確認していない。
