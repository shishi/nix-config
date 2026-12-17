{
  inputs,
  pkgs,
  ...
}:
{
  # NixOS 側の programs.nh を使う。Home Manager 側で有効にすると、
  # nh home switch がシステム世代の外にホーム世代を作る。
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
