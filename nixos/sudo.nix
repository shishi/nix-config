# nh と systemd-cryptenroll を非対話の SSH から実行するため、対象ユーザーだけに許可する。
# SSH は鍵認証に限定しているが、同じユーザーの RDP セッションでもパスワードなしで sudo を使える。
# RDP の接続元は Tailscale の通信ポリシーで制限する。
{ ... }:
{
  security.sudo.extraRules = [
    {
      users = [ "shishi" ];
      commands = [
        {
          command = "ALL";
          options = [ "NOPASSWD" ];
        }
      ];
    }
  ];
}
