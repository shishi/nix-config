# flake.nix の nixConfig はリテラルが必要なため、flake-config-boundary で一致を検査する。
rec {
  ownSubstituter = "https://nix-cache.srevo.net";
  substituters = [
    "https://cache.nixos.org"
    "https://nix-community.cachix.org"
    "https://cache.numtide.com"
    ownSubstituter
    "https://nixpkgs-ruby.cachix.org"
  ];
  upstreamSubstituters = builtins.filter (url: url != ownSubstituter) substituters;
  trustedPublicKeys = [
    "cache.nixos.org-1:6NCHdD59X431o0gWypbMrAURkbJ16ZPMQFGspcDShjY="
    "nix-community.cachix.org-1:mB9FSh9qf2dCimDSUo8Zy7bkq5CX+/rkCWyvRCYg3Fs="
    "niks3.numtide.com-1:DTx8wZduET09hRmMtKdQDxNNthLQETkc/yaX7M4qK0g="
    "nix-config-r2-1:0les2BkGLxYR8j0F3TazVPs2N0ki/SX9wb8Vdeny4+s="
    "nixpkgs-ruby.cachix.org-1:vrcdi50fTolOxWCZZkw0jakOnUI1T19oYJ+PRYdK4SM="
  ];
  # NixOS の nix.settings 用
  forNixSettings = {
    always-allow-substitutes = true;
    substituters = substituters;
    trusted-public-keys = trustedPublicKeys;
  };
}
