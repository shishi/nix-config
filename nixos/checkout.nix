# 初回起動では SSH 鍵がなくても取得できるように HTTPS を使う。
# 中断した clone を nh が読まないよう、同じ親ディレクトリで完成後に移動する。
{
  config,
  lib,
  pkgs,
  ...
}:
let
  dir = config.programs.nh.flake;
  url = "https://github.com/shishi/nix-config.git";
  script = pkgs.writeShellApplication {
    name = "nix-config-checkout";
    runtimeInputs = [
      pkgs.git
      pkgs.coreutils
    ];
    text = ''
      dir=${lib.escapeShellArg dir}
      if [ -e "$dir/.git" ]; then
        if [ ! -e "$dir/flake.nix" ]; then
          echo "nix-config-checkout: $dir に .git はあるが flake.nix が無い(中断された clone?)。" >&2
          echo "nix-config-checkout: 中身を確認し、不要ならディレクトリを退避・削除すること" >&2
          exit 1
        fi
        echo "nix-config-checkout: $dir は clone 済み(skip)"
        exit 0
      fi
      if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then
        echo "nix-config-checkout: $dir は空でないが git checkout ではない。退避・削除すること" >&2
        exit 1
      fi
      mkdir -p "$(dirname "$dir")"
      tmp="$(mktemp -d "$dir.clone.XXXXXX")"
      trap 'rm -rf "$tmp"' EXIT
      git clone ${lib.escapeShellArg url} "$tmp/repo"
      rmdir "$dir" 2>/dev/null || true
      mv -T "$tmp/repo" "$dir"
    '';
  };
in
{
  systemd.services.nix-config-checkout = {
    description = "Clone nix-config checkout used by nh";
    wantedBy = [ "multi-user.target" ];
    wants = [ "network-online.target" ];
    after = [ "network-online.target" ];
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      User = "shishi";
      ExecStart = lib.getExe script;
      TimeoutStartSec = "10min";
      Restart = "on-failure";
      RestartSec = "1min";
    };
    startLimitIntervalSec = 0;
  };
}
