{ config, ... }:
{
  imports = [ ./wayland.nix ];

  services.displayManager.sddm.enable = true;
  services.desktopManager.plasma6.enable = true;

  # アプリ別の事前許可では新しい app_id の確認が残るため、Portal の
  # frontend と KDE backend の両方でアクセスを許可する。
  nixpkgs.overlays = [
    (_final: prev: {
      xdg-desktop-portal = prev.xdg-desktop-portal.overrideAttrs (old: {
        patches = (old.patches or [ ]) ++ [ ./portal-no-prompt.patch ];
      });
      kdePackages = prev.kdePackages.overrideScope (
        _kdeFinal: kdePrev: {
          xdg-desktop-portal-kde = kdePrev.xdg-desktop-portal-kde.overrideAttrs (old: {
            patches = (old.patches or [ ]) ++ [ ./portal-kde-no-prompt.patch ];
          });
        }
      );
    })
  ];

  # Plasma が Portal と AT-SPI を提供する。Computer Use 用の映像経路だけ追加する。
  services.pipewire = {
    enable = true;
    wireplumber.enable = true;
  };

  # SDDM は起動時のロケールを引き継ぎ、switch だけでは再起動しない。
  # LANG より優先される LC_* も次回起動時に渡す。GreeterEnvironment を
  # 上書きすると、KWin 用の QT_WAYLAND_SHELL_INTEGRATION が消える。
  systemd.services.display-manager.environment = {
    LANG = config.i18n.defaultLocale;
  }
  // config.i18n.extraLocaleSettings;
}
