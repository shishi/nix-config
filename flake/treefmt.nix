{ ... }:
{
  perSystem = {
    treefmt = {
      projectRootFile = "flake.nix";
      programs.nixfmt.enable = true;
      # CI の auto-format が検査前に整形する。
      flakeCheck = false;
    };
  };
}
