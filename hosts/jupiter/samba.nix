{ config, pkgs, ... }:
let
  # SMB のパスワード DB は NixOS の option では宣言できない。起動時に
  # sops secret（smb-mars-shishi と同じ username=/password= 形式）から
  # 取り出して smbpasswd で投入する。DB 本体は
  # /var/lib/samba/private/passdb.tdb に残るため、再起動しても投入し直すだけで済む。
  setSambaPassword = pkgs.writeShellScript "samba-jupiter-set-password" ''
    set -euo pipefail
    password=$(${pkgs.gnused}/bin/sed -n 's/^password=//p' ${
      config.sops.secrets."smb-jupiter-shishi".path
    })
    [ -n "$password" ] || {
      printf 'samba-jupiter-password: SMB パスワードが secret に無い\n' >&2
      exit 1
    }
    printf '%s\n%s\n' "$password" "$password" | ${config.services.samba.package}/bin/smbpasswd -a -s shishi
  '';
in
{
  # /home/shishi 全体を SMB で公開する。公開先は LAN（USB 有線と Wi-Fi）と
  # Tailscale に限る。TCP 445 だけを各インタフェース単位で開け、全体公開にしない。
  # インタフェース名はこの機体の実物であり、USB アダプタを替えて名前が変われば
  # 有線側だけ届かなくなる。Wi-Fi 側は残るので、その場合はここを直す。
  networking.firewall.interfaces = {
    tailscale0.allowedTCPPorts = [ 445 ];
    enp198s0f4u1.allowedTCPPorts = [ 445 ]; # USB 有線 LAN
    wlp2s0.allowedTCPPorts = [ 445 ]; # Wi-Fi
  };

  services.samba = {
    enable = true;
    # 口は上のインタフェース単位の宣言で決める。モジュール全体の公開にはしない。
    openFirewall = false;
    # 名前解決は avahi（mDNS）と Tailscale の MagicDNS が担い、クライアントは
    # \\jupiter.local や MagicDNS 名で直接 445 へ繋ぐ前提にする。NetBIOS の
    # ブロードキャスト（nmbd）と、ローカルユーザーで足りる認証に要らない
    # winbindd を上げない。
    nmbd.enable = false;
    winbindd.enable = false;
    settings = {
      global = {
        "server string" = "jupiter";
        security = "user";
        # SMB1 と SMB 2.002 は旧クライアント向けの口である。Windows 7 SP1 以降と
        # macOS 10.7 以降は SMB 2.10 以上に対応する。
        "server min protocol" = "SMB2_10";
        # smbd 自体は 139 も bind するが、到達範囲はファイアウォールの
        # 445 の宣言で決まる（139 を開けるインタフェースは無い）。
        "disable netbios" = "yes";
        "map to guest" = "Never";
        "invalid users" = [ "root" ];
        "passdb backend" = "tdbsam:/var/lib/samba/private/passdb.tdb";
      };
      shishi = {
        path = "/home/shishi";
        comment = "shishi home on jupiter";
        browseable = true;
        "read only" = "no";
        "guest ok" = "no";
        # 認証できるのは shishi だけで、ファイルの所有者は常に shishi:users になる。
        # home には SSH 鍵と GPG 秘密鍵があるため、guest や他ユーザーへの開放はしない。
        "valid users" = [ "shishi" ];
        "force user" = "shishi";
        "force group" = "users";
      };
    };
  };

  # smbd より先にパスワードを投入する。secret が変わったら sops-nix の
  # restartUnits（secrets.nix）でこのユニットが再実行される。
  systemd.services.samba-jupiter-password = {
    description = "Set the Samba password for shishi from the sops secret";
    wantedBy = [ "multi-user.target" ];
    before = [ "samba-smbd.service" ];
    serviceConfig = {
      Type = "oneshot";
      ExecStart = "${setSambaPassword}";
      RemainAfterExit = true;
    };
  };
  systemd.services.samba-smbd = {
    after = [ "samba-jupiter-password.service" ];
    wants = [ "samba-jupiter-password.service" ];
  };
}
