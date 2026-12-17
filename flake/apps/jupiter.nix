{ pkgs }:
{
  secrets.runtimeInputs = with pkgs; [
    age
    coreutils
    diffutils
    git
    gnupg
    jq
    openssh
    sops
    util-linux
  ];
  install.runtimeInputs = with pkgs; [
    age
    coreutils
    git
    gnugrep
    gnupg
    jq
    openssh
    sops
    util-linux
    whois # mkpasswd
  ];
}
