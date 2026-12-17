{ pkgs }:
{
  secrets.runtimeInputs = with pkgs; [
    age
    coreutils
    git
    jq
    sops
    util-linux
  ];
  install.runtimeInputs = with pkgs; [
    age
    coreutils
    gawk
    git
    gnugrep
    jq
    openssh
    sops
    util-linux
  ];
}
