#!/usr/bin/env bash
set -euo pipefail
script=${1:?usage: honzin-update.test.sh path/to/honzin-update.sh [path/to/honzin-runbook.md]}
script=$(realpath "$script")
# 手順書のコマンドも試すときだけ渡す。flake の check はスクリプトだけを持ち込む。
runbook=${2:-}
task_tmp=$(mktemp -d)
trap 'rm -rf "$task_tmp"' EXIT
mkdir "$task_tmp/bin" "$task_tmp/store" "$task_tmp/data"
export HONZIN_BUILD_DIR=$task_tmp/build
export HONZIN_DATA_DIR=$task_tmp/data
export HONZIN_TEST_LOG=$task_tmp/log
export HONZIN_TEST_ACTIVE=$task_tmp/active
export NIX_STORE_DIR=$task_tmp/store
mkdir "$HONZIN_BUILD_DIR"
for version in v1 v2 v3 v4; do mkdir "$task_tmp/store/$version"; done

# ln・mv・cp は本物を使う。偽物は systemctl と nix だけにする。
printf '#!%s\n' "$BASH" > "$task_tmp/bin/systemctl"
cat >> "$task_tmp/bin/systemctl" <<'STUB'
set -euo pipefail
printf '%s\n' "$*" >> "$HONZIN_TEST_LOG"
# 端末の Ctrl-C と同じく、親とこのコマンドの両方に届ける。
if [ "$*" = "${HONZIN_TEST_SIGNAL_AT:-}" ]; then kill -"${HONZIN_TEST_SIGNAL:-INT}" "$PPID" "$$"; fi
case "$*" in
  'start honzin-build.service')
    if [ "${HONZIN_TEST_BUILD_EXIT:-0}" -ne 0 ]; then exit "$HONZIN_TEST_BUILD_EXIT"; fi
    ln -sfn "$HONZIN_TEST_CANDIDATE" "$HONZIN_BUILD_DIR/candidate" ;;
  'start honzin.service')
    if [ "${HONZIN_TEST_START_EXIT:-0}" -ne 0 ]; then exit "$HONZIN_TEST_START_EXIT"; fi
    touch "$HONZIN_TEST_ACTIVE" ;;
  'stop honzin.service')
    rm -f "$HONZIN_TEST_ACTIVE"
    # 止めた後に起きる障害を作る。
    eval "${HONZIN_TEST_AFTER_STOP:-}" ;;
  'is-active --quiet honzin.service') test -e "$HONZIN_TEST_ACTIVE" ;;
  *) echo "unexpected systemctl call: $*" >&2; exit 99 ;;
esac
STUB
# 切り替えに Nix を使わないことを、呼ばれたら記録して失敗する偽物で確かめる。
printf '#!%s\n' "$BASH" > "$task_tmp/bin/nix"
cat >> "$task_tmp/bin/nix" <<'STUB'
printf 'nix %s\n' "$*" >> "$HONZIN_TEST_LOG"
exit 99
STUB
printf '#!%s\nexec "$@"\n' "$BASH" > "$task_tmp/bin/sudo"
chmod +x "$task_tmp/bin/systemctl" "$task_tmp/bin/nix" "$task_tmp/bin/sudo"
export PATH="$task_tmp/bin:$PATH"

store=$task_tmp/store
expect_log() {
  printf '%s\n' "$@" > "$task_tmp/expected"
  diff -u "$task_tmp/expected" "$HONZIN_TEST_LOG"
  : > "$HONZIN_TEST_LOG"
}
expect_link() {
  test "$(readlink "$HONZIN_BUILD_DIR/$1")" = "$2"
}
run_expecting() {
  local expected=$1
  shift
  set +e
  bash "$script" "$@" 2> "$task_tmp/stderr"
  local result=$?
  set -e
  test "$result" -eq "$expected"
}
# 手順書の節にある bash のブロックを、試験の場所に置き換えて取り出す。
runbook_section() {
  awk -v title="### $1" '$0 == title { section = 1; next }
    section && /^##/ { section = 0 }
    section && /^```bash$/ { block = 1; next }
    section && block && /^```$/ { block = 0; next }
    section && block' "$runbook" |
    sed -e "s#/var/lib/honzin-build#$HONZIN_BUILD_DIR#g" -e "s#/var/lib/honzin/#$HONZIN_DATA_DIR/#g"
}
backup_labels() {
  find "$HONZIN_BUILD_DIR/sqlite-backups" -mindepth 1 -maxdepth 1 -type d | sort |
    while IFS= read -r backup; do cat "$backup/running-version" 2> /dev/null || echo none; done
}
switch_log=('is-active --quiet honzin.service' 'stop honzin.service' 'start honzin.service')

