#!/usr/bin/env bash

set -eEuo pipefail
umask 077

repo_root=""
tmpdir=""
bootstrap_tmp=""
runtime_tmp=""
bootstrap_backup=""
runtime_backup=""
update_started=0
update_committed=0
primary_credential_min_chars=15
primary_credential_max_chars=128
management_age_key_file=""
ssh_private_key=""
gpg_signing_key=""
management_age_recipient=""
jupiter_age_recipient=""
installation_started=0
installation_committed=0
staged_sops_config=""
staged_bootstrap=""
staged_runtime=""

die() {
  printf 'jupiter-secrets: %s\n' "$*" >&2
  exit 1
}

find_repo_root() {
  local current=$PWD

  while [ "$current" != / ]; do
    if [ -f "$current/flake.nix" ]; then
      printf '%s\n' "$current"
      return 0
    fi
    current=$(dirname "$current")
  done

  die 'flake.nix が見つからない。リポジトリ内で実行すること'
}

acquire_repo_lock() {
  mkdir -p "$repo_root/secrets/jupiter"
  exec 9>"$repo_root/secrets/jupiter/.jupiter-secrets.lock" || die 'jupiter-secrets lock を作成できない'
  flock -n 9 || die '別の jupiter-secrets が実行中'
}

resolve_management_age_key_file() {
  management_age_key_file="${SOPS_AGE_KEY_FILE:-$repo_root/secrets/management-age-key.txt}"
}

select_tmpfs_root() {
  local candidate filesystem_type

  for candidate in "${XDG_RUNTIME_DIR:-}" /dev/shm; do
    [ -n "$candidate" ] || continue
    [ -d "$candidate" ] && [ -w "$candidate" ] || continue
    filesystem_type=$(findmnt -n -o FSTYPE -T "$candidate" 2>/dev/null || true)
    if [ "$filesystem_type" = tmpfs ]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done

  die '書き込み可能な tmpfs (XDG_RUNTIME_DIR または /dev/shm) が見つからない'
}

require_source_keys() {
  ssh_private_key="$HOME/.ssh/id_rsa"
  [ -f "$ssh_private_key" ] || die "SSH 秘密鍵が無い: $ssh_private_key"
  ssh-keygen -y -f "$ssh_private_key" >/dev/null 2>&1 || die 'SSH 秘密鍵を読み取れない'

  gpg_signing_key=$(git config --global --get user.signingkey 2>/dev/null || true)
  [ -n "$gpg_signing_key" ] || die 'git の user.signingkey が設定されていない'
  gpg --batch --armor --export-secret-keys "$gpg_signing_key" >"$tmpdir/gpg-secret-key.asc"
  [ -s "$tmpdir/gpg-secret-key.asc" ] || die '設定された GPG 署名秘密鍵が見つからない'
}

read_confirmed_secret() {
  local label=$1 destination=$2 first second

  printf '%s: ' "$label" >&2
  IFS= read -r -s first || die "$label の入力を読み取れない"
  printf '\n%s（確認）: ' "$label" >&2
  IFS= read -r -s second || die "$label の確認入力を読み取れない"
  printf '\n' >&2

  [ -n "$first" ] || die "$label は空にできない"
  [ "$first" = "$second" ] || die "$label が一致しない"
  printf '%s' "$first" >"$destination"
}

validate_primary_credential_file() {
  local label=$1 file=$2 contains_control length

  length=$(jq -Rs 'length' "$file")
  if [ "$length" -lt "$primary_credential_min_chars" ] || \
    [ "$length" -gt "$primary_credential_max_chars" ]; then
    die "$label は${primary_credential_min_chars}文字以上${primary_credential_max_chars}文字以下にすること"
  fi
  contains_control=$(jq -Rs 'test("\\p{Cc}")' "$file")
  [ "$contains_control" = false ] || die "$label に制御文字は使えない"
}

