#!/usr/bin/env bash

set -eEuo pipefail
umask 077

die() {
  printf 'dns-osaka-1-install: %s\n' "$*" >&2
  exit 1
}

find_repo_root() {
  local current=$PWD
  while [ "$current" != / ]; do
    if [ -f "$current/flake.nix" ]; then
      printf '%s\n' "$current"
      return
    fi
    current=$(dirname "$current")
  done
  die 'flake.nix が見つからない。リポジトリ内で実行すること'
}

select_tmpfs_root() {
  local candidate filesystem_type
  for candidate in "${XDG_RUNTIME_DIR:-}" /dev/shm; do
    [ -n "$candidate" ] || continue
    [ -d "$candidate" ] && [ -w "$candidate" ] || continue
    filesystem_type=$(findmnt -n -o FSTYPE -T "$candidate" 2>/dev/null || true)
    if [ "$filesystem_type" = tmpfs ]; then
      printf '%s\n' "$candidate"
      return
    fi
  done
  die '書き込み可能な tmpfs が見つからない'
}

cleanup() {
  local status=$?
  set +e
  if [ -n "${tmpdir:-}" ] && [ -d "$tmpdir" ]; then
    rm -rf -- "$tmpdir"
  fi
  trap - EXIT
  exit "$status"
}

[ "$#" -eq 0 ] || die 'このホスト専用ラッパーに引数は指定しないこと'

[ -n "${NIXOS_ANYWHERE_BIN:-}" ] || die 'NIXOS_ANYWHERE_BIN が無い'
[ -x "$NIXOS_ANYWHERE_BIN" ] || die 'nixos-anywhere を実行できない'

repo_root=$(find_repo_root)
cd "$repo_root"
target_ip=129.225.177.221
known_hosts=${SSH_KNOWN_HOSTS_FILE:-$HOME/.ssh/known_hosts}

# NixOS の sshd は Ed25519 単独では署名しないため、Ubuntu から引き継ぐ RSA ホスト鍵を登録します。
ensure_host_key() {
  local known_keys='' entry host key_type key_data
  if [ -f "$known_hosts" ]; then
    known_keys=$(ssh-keygen -F "$target_ip" -f "$known_hosts") || \
      [ "$?" -eq 1 ] || die "ホスト鍵を検索できない。$known_hosts を確認すること"
  fi
  if [ -n "$known_keys" ]; then
    awk '$2 == "ssh-rsa" { found = 1 } END { exit !found }' <<<"$known_keys" && return 0
    entry=$(ssh -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$known_hosts" "ubuntu@$target_ip" \
      'cat /etc/ssh/ssh_host_rsa_key.pub') || die 'RSA ホスト公開鍵を取得できない。登録済みのホスト鍵と SSH 接続を確認すること'
    entry="$target_ip $entry"
  else
    [ -f "$HOME/.ssh/id_rsa.pub" ] || die "公開鍵が無い: $HOME/.ssh/id_rsa.pub"
    ssh -o UserKnownHostsFile=/dev/null -o StrictHostKeyChecking=no "ubuntu@$target_ip" \
      'cat ~/.ssh/authorized_keys' | ssh-keygen -lf /dev/stdin | \
      grep -qF "$(ssh-keygen -lf "$HOME/.ssh/id_rsa.pub" | awk '{print $2}')" || \
      die '対象ホストの authorized_keys に自分の公開鍵を確認できない。~/.ssh/id_rsa が instance 作成時に登録した鍵と同じマシンで実行しているか確認すること。鍵が正しいのに失敗する場合は経路が本物のサーバーに繋がっていない可能性があるため続行しないこと'
    entry=$(ssh-keyscan -t rsa "$target_ip") || die 'RSA ホスト公開鍵を取得できない。SSH 接続を確認すること'
  fi
  read -r host key_type key_data _ <<<"$entry"
  [ "$host" = "$target_ip" ] && [ "$key_type" = ssh-rsa ] && [ -n "$key_data" ] || \
    die '対象ホストの RSA ホスト公開鍵が空または不正。サーバーの公開鍵を確認すること'
  printf '%s %s %s\n' "$host" "$key_type" "$key_data" >>"$known_hosts"
}

nixos_anywhere_arguments=(
  --flake .#dns-osaka-1
  --target-host "ubuntu@$target_ip"
  --ssh-option "UserKnownHostsFile=$known_hosts"
  --ssh-option StrictHostKeyChecking=yes
)

bootstrap=secrets/dns-osaka-1/bootstrap.yaml
runtime=secrets/dns-osaka-1/runtime.yaml
management_key=${SOPS_AGE_KEY_FILE:-secrets/management-age-key.txt}

git ls-files --error-unmatch -- "$bootstrap" "$runtime" >/dev/null 2>&1 || \
  die 'dns-osaka-1 の暗号文がGitで追跡されていない'
[ -f "$management_key" ] || die '管理用age鍵が読めない'

tmpdir=$(mktemp -d "$(select_tmpfs_root)/dns-osaka-1-install.XXXXXXXX")
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

host_age_key="$tmpdir/dns-osaka-1-age-key.txt"
HOME="$tmpdir" XDG_CONFIG_HOME="$tmpdir/config" SOPS_AGE_KEY_FILE="$management_key" \
  sops --decrypt --output-type json "$bootstrap" | \
  jq -jer '."dns-osaka-1-age-key"' >"$host_age_key" || \
  die 'bootstrap.yamlからホストage鍵を取得できない'
chmod 600 "$host_age_key"
age-keygen -y "$host_age_key" >/dev/null 2>&1 || die 'ホストage鍵が不正'

HOME="$tmpdir" XDG_CONFIG_HOME="$tmpdir/config" SOPS_AGE_KEY_FILE="$host_age_key" \
  sops --decrypt --output-type json "$runtime" | \
  jq -e '
    type == "object" and
    (keys == ["freshrss-api-password", "freshrss-api-url", "freshrss-api-username", "tailscale-oauth-secret"]) and
    (."tailscale-oauth-secret" | type == "string" and startswith("tskey-client-") and length > 20) and
    (."freshrss-api-url" | type == "string" and test("^https?://") and length > 10) and
    (."freshrss-api-username" | type == "string" and length > 0) and
    (."freshrss-api-password" | type == "string" and length > 0)
  ' >/dev/null || die 'runtime.yamlの値が未設定または不正'

extra_files="$tmpdir/extra-files"
install -d -m 700 "$extra_files/var/lib/sops-nix"
install -m 600 "$host_age_key" "$extra_files/var/lib/sops-nix/dns-osaka-1-age-key.txt"

ensure_host_key

"$NIXOS_ANYWHERE_BIN" \
  "${nixos_anywhere_arguments[@]}" \
  --extra-files "$extra_files" \
  --copy-host-keys \
  --phases kexec,disko,install,reboot