# 初回: 記録がまだ無いので写さずに切り替える。
export HONZIN_TEST_CANDIDATE=$store/v1
bash "$script"
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v1"
test ! -e "$HONZIN_BUILD_DIR/previous"

# 同じ版: 止めずに終わる。
bash "$script"
expect_log 'start honzin-build.service' 'start honzin.service'

# 組み立ての失敗: 今の版を動かしたまま、失敗で終わる。
export HONZIN_TEST_CANDIDATE=$store/v2
HONZIN_TEST_BUILD_EXIT=42 run_expecting 42
expect_log 'start honzin-build.service'
expect_link current "$store/v1"

# 組み立ての間は中断でき、honzin を止めずに終わる。
HONZIN_TEST_SIGNAL_AT='start honzin-build.service' run_expecting 130
expect_log 'start honzin-build.service'
expect_link current "$store/v1"
test -e "$HONZIN_TEST_ACTIVE"

# 新しい版: 動いていた版を付けて記録を写してから切り替える。
printf 'db' > "$HONZIN_DATA_DIR/honzin.sqlite"
printf 'journal' > "$HONZIN_DATA_DIR/honzin.sqlite-journal"
printf 'wal' > "$HONZIN_DATA_DIR/honzin.sqlite-wal"
bash "$script"
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"
backup=$(find "$HONZIN_BUILD_DIR/sqlite-backups" -mindepth 1 -maxdepth 1 -type d)
test "$(cat "$backup/honzin.sqlite")" = db
test "$(cat "$backup/honzin.sqlite-journal")" = journal
test "$(cat "$backup/honzin.sqlite-wal")" = wal
test ! -e "$backup/honzin.sqlite-shm"
test "$(cat "$backup/running-version")" = "$store/v1"

# 止めた後に写せない: リンクを変えずに今の版を起動し直し、失敗で終わる。
export HONZIN_TEST_CANDIDATE=$store/v3
mv "$HONZIN_BUILD_DIR/sqlite-backups" "$task_tmp/kept-backups"
: > "$HONZIN_BUILD_DIR/sqlite-backups"
run_expecting 1
rm "$HONZIN_BUILD_DIR/sqlite-backups"
mv "$task_tmp/kept-backups" "$HONZIN_BUILD_DIR/sqlite-backups"
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"

# 止めた後に current を付け替えられない: 付け替えた previous を戻して今の版を起動し直し、失敗で終わる。
block_current_new="mkdir -p $HONZIN_BUILD_DIR/current.new/x"
HONZIN_TEST_AFTER_STOP=$block_current_new run_expecting 1
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"
HONZIN_TEST_AFTER_STOP=$block_current_new run_expecting 1 --rollback
expect_log "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"
rm -rf "$HONZIN_BUILD_DIR/current.new"

# current を元に戻せない: 起動せず、戻らなかったリンクと戻す先・調べ方を示して失敗で終わる。
HONZIN_TEST_AFTER_STOP="rm $HONZIN_BUILD_DIR/current; mkdir -p $HONZIN_BUILD_DIR/current/x" run_expecting 1
expect_log 'start honzin-build.service' 'is-active --quiet honzin.service' 'stop honzin.service'
grep -qF "could not put back $HONZIN_BUILD_DIR/current (it should point to $store/v2)" "$task_tmp/stderr"
grep -q 'journalctl -u honzin.service' "$task_tmp/stderr"
grep -q '切り替えに失敗したとき' "$task_tmp/stderr"
expect_link previous "$store/v1"
# 塞いだものを取り除いてからもう一度実行すると、新しい版で起動する。
rm -rf "$HONZIN_BUILD_DIR/current"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v3"
expect_link previous "$store/v1"
test -e "$HONZIN_TEST_ACTIVE"
# 次の試験のために、v1 から v2 へ更新した後の状態に戻す。
ln -sfn "$store/v2" "$HONZIN_BUILD_DIR/current"