read_optional_confirmed_secret() {
  local label=$1 current_json=$2 key=$3 destination=$4 first second

  printf '%s（空Enterで現在値を維持）: ' "$label" >&2
  IFS= read -r -s first || die "$label の入力を読み取れない"
  printf '\n' >&2
  if [ -z "$first" ]; then
    jq -e --arg key "$key" '.[$key] | type == "string" and length > 0' "$current_json" >/dev/null || \
      die "$label は未登録のため空にできない"
    return 1
  fi

  printf '%s（確認）: ' "$label" >&2
  IFS= read -r -s second || die "$label の確認入力を読み取れない"
  printf '\n' >&2
  [ "$first" = "$second" ] || die "$label が一致しない"
  printf '%s' "$first" >"$destination"
}

validate_tailscale_oauth_client_secret() {
  local secret_file=$1 secret

  secret=$(<"$secret_file")
  case "$secret" in
    tskey-client-?*) ;;
    *) die 'Tailscale OAuth client secret は tskey-client- で始まる値を指定すること' ;;
  esac
}

generate_age_keys() {
  local management_dir

  management_dir=$(dirname "$management_age_key_file")
  mkdir -p "$management_dir"
  chmod 700 "$management_dir"
  if [ ! -e "$management_age_key_file" ]; then
    age-keygen -o "$management_age_key_file" >/dev/null 2>&1
  fi
  chmod 600 "$management_age_key_file"
  management_age_recipient=$(age-keygen -y "$management_age_key_file")

  age-keygen -o "$tmpdir/jupiter-age-key.txt" >/dev/null 2>&1
  chmod 600 "$tmpdir/jupiter-age-key.txt"
  jupiter_age_recipient=$(age-keygen -y "$tmpdir/jupiter-age-key.txt")
}

write_plaintext_json() {
  jq -n \
    --rawfile luks_passphrase "$tmpdir/luks-passphrase" \
    --rawfile login_password "$tmpdir/login-password" \
    --rawfile ssh_private_key "$ssh_private_key" \
    --rawfile gpg_secret_key "$tmpdir/gpg-secret-key.asc" \
    --rawfile jupiter_age_key "$tmpdir/jupiter-age-key.txt" \
    '{
      "luks-passphrase": $luks_passphrase,
      "login-password": $login_password,
      "ssh-private-key": $ssh_private_key,
      "gpg-secret-key": $gpg_secret_key,
      "jupiter-age-key": $jupiter_age_key
    }' >"$tmpdir/bootstrap.json"

  jq -n \
    --rawfile smb_password "$tmpdir/smb-password" \
    --rawfile smb_jupiter_password "$tmpdir/smb-jupiter-password" \
    --rawfile tailscale_oauth_secret "$tmpdir/tailscale-oauth-secret" \
    '{
      "smb-mars-shishi": ("username=shishi\npassword=" + $smb_password),
      "smb-jupiter-shishi": ("username=shishi\npassword=" + $smb_jupiter_password),
      "tailscale-oauth-secret": $tailscale_oauth_secret
    }' >"$tmpdir/runtime.json"
}

encrypt_outputs() {
  # path_regex は .sops.yaml と同じディレクトリからの相対パスに一致させる
  # (secrets/dns-osaka-1/.sops.yaml と同じ形)
  printf "creation_rules:\n  - path_regex: '(^|/)bootstrap\\\\.yaml\$'\n    age: %s\n  - path_regex: '(^|/)runtime\\\\.yaml\$'\n    age: %s\n" \
    "$management_age_recipient" "$jupiter_age_recipient" >"$tmpdir/.sops.yaml"

  sops --encrypt --age "$management_age_recipient" --input-type json --output-type yaml \
    "$tmpdir/bootstrap.json" >"$tmpdir/bootstrap.yaml"
  sops --encrypt --age "$jupiter_age_recipient" --input-type json --output-type yaml \
    "$tmpdir/runtime.json" >"$tmpdir/runtime.yaml"

  SOPS_AGE_KEY_FILE="$management_age_key_file" sops --decrypt "$tmpdir/bootstrap.yaml" >"$tmpdir/bootstrap.verify"
  SOPS_AGE_KEY_FILE="$tmpdir/jupiter-age-key.txt" sops --decrypt "$tmpdir/runtime.yaml" >"$tmpdir/runtime.verify"

  mkdir -p "$repo_root/secrets/jupiter"
  staged_sops_config=$(mktemp "$repo_root/secrets/jupiter/.jupiter-secrets-sops.XXXXXXXX")
  staged_bootstrap=$(mktemp "$repo_root/secrets/jupiter/.jupiter-secrets-bootstrap.XXXXXXXX")
  staged_runtime=$(mktemp "$repo_root/secrets/jupiter/.jupiter-secrets-runtime.XXXXXXXX")
  cp "$tmpdir/.sops.yaml" "$staged_sops_config"
  cp "$tmpdir/bootstrap.yaml" "$staged_bootstrap"
  cp "$tmpdir/runtime.yaml" "$staged_runtime"

  installation_started=1
  ln -T "$staged_sops_config" "$repo_root/secrets/jupiter/.sops.yaml"
  ln -T "$staged_bootstrap" "$repo_root/secrets/jupiter/bootstrap.yaml"
  ln -T "$staged_runtime" "$repo_root/secrets/jupiter/runtime.yaml"
  installation_committed=1
}

