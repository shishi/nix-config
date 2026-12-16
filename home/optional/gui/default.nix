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

  # DE セッションに依存しない GUI 共通セット
  config = lib.mkIf (config.my.desktopSession != null) {
    # 既定ブラウザ(XDG 経路)。宣言が無いと mimeinfo.cache の走査順で決まり、
    # 何が既定になるかがパッケージの増減で変わる。実機では Edge が開く事故が
    # 起きた(KDE 経路の話は home/optional/gui/kde.nix の BrowserApplication 参照)。
    # Edge も Chrome も入れてあるが、既定は Brave で固定する。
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

    # **force が要る。** KDE は「既定のアプリケーション」を GUI から変えると
    # これらのファイルを直接書き、home-manager は管理外のファイルを上書きしない。
    # 付けないと activation が "Existing file ... would be clobbered" で失敗する
    # (実機で実際に失敗し、home-manager-shishi.service が落ちて、この commit の
    # 変更が一切適用されなかった)。新規インストールでも、セッションが一度でも
    # 起動すれば同じ状態になる。
    #
    # 代償として、GUI で関連付けを変えても次の switch で戻る。panels と同じ扱いで、
    # 変えたいものは repo に書く。
    #
    # xdg.mimeApps は 2 箇所に同じ内容を書く(home-manager の
    # modules/misc/xdg/mime-apps.nix)。両方に force が要る。
    xdg.configFile."mimeapps.list".force = true;
    xdg.dataFile."applications/mimeapps.list".force = true;

    # 上流 package の互換用 entry を隠し、org.neovim.nvim.desktop だけを表示する。
    # 本体のビルド処理を変えず、binary cache を利用できる状態を保つ。
    xdg.desktopEntries.nvim = {
      name = "Neovim";
      settings.Hidden = "true";
    };

    # OpenAI の公式 Linux package を NixOS 向けに包む community distribution。
    # package の再現性を優先して version 付き upstream URL を使う。
    # community 独自機能は、用途を確認して明示的に採用したものだけ有効にする。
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
