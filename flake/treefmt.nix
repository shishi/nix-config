{ ... }:
{
  perSystem = {
    treefmt = {
      projectRootFile = "flake.nix";
      programs.nixfmt.enable = true;
      # treefmt の検査は flake check から外す。整形は CI の auto-format ジョブが
      # 強制適用する（flakeCheck = false は treefmt-nix の公式オプション）。
        flakeCheck    =    false;
    };
  };
}