update_existing_secrets() {
  local bootstrap_changed=0 jupiter_age_key="$tmpdir/jupiter-age-key.txt" runtime_changed=0
  local tunnel origin key

  [ -f "$management_age_key_file" ] || die 'management age key が読めない'
  SOPS_AGE_KEY_FILE="$management_age_key_file" \
    sops --decrypt --output-type json secrets/jupiter/bootstrap.yaml >"$tmpdir/bootstrap-current.json"
  jq -e '
    type == "object" and
    (keys == ["gpg-secret-key", "jupiter-age-key", "login-password", "luks-passphrase", "ssh-private-key"]) and
    all(.[]; type == "string" and length > 0)
  ' "$tmpdir/bootstrap-current.json" >/dev/null || die 'bootstrap.yaml の形式が不正'
  jq -ejr '."jupiter-age-key"' "$tmpdir/bootstrap-current.json" >"$jupiter_age_key"
  chmod 600 "$jupiter_age_key"
  age-keygen -y "$jupiter_age_key" >/dev/null 2>&1 || die 'Jupiter age key が無効'

  SOPS_AGE_KEY_FILE="$jupiter_age_key" \
    sops --decrypt --output-type json secrets/jupiter/runtime.yaml >"$tmpdir/runtime-current.json"
  jq -e '
    type == "object" and
    ((has("openai-mcp-api-key") | not) and (has("openai-mcp-slate-config") | not) or
     (."openai-mcp-api-key" | type == "string" and length > 0) and
     (."openai-mcp-slate-config" | type == "string" and length > 0)) and
    ((has("openai-mcp-secondary-api-key") | not) and (has("openai-mcp-secondary-config") | not) or
     (."openai-mcp-secondary-api-key" | type == "string" and length > 0) and
     (."openai-mcp-secondary-config" | type == "string" and length > 0)) and
    ((del(."openai-mcp-api-key", ."openai-mcp-slate-config", ."openai-mcp-secondary-api-key", ."openai-mcp-secondary-config") | keys) as $keys |
     (["smb-mars-shishi"] - $keys | length == 0) and
     ($keys - ["smb-jupiter-shishi", "smb-mars-shishi", "tailscale-oauth-secret"] | length == 0)) and
    (."smb-mars-shishi" | type == "string" and startswith("username=shishi\npassword=") and
      length > ("username=shishi\npassword=" | length)) and
    ((has("smb-jupiter-shishi") | not) or
     (."smb-jupiter-shishi" | type == "string" and startswith("username=shishi\npassword=") and
       length > ("username=shishi\npassword=" | length))) and
    ((has("tailscale-oauth-secret") | not) or
     (."tailscale-oauth-secret" | type == "string" and startswith("tskey-client-") and
       length > ("tskey-client-" | length)))
  ' "$tmpdir/runtime-current.json" >/dev/null || die 'runtime.yaml の形式が不正'

  if read_optional_confirmed_secret \
    'LUKS パスフレーズ' "$tmpdir/bootstrap-current.json" 'luks-passphrase' "$tmpdir/luks-passphrase"; then
    validate_primary_credential_file 'LUKS パスフレーズ' "$tmpdir/luks-passphrase"
    bootstrap_changed=1
  fi
  if read_optional_confirmed_secret \
    'ログインパスワード' "$tmpdir/bootstrap-current.json" 'login-password' "$tmpdir/login-password"; then
    validate_primary_credential_file 'ログインパスワード' "$tmpdir/login-password"
    bootstrap_changed=1
  fi
  if read_optional_confirmed_secret \
    'SMB パスワード（mars 接続用）' "$tmpdir/runtime-current.json" 'smb-mars-shishi' "$tmpdir/smb-password"; then
    printf 'username=shishi\npassword=' >"$tmpdir/smb-credential"
    cat "$tmpdir/smb-password" >>"$tmpdir/smb-credential"
    runtime_changed=1
  fi
  if read_optional_confirmed_secret \
    'SMB パスワード（Jupiter 公開用）' "$tmpdir/runtime-current.json" 'smb-jupiter-shishi' "$tmpdir/smb-jupiter-password"; then
    printf 'username=shishi\npassword=' >"$tmpdir/smb-jupiter-credential"
    cat "$tmpdir/smb-jupiter-password" >>"$tmpdir/smb-jupiter-credential"
    runtime_changed=1
  fi
  if read_optional_confirmed_secret \
    'Tailscale OAuth client secret' \
    "$tmpdir/runtime-current.json" \
    'tailscale-oauth-secret' \
    "$tmpdir/tailscale-oauth-secret"; then
    validate_tailscale_oauth_client_secret "$tmpdir/tailscale-oauth-secret"
    runtime_changed=1
  fi

  printf 'Slate の tunnel_id（空Enterで接続設定を維持、未登録ならスキップ）: ' >&2
  IFS= read -r tunnel || die 'tunnel_id の入力を読み取れない'
  if [ -n "$tunnel" ]; then
    [[ $tunnel =~ ^tunnel_[a-z0-9]{32}$ ]] || die 'tunnel_id の形式が不正'
    printf 'Slate Main の HTTPS Origin: ' >&2
    IFS= read -r origin || die 'Main Origin の入力を読み取れない'
    origin=${origin%/}
    [[ $origin =~ ^https://[a-zA-Z0-9.-]+\.ts\.net(:[0-9]+)?$ ]] || die 'https://…ts.net の Main Origin を指定すること'
    read_confirmed_secret '実行用 API キー' "$tmpdir/openai-mcp-api-key"
    jq -n --arg tunnel "$tunnel" --arg url "$origin/mcp" '{
      config_version:1,
      control_plane:{base_url:"https://api.openai.com",tunnel_id:$tunnel},
      mcp:{server_urls:[{channel:"main",url:$url}]},
      health:{listen_addr:"127.0.0.1:18080"},
      admin_ui:{open_browser:false},log:{level:"info",format:"json"}
    }' >"$tmpdir/openai-mcp-slate-config"
    runtime_changed=1
  fi

  printf 'Slate 追加トンネルの tunnel_id（空Enterで維持、未登録ならスキップ）: ' >&2
  IFS= read -r tunnel || die '追加 tunnel_id の入力を読み取れない'
  if [ -n "$tunnel" ]; then
    [[ $tunnel =~ ^tunnel_[a-z0-9]{32}$ ]] || die '追加 tunnel_id の形式が不正'
    if [ -f "$tmpdir/openai-mcp-slate-config" ]; then
      cp "$tmpdir/openai-mcp-slate-config" "$tmpdir/slate-source-config.json"
    else
      jq -er '."openai-mcp-slate-config" // empty' "$tmpdir/runtime-current.json" >"$tmpdir/slate-source-config.json" || \
        die '先に既存 Slate トンネルを登録すること'
    fi
    read_confirmed_secret '追加トンネルの実行用 API キー' "$tmpdir/openai-mcp-secondary-api-key"
    jq -e --arg tunnel "$tunnel" '
      .mcp.server_urls as $urls |
      if ($urls | type == "array" and length > 0) then {
        config_version:1,
        control_plane:{base_url:"https://api.openai.com",tunnel_id:$tunnel},
        mcp:{server_urls:$urls},
        health:{listen_addr:"127.0.0.1:18081"},
        admin_ui:{open_browser:false},log:{level:"info",format:"json"}
      } else error("Slate server_urls is missing") end
    ' "$tmpdir/slate-source-config.json" >"$tmpdir/openai-mcp-secondary-config" || die '既存 Slate 接続設定の形式が不正'
    runtime_changed=1
  elif [ -f "$tmpdir/openai-mcp-slate-config" ] && \
    jq -e 'has("openai-mcp-secondary-config")' "$tmpdir/runtime-current.json" >/dev/null; then
    jq -e --slurpfile primary "$tmpdir/openai-mcp-slate-config" '
      ."openai-mcp-secondary-config" | fromjson | .mcp.server_urls = $primary[0].mcp.server_urls
    ' "$tmpdir/runtime-current.json" >"$tmpdir/openai-mcp-secondary-config" || die '追加トンネル接続設定の形式が不正'
  fi

  if [ "$bootstrap_changed" -eq 0 ] && [ "$runtime_changed" -eq 0 ]; then
    printf 'jupiter-secrets: 既存の secret を維持した\n'
    return
  fi

  if [ "$bootstrap_changed" -eq 1 ]; then
    bootstrap_tmp=$(mktemp "secrets/jupiter/bootstrap.tmp.XXXXXXXX.yaml")
    cp --preserve=mode -- secrets/jupiter/bootstrap.yaml "$bootstrap_tmp"
    if [ -f "$tmpdir/luks-passphrase" ]; then
      jq -Rs . <"$tmpdir/luks-passphrase" | \
        SOPS_AGE_KEY_FILE="$management_age_key_file" \
        sops set --value-stdin "$bootstrap_tmp" '["luks-passphrase"]'
    fi
    if [ -f "$tmpdir/login-password" ]; then
      jq -Rs . <"$tmpdir/login-password" | \
        SOPS_AGE_KEY_FILE="$management_age_key_file" \
        sops set --value-stdin "$bootstrap_tmp" '["login-password"]'
    fi
  fi

  if [ "$runtime_changed" -eq 1 ]; then
    runtime_tmp=$(mktemp "secrets/jupiter/runtime.tmp.XXXXXXXX.yaml")
    cp --preserve=mode -- secrets/jupiter/runtime.yaml "$runtime_tmp"
    for key in openai-mcp-api-key openai-mcp-slate-config openai-mcp-secondary-api-key openai-mcp-secondary-config; do
      if [ -f "$tmpdir/$key" ]; then
        jq -Rs . <"$tmpdir/$key" | SOPS_AGE_KEY_FILE="$jupiter_age_key" \
          sops set --value-stdin "$runtime_tmp" "[\"$key\"]"
      fi
    done
    if [ -f "$tmpdir/smb-credential" ]; then
      jq -Rs . <"$tmpdir/smb-credential" | \
        SOPS_AGE_KEY_FILE="$jupiter_age_key" \
        sops set --value-stdin "$runtime_tmp" '["smb-mars-shishi"]'
    fi
    if [ -f "$tmpdir/smb-jupiter-credential" ]; then
      jq -Rs . <"$tmpdir/smb-jupiter-credential" | \
        SOPS_AGE_KEY_FILE="$jupiter_age_key" \
        sops set --value-stdin "$runtime_tmp" '["smb-jupiter-shishi"]'
    fi
    if [ -f "$tmpdir/tailscale-oauth-secret" ]; then
      jq -Rs . <"$tmpdir/tailscale-oauth-secret" | \
        SOPS_AGE_KEY_FILE="$jupiter_age_key" \
        sops set --value-stdin "$runtime_tmp" '["tailscale-oauth-secret"]'
    fi
  fi

  if [ "$bootstrap_changed" -eq 1 ]; then
    SOPS_AGE_KEY_FILE="$management_age_key_file" \
      sops --decrypt --output-type json "$bootstrap_tmp" >"$tmpdir/bootstrap-updated.json"
    jq -e '
      type == "object" and
      (keys == ["gpg-secret-key", "jupiter-age-key", "login-password", "luks-passphrase", "ssh-private-key"]) and
      all(.[]; type == "string" and length > 0)
    ' "$tmpdir/bootstrap-updated.json" >/dev/null || die '更新後の bootstrap.yaml の形式が不正'
    jq -S '{
      "gpg-secret-key": ."gpg-secret-key",
      "jupiter-age-key": ."jupiter-age-key",
      "ssh-private-key": ."ssh-private-key"
    }' "$tmpdir/bootstrap-current.json" >"$tmpdir/bootstrap-immutable-current.json"
    jq -S '{
      "gpg-secret-key": ."gpg-secret-key",
      "jupiter-age-key": ."jupiter-age-key",
      "ssh-private-key": ."ssh-private-key"
    }' "$tmpdir/bootstrap-updated.json" >"$tmpdir/bootstrap-immutable-updated.json"
    cmp -s "$tmpdir/bootstrap-immutable-current.json" "$tmpdir/bootstrap-immutable-updated.json" || \
      die 'SSH、GPG、Jupiter age key のいずれかが変更された'
  fi

  if [ "$runtime_changed" -eq 1 ]; then
    SOPS_AGE_KEY_FILE="$jupiter_age_key" \
      sops --decrypt --output-type json "$runtime_tmp" >"$tmpdir/runtime-updated.json"
    jq -e '
      type == "object" and
    ((has("openai-mcp-api-key") | not) and (has("openai-mcp-slate-config") | not) or
       (."openai-mcp-api-key" | type == "string" and length > 0) and
       (."openai-mcp-slate-config" | type == "string" and length > 0)) and
    ((has("openai-mcp-secondary-api-key") | not) and (has("openai-mcp-secondary-config") | not) or
     (."openai-mcp-secondary-api-key" | type == "string" and length > 0) and
     (."openai-mcp-secondary-config" | type == "string" and length > 0)) and
      ((del(."openai-mcp-api-key", ."openai-mcp-slate-config", ."openai-mcp-secondary-api-key", ."openai-mcp-secondary-config") | keys) == ["smb-jupiter-shishi", "smb-mars-shishi", "tailscale-oauth-secret"]) and
      (."smb-mars-shishi" | type == "string" and startswith("username=shishi\npassword=") and
        length > ("username=shishi\npassword=" | length)) and
      (."smb-jupiter-shishi" | type == "string" and startswith("username=shishi\npassword=") and
        length > ("username=shishi\npassword=" | length)) and
      (."tailscale-oauth-secret" | type == "string" and startswith("tskey-client-") and
        length > ("tskey-client-" | length))
    ' "$tmpdir/runtime-updated.json" >/dev/null || die '更新後の runtime.yaml の形式が不正'
    jq -e '
      if has("openai-mcp-slate-config") and has("openai-mcp-secondary-config") then
        (."openai-mcp-slate-config" | fromjson | .control_plane.tunnel_id) !=
        (."openai-mcp-secondary-config" | fromjson | .control_plane.tunnel_id)
      else true end
    ' "$tmpdir/runtime-updated.json" >/dev/null || die '既存と追加の tunnel_id は別の値にすること'
  fi

  if [ "$bootstrap_changed" -eq 1 ]; then
    bootstrap_backup=$(mktemp "secrets/jupiter/bootstrap.rollback.XXXXXXXX.yaml")
    cp --preserve=mode -- secrets/jupiter/bootstrap.yaml "$bootstrap_backup"
  fi
  if [ "$runtime_changed" -eq 1 ]; then
    runtime_backup=$(mktemp "secrets/jupiter/runtime.rollback.XXXXXXXX.yaml")
    cp --preserve=mode -- secrets/jupiter/runtime.yaml "$runtime_backup"
  fi

  update_started=1
  if [ "$bootstrap_changed" -eq 1 ]; then
    mv -f -- "$bootstrap_tmp" secrets/jupiter/bootstrap.yaml
    bootstrap_tmp=""
  fi
  if [ "$runtime_changed" -eq 1 ]; then
    mv -f -- "$runtime_tmp" secrets/jupiter/runtime.yaml
    runtime_tmp=""
  fi
  update_committed=1
  remove_update_backups
  printf 'jupiter-secrets: secret を更新した\n'
}