# previous だけを元に戻せない場合も、起動しない。
HONZIN_TEST_AFTER_STOP="rm $HONZIN_BUILD_DIR/previous; mkdir -p $HONZIN_BUILD_DIR/previous/x" run_expecting 1
expect_log 'start honzin-build.service' 'is-active --quiet honzin.service' 'stop honzin.service'
grep -qF "could not put back $HONZIN_BUILD_DIR/previous (it should point to $store/v1)" "$task_tmp/stderr"
grep -q 'journalctl -u honzin.service' "$task_tmp/stderr"
expect_link current "$store/v2"
# 塞いだものを取り除いてからもう一度実行すると、元の版を previous に付けて新しい版で起動する。
rm -rf "$HONZIN_BUILD_DIR/previous"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v3"
expect_link previous "$store/v2"
test -e "$HONZIN_TEST_ACTIVE"
# 次の試験のために、v1 から v2 へ更新した後の状態に戻す。
ln -sfn "$store/v1" "$HONZIN_BUILD_DIR/previous"
ln -sfn "$store/v2" "$HONZIN_BUILD_DIR/current"
export HONZIN_TEST_CANDIDATE=$store/v2

# 戻す: previous と current を入れ替える。
bash "$script" --rollback
expect_log "${switch_log[@]}"
expect_link current "$store/v1"
expect_link previous "$store/v2"

# 戻した後の更新で、新しい版へ戻る。
bash "$script"
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"

# 切り替えの間に届いた INT・TERM・HUP は受け付けず、最後まで進む。
for signal in INT TERM HUP; do
  HONZIN_TEST_SIGNAL=$signal HONZIN_TEST_SIGNAL_AT='stop honzin.service' bash "$script" --rollback
  expect_log "${switch_log[@]}"
  expect_link current "$store/v1"
  expect_link previous "$store/v2"
  HONZIN_TEST_SIGNAL=$signal HONZIN_TEST_SIGNAL_AT='start honzin.service' bash "$script"
  expect_log 'start honzin-build.service' "${switch_log[@]}"
  expect_link current "$store/v2"
  expect_link previous "$store/v1"
  test -e "$HONZIN_TEST_ACTIVE"
done

# 写しは直近 5 回分だけ残す。
for _ in 1 2 3 4 5; do bash "$script" --rollback > /dev/null; done
: > "$HONZIN_TEST_LOG"
test "$(find "$HONZIN_BUILD_DIR/sqlite-backups" -mindepth 1 -maxdepth 1 -type d | wc -l)" -eq 5

# 新しい版の起動の失敗: 元の版へは自動で戻さず、戻し方を示して失敗で終わる。
HONZIN_TEST_START_EXIT=1 run_expecting 1 --rollback
grep -q 'docs/honzin-runbook.md' "$task_tmp/stderr"
if grep -q 'run: honzin-update --rollback' "$task_tmp/stderr"; then exit 1; fi
expect_log "${switch_log[@]}"
expect_link current "$store/v2"
export HONZIN_TEST_CANDIDATE=$store/v3
HONZIN_TEST_START_EXIT=1 run_expecting 1
grep -q 'run: honzin-update --rollback' "$task_tmp/stderr"
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v3"

# 戻す先が無い: 何も止めずに失敗で終わる。
rm "$HONZIN_BUILD_DIR/previous"
run_expecting 1 --rollback
test ! -s "$HONZIN_TEST_LOG"

# ストアの外を指すリンク: 止めずに失敗で終わる。
mkdir "$task_tmp/outside"
running=$(readlink "$HONZIN_BUILD_DIR/current")
export HONZIN_TEST_CANDIDATE=$task_tmp/outside
run_expecting 1
grep -q 'not a Nix store path' "$task_tmp/stderr"
expect_log 'start honzin-build.service'
expect_link current "$running"

# 知らない引数: 何もせずに失敗で終わる。
run_expecting 2 --unknown
test ! -s "$HONZIN_TEST_LOG"

