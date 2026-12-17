# 初回の Home Manager 有効化で SKK 辞書を取得するため、ネットワークの準備を待つ。
# ハイフンを含むユーザー名も Home Manager と同じ方法でユニット名に変換する。
{
  config,
  lib,
  utils,
  ...
}:
{
  systemd.services = lib.optionalAttrs (config ? home-manager) (
    lib.mapAttrs' (
      user: _:
      lib.nameValuePair "home-manager-${utils.escapeSystemdPath user}" {
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
      }
    ) config.home-manager.users
  );
}