rollback_published_output() {
  local staged=$1 final=$2

  if [ -n "$staged" ] && [ -e "$staged" ] && { [ -e "$final" ] || [ -L "$final" ]; } && [ "$final" -ef "$staged" ]; then
    rm -f -- "$final"
  fi
}

remove_staged_outputs() {
  local staged

  for staged in "$staged_sops_config" "$staged_bootstrap" "$staged_runtime"; do
    [ -z "$staged" ] || rm -f -- "$staged"
  done
}

restore_update_backups() {
  if [ -n "$bootstrap_backup" ] && [ -e "$bootstrap_backup" ]; then
    mv -f -- "$bootstrap_backup" secrets/jupiter/bootstrap.yaml
    bootstrap_backup=""
  fi
  if [ -n "$runtime_backup" ] && [ -e "$runtime_backup" ]; then
    mv -f -- "$runtime_backup" secrets/jupiter/runtime.yaml
    runtime_backup=""
  fi
}

remove_update_backups() {
  [ -z "$bootstrap_backup" ] || rm -f -- "$bootstrap_backup"
  [ -z "$runtime_backup" ] || rm -f -- "$runtime_backup"
  bootstrap_backup=""
  runtime_backup=""
}

cleanup() {
  # set -e のまま入ると途中の失敗で残りの掃除(平文 tmpdir の削除を含む)が
  # スキップされるため、rollback と削除は最後まで実行する
  set +e
  if [ "$installation_started" -eq 1 ] && [ "$installation_committed" -eq 0 ]; then
    rollback_published_output "$staged_sops_config" "$repo_root/secrets/jupiter/.sops.yaml"
    rollback_published_output "$staged_bootstrap" "$repo_root/secrets/jupiter/bootstrap.yaml"
    rollback_published_output "$staged_runtime" "$repo_root/secrets/jupiter/runtime.yaml"
  fi
  if [ "$update_started" -eq 1 ] && [ "$update_committed" -eq 0 ]; then
    restore_update_backups
  fi
  remove_update_backups
  remove_staged_outputs
  if [ -n "${tmpdir:-}" ] && [ -d "$tmpdir" ]; then
    rm -rf -- "$tmpdir"
  fi
  if [ -n "${bootstrap_tmp:-}" ] && [ -f "$bootstrap_tmp" ]; then
    rm -f -- "$bootstrap_tmp"
  fi
  if [ -n "${runtime_tmp:-}" ] && [ -f "$runtime_tmp" ]; then
    rm -f -- "$runtime_tmp"
  fi
}