reset_state() {
  rm -rf "$HONZIN_BUILD_DIR" "$HONZIN_DATA_DIR" "$HONZIN_TEST_ACTIVE"
  mkdir "$HONZIN_BUILD_DIR" "$HONZIN_DATA_DIR"
  printf 'v1 records' > "$HONZIN_DATA_DIR/honzin.sqlite"
  export HONZIN_TEST_CANDIDATE=$store/v1
  bash "$script" > /dev/null
}
restore_from_runbook() {
  [ -n "$runbook" ] || return 0
  runbook_section '記録の写しを戻す' > "$task_tmp/restore.sh"
  grep -q 'systemctl start honzin.service' "$task_tmp/restore.sh"
  bash "$task_tmp/restore.sh" > /dev/null
  expect_log 'stop honzin.service' 'start honzin.service'
  test "$(cat "$HONZIN_DATA_DIR/honzin.sqlite")" = 'v1 records'
}

# 更新で新しい版が記録を新しい形に変えてから起動に失敗し、続けて戻した場合: 止まっていた間の
# 写しには版を付けないので、手順書のコマンドは更新の前の写しを選ぶ。
reset_state
export HONZIN_TEST_CANDIDATE=$store/v2
HONZIN_TEST_START_EXIT=1 run_expecting 1
printf 'v2 records' > "$HONZIN_DATA_DIR/honzin.sqlite"
bash "$script" --rollback > /dev/null
: > "$HONZIN_TEST_LOG"
test "$(backup_labels)" = "$(printf '%s\n' none "$store/v1" none)"
restore_from_runbook

# 起動に失敗した版が後から起動したら (Restart=on-failure や手での起動)、その版を写しに付ける。
HONZIN_TEST_START_EXIT=1 run_expecting 1
systemctl start honzin.service
bash "$script" --rollback > /dev/null
: > "$HONZIN_TEST_LOG"
test "$(backup_labels | tail -n 1)" = "$store/v2"

# 更新 → 巻き戻しで起動に失敗 → 更新 → 巻き戻しの後も、手順書のコマンドは v1 が動いていたときの写しを選ぶ。
reset_state
export HONZIN_TEST_CANDIDATE=$store/v2
bash "$script" > /dev/null
printf 'v2 records' > "$HONZIN_DATA_DIR/honzin.sqlite"
HONZIN_TEST_START_EXIT=1 run_expecting 1 --rollback
bash "$script" > /dev/null
bash "$script" --rollback > /dev/null
: > "$HONZIN_TEST_LOG"
test "$(backup_labels)" = "$(printf '%s\n' none "$store/v1" "$store/v2" none "$store/v2")"
if [ -n "$runbook" ]; then
  # 手順書の「記録の写しを戻す」: コピーに失敗したら起動しない。
  runbook_section '記録の写しを戻す' > "$task_tmp/restore.sh"
  mkdir "$task_tmp/failing-cp"
  printf '#!%s\nexit 1\n' "$BASH" > "$task_tmp/failing-cp/cp"
  chmod +x "$task_tmp/failing-cp/cp"
  printf 'wal' > "$HONZIN_DATA_DIR/honzin.sqlite-wal"
  PATH="$task_tmp/failing-cp:$PATH" bash "$task_tmp/restore.sh" > /dev/null || true
  expect_log 'stop honzin.service'
  restore_from_runbook
  test ! -e "$HONZIN_DATA_DIR/honzin.sqlite-wal"
fi

# 空き容量が途中で尽きた場合を、リンクの一時の名前を作る ln を決まった回数の後から失敗させて作る。
real_ln=$(command -v ln)
mkdir "$task_tmp/full-disk"
printf '#!%s\nreal_ln=%q\n' "$BASH" "$real_ln" > "$task_tmp/full-disk/ln"
cat >> "$task_tmp/full-disk/ln" <<'STUB'
case "${!#}" in
  *.new)
    count=$(($(cat "$HONZIN_TEST_LN_COUNT" 2> /dev/null || echo 0) + 1))
    echo "$count" > "$HONZIN_TEST_LN_COUNT"
    if [ "$count" -gt "$HONZIN_TEST_LN_OK" ]; then
      echo "ln: No space left on device" >&2
      exit 1
    fi
    ;;
esac
exec "$real_ln" "$@"
STUB
chmod +x "$task_tmp/full-disk/ln"
run_on_full_disk() {
  rm -f "$task_tmp/ln-count"
  PATH="$task_tmp/full-disk:$PATH" HONZIN_TEST_LN_COUNT=$task_tmp/ln-count HONZIN_TEST_LN_OK=$1 run_expecting 1 "${@:2}"
}

