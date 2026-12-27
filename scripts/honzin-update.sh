#!/usr/bin/env bash
set -euo pipefail
# 使い方: honzin-update            master から組み立てて切り替える
#         honzin-update --rollback  直前の版に戻す
build_dir=${HONZIN_BUILD_DIR:-/var/lib/honzin-build}
data_dir=${HONZIN_DATA_DIR:-/var/lib/honzin}
backup_dir=$build_dir/sqlite-backups
keep_backups=5
# 今の honzin は journal_mode を変えないので -journal ができる。-wal・-shm は WAL に変えたときのため。
record_files=(honzin.sqlite honzin.sqlite-journal honzin.sqlite-wal honzin.sqlite-shm)

# nix build は中断を無視する設定を引き継がないので、切り替えの区間のリンクの付け替えには使わない。
# 指す先を Nix に消されないよう、hosts/jupiter/honzin.nix が gcroots からこのリンクへ固定で登録する。
set_link() {
  ln -sfT -- "$2" "$build_dir/$1.new" && mv -T -- "$build_dir/$1.new" "$build_dir/$1"
}

# リンクは shishi が書き換えられる場所にあるので、root で扱う前にストアのパスだけに限る。
# 止めてから失敗しないよう、honzin を止める前に確かめる。
require_store_path() {
  case $1 in
    "${NIX_STORE_DIR:-/nix/store}"/*) ;;
    *)
      echo "honzin-update: not a Nix store path: $1" >&2
      exit 1
      ;;
  esac
}

# 新しい版が記録の形を変えると前の版では開けないので、戻せるように切り替えの前に写す。
# 戻すときに写しを選べるよう、写す直前に動いていた版を付ける。
backup_records() {
  [ -e "$data_dir/honzin.sqlite" ] || return 0
  local target
  target=$backup_dir/$(date -u +%Y%m%dT%H%M%S.%NZ)
  mkdir -p "$target"
  local file
  for file in "${record_files[@]}"; do
    if [ -e "$data_dir/$file" ]; then
      cp -a "$data_dir/$file" "$target/"
    fi
  done
  if [ -n "$1" ]; then
    printf '%s\n' "$1" > "$target/running-version"
  fi
  echo "honzin-update: saved the records to $target"
  local old
  find "$backup_dir" -mindepth 1 -maxdepth 1 -type d | sort | head -n -"$keep_backups" |
    while IFS= read -r old; do rm -rf -- "$old"; done
}

restore_link() {
  local name=$1 target=$2
  if [ "$(readlink -e "$build_dir/$name" || true)" != "$target" ]; then
    if [ -z "$target" ]; then
      rm -f -- "$build_dir/$name"
    else
      set_link "$name" "$target"
    fi
  fi
  if [ "$(readlink -e "$build_dir/$name" || true)" != "$target" ]; then
    echo "honzin-update: could not put back $build_dir/$name (it should point to ${target:-nothing})" >&2
    return 1
  fi
}

failure_hint='see "切り替えに失敗したとき" in docs/honzin-runbook.md of nix-config'

# 止めてから新しい版の起動を試すまでに失敗したら、リンクを両方とも戻せたときだけ元の版で動かし直す。
restore_original() {
  local status=$?
  set +e
  echo "honzin-update: failed before starting the new version; going back to ${current:-no version}" >&2
  local restored=yes
  restore_link previous "$previous" || restored=no
  restore_link current "$current" || restored=no
  if [ "$restored" = no ]; then
    echo "honzin-update: honzin is left stopped. Check: journalctl -u honzin.service" >&2
    echo "honzin-update: $failure_hint" >&2
  elif [ -n "$current" ] && ! systemctl start honzin.service; then
    echo "honzin-update: the original version did not start again. Check: journalctl -u honzin.service" >&2
    echo "honzin-update: $failure_hint" >&2
  fi
  exit "$status"
}

current=$(readlink -e "$build_dir/current" || true)
if [ -n "$current" ]; then
  require_store_path "$current"
fi
previous=$(readlink -e "$build_dir/previous" || true)

case "${1:-}" in
  --rollback)
    if [ -z "$previous" ]; then
      echo "honzin-update: there is no previous version to go back to" >&2
      exit 1
    fi
    require_store_path "$previous"
    next=$previous
    start_hint='if the journal says the records are too new, put back a records copy as "記録の写しを戻す" in docs/honzin-runbook.md of nix-config describes'
    ;;
  '')
    # 組み立てに失敗したら、今の版が動いたまま終わる。
    systemctl start honzin-build.service
    next=$(readlink -e "$build_dir/candidate")
    require_store_path "$next"
    start_hint="to go back to the previous version, run: honzin-update --rollback"
    if [ "$next" = "$current" ]; then
      # 止まっていた場合だけ起動する。動いていれば何もしない。
      if ! systemctl start honzin.service; then
        echo "honzin-update: honzin did not start. Check: journalctl -u honzin.service" >&2
        exit 1
      fi
      echo "honzin-update: already running $current"
      exit 0
    fi
    ;;
  *)
    echo "usage: honzin-update [--rollback]" >&2
    exit 2
    ;;
esac

# リンクを付け替えるのは止めている間だけなので、動いている版は current の指す先と一致する。
running=
if systemctl is-active --quiet honzin.service; then
  running=$current
fi

# 途中で中断されると、どこで止まったかで戻し方が変わる。ここから起動の結果が出るまでは中断を
# 受け付けず、戻すのはコマンドの失敗だけにする。systemctl はこの無視の設定を引き継ぐ。
trap '' HUP INT TERM
trap restore_original EXIT
systemctl stop honzin.service
backup_records "$running"
if [ -n "$current" ]; then
  set_link previous "$current"
fi
set_link current "$next"
trap - EXIT

# 新しい版の起動に失敗したときは、記録の形が変わっている場合があるので元の版へは自動で戻さない。
if ! systemctl start honzin.service; then
  echo "honzin-update: honzin did not start. Check: journalctl -u honzin.service" >&2
  echo "honzin-update: $start_hint" >&2
  exit 1
fi
echo "honzin-update: now running $next"