trap cleanup EXIT
trap 'cleanup; exit 1' HUP INT TERM

[ "$#" -eq 0 ] || die 'jupiter-secrets に引数は不要'

repo_root=$(find_repo_root)
cd "$repo_root"
acquire_repo_lock
resolve_management_age_key_file

existing_outputs=0
for output in secrets/jupiter/.sops.yaml secrets/jupiter/bootstrap.yaml secrets/jupiter/runtime.yaml; do
  if [ -e "$output" ] || [ -L "$output" ]; then
    existing_outputs=$((existing_outputs + 1))
  fi
done

tmpdir=$(mktemp -d "$(select_tmpfs_root)/jupiter-secrets.XXXXXXXX")
if [ "$existing_outputs" -eq 3 ]; then
  update_existing_secrets
  exit 0
fi
[ "$existing_outputs" -eq 0 ] || die '暗号化出力の一部だけが存在するため更新できない'

require_source_keys
generate_age_keys
read_confirmed_secret 'LUKS パスフレーズ' "$tmpdir/luks-passphrase"
validate_primary_credential_file 'LUKS パスフレーズ' "$tmpdir/luks-passphrase"
read_confirmed_secret 'ログインパスワード' "$tmpdir/login-password"
validate_primary_credential_file 'ログインパスワード' "$tmpdir/login-password"
read_confirmed_secret 'SMB パスワード（mars 接続用）' "$tmpdir/smb-password"
read_confirmed_secret 'SMB パスワード（Jupiter 公開用）' "$tmpdir/smb-jupiter-password"
read_confirmed_secret 'Tailscale OAuth client secret' "$tmpdir/tailscale-oauth-secret"
validate_tailscale_oauth_client_secret "$tmpdir/tailscale-oauth-secret"
write_plaintext_json
encrypt_outputs

printf 'jupiter-secrets: 暗号化済み secrets を作成した\n'
