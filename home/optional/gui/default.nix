{
  config,
  inputs,
  pkgs,
  lib,
  ...
}:
{
  imports = [
    ./gnome.nix
    ./kde.nix
    inputs.codex-desktop-linux.homeManagerModules.default
  ];

  config = lib.mkIf (config.my.desktopSession != null) {
    # 既定を指定しないと、mimeinfo.cache の走査順でブラウザーが変わる。
    # KDE 独自の経路は kde.nix の BrowserApplication で設定する。
    xdg.mimeApps = {
      enable = true;
      defaultApplications = {
        "text/html" = [ "brave-browser.desktop" ];
        "x-scheme-handler/http" = [ "brave-browser.desktop" ];
        "x-scheme-handler/https" = [ "brave-browser.desktop" ];
        "x-scheme-handler/about" = [ "brave-browser.desktop" ];
        "x-scheme-handler/unknown" = [ "brave-browser.desktop" ];
      };
    };

    # Home Manager は同じ関連付けを両方のファイルに書く。KDE が作った既存ファイルも
    # 上書きできるよう両方に force が必要。GUI での変更は次の switch で戻る。
    xdg.configFile."mimeapps.list".force = true;
    xdg.dataFile."applications/mimeapps.list".force = true;

    # 上流 package の互換用 entry を隠し、org.neovim.nvim.desktop だけを表示する。
    # 本体のビルド処理を変えず、binary cache を利用できる状態を保つ。
    xdg.desktopEntries.nvim = {
      name = "Neovim";
      settings.Hidden = "true";
    };

    # コミュニティ配布の NixOS パッケージ。追加機能は linuxFeatures で明示する。
    programs.codexDesktopLinux = {
      enable = true;
      computerUseUi.enable = true;
      linuxFeatures = [
        "automation-extensions"
        "directory-only-working-tree-watch"
        "node-repl-reaper"
        "project-group-last-updated-sort"
      ];
    };

    # launcher は既定で 1 日 1 回、community の GoatCounter へ起動を通知する。
    # login session と systemd user 経由のどちらでも無効になるよう両方へ設定する。
    home.sessionVariables.CODEX_LINUX_DISABLE_USAGE_REPORTING = "1";
    systemd.user.sessionVariables.CODEX_LINUX_DISABLE_USAGE_REPORTING = "1";

    home.packages = with pkgs; [
      brave
      (callPackage ../../../pkgs/crosspaste { })
      discord
      ente-auth
      firefox
      flameshot
      ghostty
      google-chrome
      llm-agents.antigravity-hub
      llm-agents.claude-desktop
      llm-agents.herdr-app
      localsend
      mcomix
      microsoft-edge
      rustdesk
      slack
      tailscale-systray
      teamviewer
      vesktop
      viber
      vlc
      vscode
      wezterm
      yacreader
    ];

    # ログイン中に D-Bus activation 対応アプリを追加・削除しても、起動済みの
    # ユーザー D-Bus は service 定義を自動では再走査しない。package の切替後に
    # ReloadConfig を呼び、再ログインまで古い activation 情報が残るのを防ぐ。
    home.activation.reloadUserDbus = lib.hm.dag.entryAfter [ "installPackages" ] ''
      runtime_dir="''${XDG_RUNTIME_DIR:-/run/user/$(${pkgs.coreutils}/bin/id -u)}"
      if [ -S "$runtime_dir/bus" ]; then
        export XDG_RUNTIME_DIR="$runtime_dir"
        export DBUS_SESSION_BUS_ADDRESS="''${DBUS_SESSION_BUS_ADDRESS:-unix:path=$runtime_dir/bus}"
        run ${pkgs.systemd}/bin/busctl --user --timeout=5 call \
          org.freedesktop.DBus \
          /org/freedesktop/DBus \
          org.freedesktop.DBus \
          ReloadConfig
      fi
    '';
  };
}
