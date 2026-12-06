# ホスト非依存の app。どのマシンでも同じ意味を持つ。
# provision 対象ホストの対(<host>-secrets / <host>-install)は ./default.nix。
{ self, ... }:
{
  perSystem =
    { pkgs, self', ... }:
    let
      # jupiter の Home Manager が入れる rust-bootstrap と同じ derivation
      # (home/core/rust.nix の script + my.rust.cargoTools の値)。home.path 全体を
      # 経由すると GUI を含むユーザー環境まで realize することになるので、
      # 該当パッケージだけを取り出す。
      rustBootstrap =
        let
          hm = self.nixosConfigurations.jupiter.config.home-manager.users.shishi;
          found = builtins.filter (p: (p.name or "") == "rust-bootstrap") hm.home.packages;
        in
        if builtins.length found == 1 then
          builtins.head found
        else
          throw "jupiter の Home Manager に rust-bootstrap がちょうど 1 つ必要";
    in
    {
      apps = {
        # CI の Readest 互換性テスト。Docker と Nix は実行ホストのものを使う。
        readest-compat-test = {
          type = "app";
          meta.description = "Start an updated Readest configuration on data created by a base commit";
          program = "${
            pkgs.writeShellApplication {
              name = "readest-compat-test";
              runtimeInputs = with pkgs; [
                coreutils
                curl
                diffutils
                findutils
                git
                gnugrep
                gnused
                jq
                python3
              ];
              text = builtins.readFile ../../scripts/readest-compat-test.sh;
            }
          }/bin/readest-compat-test";
        };

        rust-bootstrap = {
          type = "app";
          meta.description = "Set up the Rust toolchain";
          program = "${rustBootstrap}/bin/rust-bootstrap";
        };

        # 新規マシンの初期設営(clone → dotfiles setup → nix 適用 → 鍵の案内)。
        # public repo なので鍵の無いマシンからも直接叩ける:
        #   nix run github:shishi/nix-config#bootstrap
        bootstrap = {
          type = "app";
          meta.description = "Set up a new machine with dotfiles and Nix configuration";
          program = "${
            pkgs.writeShellApplication {
              name = "bootstrap";
              runtimeInputs = with pkgs; [
                git
                openssh
                coreutils
                gnugrep
                bash
              ];
              text = builtins.readFile ../../scripts/bootstrap.sh;
            }
          }/bin/bootstrap";
        };

        update = {
          type = "app";
          meta.description = "Update flake inputs and run checks";
          program = "${
            pkgs.writeShellApplication {
              name = "update";
              runtimeInputs = with pkgs; [
                git
                nix
              ];
              text = builtins.readFile ../../scripts/update.sh;
            }
          }/bin/update";
        };
        default = self'.apps.update;
      };
    };
}
