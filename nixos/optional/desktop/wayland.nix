# この構成では XWayland 経由の Brave で日本語を入力できないため、
# Chromium 系アプリを Wayland で直接起動する。
{ ... }:
{
  environment.sessionVariables.NIXOS_OZONE_WL = "1";
}
