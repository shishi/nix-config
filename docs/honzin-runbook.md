# honzin サービスの運用

honzin は、NAS の本のフォルダーを読み取り専用で読む読書用の Web アプリです。
このリポジトリーの `hosts/jupiter/honzin.nix` が、ビルド・本体・Tailscale Service での公開を定義します。
ソースの場所、本のフォルダー、ポートはこのファイルで設定します。

## サービスとビルド

| 定義 | 役割 |
| --- | --- |
| `honzin-build.service` | honzin の repo の `master` の commit から Nix のパッケージを組み立て、`/var/lib/honzin-build/candidate` に置きます |
| `honzin.service` | 本体。`/var/lib/honzin-build/current` の版を `127.0.0.1` で動かします |
| `honzin-serve.service` | 本体を Tailscale Service `svc:honzin` の 443 番で公開します |
| `honzin-update` | 組み立てに成功したら、記録を写してから版を切り替え、準備完了を待ちます |

組み立てに使うのは `master` の commit だけです。作業ツリーの変更や別のブランチは配備に入りません。
組み立ての間も、今の版は動き続けます。止まるのは、切り替えで止めてから新しい版の準備完了を確かめるまでの間です。起動を待つのは最長 90 秒です。
本体は NAS が読めないと起動に失敗し、30 秒おきにやり直し続けます。

記録は `/var/lib/honzin/honzin.sqlite` にあります。
本のフォルダーはサービスの中で `/srv/honzin-books` として読み取り専用で見え、NAS のほかの場所とホームは見えません。

## 初回の導入

`tailscale-config` で `svc:honzin` を定義し、ホストの自動承認を設定してから、NixOS 構成を適用します。
Service を定義する前に適用して `honzin-serve.service` が起動に失敗した場合も、30 秒おきにやり直します。定義した後に `systemctl status honzin-serve.service` で起動を確かめます。

```sh
sudo nixos-rebuild switch --flake .#jupiter
sudo honzin-update
```

`honzin-update` を実行するまでは、`honzin.service` は条件を満たさないため起動しません。

## 更新

honzin の変更を `master` に統合してから実行します。
honzin の `flake.lock` を変えた場合も、NixOS 構成の変更や再適用は要りません。

```sh
sudo honzin-update
```

組み立てに失敗すると、今の版が動いたまま失敗で終わります。
組み立てた結果が今の版と同じなら、再起動せずに終わります。
切り替えの前に、記録を `/var/lib/honzin-build/sqlite-backups/<日時>/` へ写します。直近 5 回分を残します。
写す直前に honzin が動いていた場合は、写しの `running-version` に、そのとき動いていた版のストアのパスを書きます。
起動に失敗した後などで止まっていた場合は `running-version` を置きません。この写しは「記録の写しを戻す」のコマンドでは選ばれませんが、残ります。

切り替えの間は Ctrl-C を受け付けません。受け付けないのは、honzin の停止・記録の写し・リンクの付け替え・新しい版の起動の待ちです。
このうち起動の待ちは最長 90 秒で、区間全体は停止と記録の写しにかかる時間の分だけ長くなります。
新しい版の起動に失敗したら、元の版へは自動で戻さず、戻し方を表示して失敗で終わります。

### 切り替えに失敗したとき

新しい版の起動を試す前に失敗した場合は、`current` と `previous` のリンクを元に戻します。
両方が元の版を指していると確かめられたときだけ、元の版を起動し直してから失敗で終わります。
どちらかを戻せなかった場合は、別の版を動かさないよう honzin を止めたまま、戻せなかったリンクと戻す先の版を表示して失敗で終わります。
元の版を起動し直せなかった場合は、起動の失敗を表示して失敗で終わります。このとき systemd は 30 秒おきに元の版の起動をやり直します。
どちらの場合も、`journalctl -u honzin.service` と表示された内容で原因 (空き容量の不足など) を確かめて直します。
そのうえで `sudo honzin-update` をもう一度実行すると、今のリンクを読み直して切り替えをやり直し、`master` の版で起動します。

