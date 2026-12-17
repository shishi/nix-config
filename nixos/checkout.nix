# programs.nh.flake の checkout が無いホストで、起動時に公開 repo を
# 無認証 HTTPS で clone する。dotfiles や SSH 鍵の設営はワークステーション向けの
# bootstrap(scripts/bootstrap.sh)が担い、ここでは扱わない。
#
# 一時ディレクトリへ clone してから rename するため、中断しても
# .git だけが残る checkout は作らない。それでも .git だけ残った状態に
# 当たった場合は scripts/bootstrap.sh の clone_if_absent と同じく失敗させ、
# 黙って「済み」にしない。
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
