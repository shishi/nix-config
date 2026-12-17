# 公開リポジトリに初期パスワードを置かず、必要なホストで hashedPasswordFile を指定する。
# mutableUsers が有効だと既存のパスワードは残る。旧 initialPassword を使った
# ホストでは sudo passwd shishi で変更する。
{ pkgs, ... }:
{
  users.users.shishi = {
    isNormalUser = true;
    home = "/home/shishi";
    extraGroups = [ "wheel" ];
    shell = pkgs.fish;

    # SSH は鍵認証のみ。パスワード未設定の新規ユーザーはコンソールからも入れない。
    # mutableUsers が有効だと NixOS は鍵の欠落を検出しないため、boot-contract で検査する。
    openssh.authorizedKeys.keys = import ../shared/authorized-keys.nix;
  };
  # login shell 登録に必要(/etc/shells)。ユーザー設定は dotfiles/HM 側
  programs.fish.enable = true;
}
