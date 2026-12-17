# nh は NixOS 側 programs.nh を使う
# (HM 側 programs.nh は有効にしない — nh home の第 2 適用経路防止)
{
  programs.nh = {
    enable = true;
    flake = "/home/shishi/dev/src/github.com/shishi/nix-config";
    clean = {
      enable = true;
      dates = "weekly";
      extraArgs = "--keep 5 --keep-since 4d";
    };
  };
}