巻き戻しの途中で止まったままになった場合も、まず `sudo honzin-update` で `master` の版を動かします。
巻き戻しの途中で止まると、前の版へのリンクが失われていることがあります。その場合、`--rollback` では前の版に戻れません。

## 切り戻し

```sh
sudo honzin-update --rollback
```

直前の版で起動し直します。もう一度 `sudo honzin-update` を実行すると、`master` の版に戻ります。
`--rollback` も、切り替えの前に記録を写します。

### 記録の写しを戻す

新しい版が記録の形を変えていると、前の版は記録を開かずに止まります。
このとき journal に「この記録を書いた版と同じか、より新しい版の honzin を使ってください」と出ます。
その場合は、戻す先の版が動いていたときの写しのうち一番新しいものを戻してから起動します。
`--rollback` の直前に作られた写しは新しい形の記録なので、戻しても直りません。
写した後に進めた読書の位置は失われます。

次のコマンドは Bash 構文です。fish の場合は、先に `bash` を起動してから実行します。
戻す先は、今の `current` が指す版です。`--rollback` の後なら、戻した先の版です。

```bash
want=$(readlink -e /var/lib/honzin-build/current)
backup=$(grep -lxF "$want" /var/lib/honzin-build/sqlite-backups/*/running-version | sort | tail -n 1)
backup=${backup%/running-version}
echo "${backup:?この版が動いていたときの写しがありません}"
```

表示された場所を確かめてから、写しを戻します。
SQLite は記録の横のファイル (`-journal`・`-wal`・`-shm`) を記録の一部として読むので、写しを戻す前に、残っているものを消します。

途中のコマンドが失敗したら、そこで止まり、起動へは進みません。

```bash
test -d "$backup" &&
  sudo systemctl stop honzin.service &&
  sudo rm -f /var/lib/honzin/honzin.sqlite-journal /var/lib/honzin/honzin.sqlite-wal /var/lib/honzin/honzin.sqlite-shm &&
  sudo cp -a "$backup"/honzin.sqlite* /var/lib/honzin/ &&
  sudo systemctl start honzin.service
```

写しは直近 5 回分だけ残すので、切り替えを繰り返すと、戻す先の版の写しが先に消えていることがあります。

## 配備を外す

配備そのものを外すときは、`hosts/jupiter/default.nix` の `imports` から `./honzin.nix` を外して構成を適用します。
公開と本体が止まります。`/var/lib/honzin` と `/var/lib/honzin-build` は残るので、要らなければ手で消します。
Tailscale Service 自体は、次の順で消します。

1. `tailscale-config` の PR で、`services.json` から `svc:honzin` を外し、`policy.hujson` の `autoApprovers` と `tests` から `svc:honzin` を外します。`tests/services-config.sh` の期待値も合わせます。PR をマージします。
2. Git から外した `svc:honzin` を、Tailscale の管理画面の Services で消します。`tailscale-config` の反映は、定義から外したサービスを消さないためです。API で消す場合は、OAuth のスコープ `services` を持つアクセストークンで `DELETE https://api.tailscale.com/api/v2/tailnet/-/services/svc:honzin` を呼びます。
3. 管理画面の Services の一覧に `svc:honzin` が無いことを確かめます。

## 起動・障害の確認

```sh
systemctl status honzin.service honzin-serve.service
journalctl -u honzin-build.service -u honzin.service -n 80 --no-pager
curl --fail http://127.0.0.1:8390/api/health
readlink /var/lib/honzin-build/current /var/lib/honzin-build/previous
tailscale serve status
```

動いている間に NAS が切れて戻った後に本が読めない場合は、`sudo systemctl restart honzin.service` で起動し直してから、本が開けるか確かめます。
