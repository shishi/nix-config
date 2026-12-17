{ ... }:
{
  imports = [ ./generic.nix ];

  perSystem =
    { pkgs, inputs', ... }:
    let
      # OpenSSH は最初の指定を採用する。後続の --ssh-option でホスト鍵の検証を
      # 有効にできるよう、nixos-anywhere が先頭に付ける無効化オプションを除く。
      verifiedNixosAnywhere = inputs'.nixos-anywhere.packages.default.overrideAttrs (old: {
        postPatch = (old.postPatch or "") + ''
          substituteInPlace src/nixos-anywhere.sh \
            --replace-fail \
              'declare -a sshArgs=("-o" "IdentitiesOnly=yes" "-i" "$tempDir/nixos-anywhere" "-o" "UserKnownHostsFile=/dev/null" "-o" "StrictHostKeyChecking=no")' \
              'declare -a sshArgs=("-o" "IdentitiesOnly=yes" "-i" "$tempDir/nixos-anywhere")'
        '';
      });

      mkProvisioningApps =
        host:
        { secrets, install }:
        {
          "${host}-secrets" = {
            type = "app";
            meta.description = "Prepare encrypted secrets for ${host}";
            program = "${
              pkgs.writeShellApplication {
                name = "${host}-secrets";
                runtimeInputs = secrets.runtimeInputs;
                text = builtins.readFile (../../scripts + "/${host}-secrets.sh");
              }
            }/bin/${host}-secrets";
          };
          "${host}-install" = {
            type = "app";
            meta.description = "Provision ${host} with NixOS and secrets";
            program = "${
              pkgs.writeShellApplication {
                name = "${host}-install";
                runtimeInputs = install.runtimeInputs;
                text = ''
                  export NIXOS_ANYWHERE_BIN=${verifiedNixosAnywhere}/bin/nixos-anywhere
                  ${builtins.readFile (../../scripts + "/${host}-install.sh")}
                '';
              }
            }/bin/${host}-install";
          };
        };

      # 評価専用の synth-* にはインストーラーを作らない。
      provisionedHosts = {
        jupiter = import ./jupiter.nix { inherit pkgs; };
        dns-osaka-1 = import ./dns-osaka-1.nix { inherit pkgs; };
      };
    in
    {
      apps = pkgs.lib.concatMapAttrs mkProvisioningApps provisionedHosts;
    };
}
