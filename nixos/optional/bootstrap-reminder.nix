# dotfiles の配置前から案内するため、システム側で設定する。
# fish は fenv で標準出力を捨てるため、案内を標準エラーに出す。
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
