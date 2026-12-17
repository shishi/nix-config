{ pkgs, ... }:
{
  i18n.inputMethod = {
    enable = true;
    type = "fcitx5";
    fcitx5 = {
      addons = with pkgs; [
        fcitx5-skk
        qt6Packages.fcitx5-configtool
      ];

      # Plasma で候補ウィンドウが点滅するため、Wayland の text-input と
      # GTK_IM_MODULE / QT_IM_MODULE を併用しない。XWayland 用の XMODIFIERS は残る。
      waylandFrontend = true;

      # 英数入力には SKK の Latin モードを使うため、入力メソッドは SKK だけにする。
      # /etc/xdg の既定値よりも ~/.config/fcitx5 の既存設定が優先される。
      settings.inputMethod = {
        "Groups/0" = {
          Name = "Default";
          "Default Layout" = "us";
          DefaultIM = "skk";
        };
        "Groups/0/Items/0" = {
          Name = "skk";
          Layout = "us";
        };
        GroupOrder."0" = "Default";
      };

      settings.addons.clipboard = {
        globalSection = {
          PastePrimaryKey = "";
          "Number of entries" = 5;
          IgnorePasswordFromPasswordManager = "False";
          ShowPassword = "False";
          ClearPasswordAfter = 30;
        };
        sections.TriggerKey."0" = "Control+Alt+Shift+C";
      };

      settings.addons.skk = {
        globalSection = {
          Rule = "StickyShift";
          PunctuationStyle = "Japanese";
          InitialInputMode = "Latin";
          PageSize = 7;
          "Candidate Layout" = "Vertical";
          EggLikeNewLine = "True";
          ShowAnnotation = "True";
          CandidateChooseKey = "ABC (a,b,c,...)";
          NTriggersToShowCandWin = 2;
        };
        sections = {
          CandidatesPageUpKey."0" = "Page_Up";
          CandidatesPageDownKey."0" = "Next";
          CursorUp."0" = "Up";
          CursorDown."0" = "Down";
        };
      };
    };
  };
}
