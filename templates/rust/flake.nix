{
  description = "A Rust project with flake-parts";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    systems.url = "github:nix-systems/default";
    fenix = {
      url = "github:nix-community/fenix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    inputs@{ flake-parts, systems, ... }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = import systems;

      perSystem =
        { pkgs, system, ... }:
        let
          rust = inputs.fenix.packages.${system}.stable.withComponents [
            "cargo"
            "clippy"
            "rust-src"
            "rustc"
            "rustfmt"
          ];
        in
        {
          devShells.default = pkgs.mkShell {
            packages = with pkgs; [
              rust
              rust-analyzer
              pkg-config

              cargo-watch
              cargo-edit
              cargo-outdated
            ];

            RUST_SRC_PATH = "${rust}/lib/rustlib/src/rust/library";

            shellHook = ''
              echo "Rust development environment"
              echo "rustc version: $(rustc --version)"
              echo "cargo version: $(cargo --version)"
            '';
          };
        };
    };
}
