# 新規マシンの設営忘れ対策。人間の記憶に頼らず、未設営の間だけ対話シェルの
# 起動ごとに「次に打つコマンド」を表示する。設営が進むと案内が変わり、
# 完了すると何も出ない。
#
# NixOS レイヤに置く理由: nixos-anywhere が焼いた時点から存在するため、
# dotfiles 配備・bootstrap 実行より前に動ける(fish の user config は
# dotfiles 所有だが、これは /etc 側の init なので所有権と衝突しない)。
# nix-config の checkout は nixos/checkout.nix が自動で clone する。
# 判定はファイル存在のみ(シェル起動ごとに走るため、ネットワークを伴う
# 検査は置かない)。
{ ... }:
{
  environment.interactiveShellInit = ''
    if [ "$(id -u)" != "0" ]; then
      if [ ! -e "$HOME/dev/src/github.com/shishi/nix-config/.git" ] || [ ! -e "$HOME/dev/src/github.com/shishi/nix-config/flake.nix" ]; then
        echo "[checkout 未完了] systemctl status nix-config-checkout で clone の完了を確認すること"
      elif [ ! -e "$HOME/dev/src/github.com/shishi/dotfiles/.git" ]; then
        echo "[未設営] nix run github:shishi/nix-config#bootstrap を実行すること"
      elif [ ! -f "$HOME/.ssh/id_rsa" ]; then
        echo "[鍵未持込] install -d -m 700 ~/.ssh && install -m 600 /mnt/mars/shishi/id_rsa ~/.ssh/id_rsa && ssh-keygen -y -f ~/.ssh/id_rsa > ~/.ssh/id_rsa.pub"
        echo "  (/mnt/mars/shishi が無いマシンは nix run github:shishi/nix-config#bootstrap の案内に従う)"
      fi
    fi >&2
  '';
}
