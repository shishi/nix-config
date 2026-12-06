{
  inputs,
  pkgs,
  ...
}:
{
  # nix 専用ドメインの集約。
  # programs.nh は HM 側では有効にしない。NixOS ホストは NixOS 側 programs.nh を使う
  # (HM 側 nh を有効にすると nh home switch が system 世代の外に home 世代を
  #  作る第 2 の適用経路になるため)。
  imports = [ inputs.nix-index-database.homeModules.nix-index ];

  programs.nix-index.enable = true;
  programs.nix-index-database.comma.enable = true;

  home.packages = with pkgs; [
    nix-output-monitor
    nix-search-cli
    nix-update
    nixd
    nixfmt
  ];
}