# 初めての更新 (previous が無い) で、元へ戻す処理も失敗して止まったまま終わった後、
# 塞いだものを取り除いてもう一度実行すると、元の版を previous に付けて新しい版で起動する。
reset_state
: > "$HONZIN_TEST_LOG"
export HONZIN_TEST_CANDIDATE=$store/v2
HONZIN_TEST_AFTER_STOP="mkdir -p $HONZIN_BUILD_DIR/previous/x" run_expecting 1
expect_log 'start honzin-build.service' 'is-active --quiet honzin.service' 'stop honzin.service'
grep -qF "could not put back $HONZIN_BUILD_DIR/previous (it should point to nothing)" "$task_tmp/stderr"
expect_link current "$store/v1"
test ! -e "$HONZIN_TEST_ACTIVE"
rm -rf "$HONZIN_BUILD_DIR/previous"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v2"
expect_link previous "$store/v1"
test -e "$HONZIN_TEST_ACTIVE"

# 初めての更新で空き容量が尽きても、previous を消せば元の版で動かし直せるので止まったままにならない。
reset_state
: > "$HONZIN_TEST_LOG"
export HONZIN_TEST_CANDIDATE=$store/v2
run_on_full_disk 1
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link current "$store/v1"
test ! -e "$HONZIN_BUILD_DIR/previous"
test -e "$HONZIN_TEST_ACTIVE"

# previous がある更新で空き容量が尽き、previous を戻せずに止まったまま (previous も current も元の版)
# 終わった後、空きを作ってもう一度実行すると、元の版を previous に付けて新しい版で起動する。
bash "$script" > /dev/null
: > "$HONZIN_TEST_LOG"
export HONZIN_TEST_CANDIDATE=$store/v3
run_on_full_disk 1
expect_log 'start honzin-build.service' 'is-active --quiet honzin.service' 'stop honzin.service'
grep -qF "could not put back $HONZIN_BUILD_DIR/previous (it should point to $store/v1)" "$task_tmp/stderr"
expect_link previous "$store/v2"
expect_link current "$store/v2"
test ! -e "$HONZIN_TEST_ACTIVE"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link previous "$store/v2"
expect_link current "$store/v3"
test -e "$HONZIN_TEST_ACTIVE"

# 巻き戻しの途中で同じく止まったままになると、previous も current も今の版を指し、前の版
# (v2) へのリンクは失われる。もう一度 honzin-update を実行すると、master の版 (v3) で起動する。
run_on_full_disk 1 --rollback
expect_log 'is-active --quiet honzin.service' 'stop honzin.service'
grep -qF "could not put back $HONZIN_BUILD_DIR/previous (it should point to $store/v2)" "$task_tmp/stderr"
expect_link previous "$store/v3"
expect_link current "$store/v3"
test ! -e "$HONZIN_TEST_ACTIVE"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' 'start honzin.service'
expect_link previous "$store/v3"
expect_link current "$store/v3"
test -e "$HONZIN_TEST_ACTIVE"
# master がより新しい版を作る場合は、その版で起動する。
export HONZIN_TEST_CANDIDATE=$store/v4
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link previous "$store/v3"
expect_link current "$store/v4"
test -e "$HONZIN_TEST_ACTIVE"

# 元へ戻したリンクで元の版を起動し直せずに止まったまま終わった後も、もう一度実行すると master の版で起動する。
export HONZIN_TEST_CANDIDATE=$store/v1
HONZIN_TEST_START_EXIT=1 HONZIN_TEST_AFTER_STOP="mkdir -p $HONZIN_BUILD_DIR/current.new/x" run_expecting 1
expect_log 'start honzin-build.service' "${switch_log[@]}"
grep -q 'the original version did not start again' "$task_tmp/stderr"
expect_link previous "$store/v3"
expect_link current "$store/v4"
test ! -e "$HONZIN_TEST_ACTIVE"
rm -rf "$HONZIN_BUILD_DIR/current.new"
bash "$script" > /dev/null
expect_log 'start honzin-build.service' "${switch_log[@]}"
expect_link previous "$store/v4"
expect_link current "$store/v1"
test -e "$HONZIN_TEST_ACTIVE"

echo 'honzin-update: switches versions without Nix while ignoring Ctrl-C; records copies carry the version that was running; failures before the start go back only when both links are back; running honzin-update again after a stop starts the master version'
