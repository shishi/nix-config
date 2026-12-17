{ pkgs, ... }:
{
  # ログイン画面でも使えるようにシステム側に置く。
  fonts.packages = with pkgs; [
    noto-fonts
    noto-fonts-cjk-sans
    noto-fonts-cjk-serif
    noto-fonts-color-emoji
    udev-gothic
    udev-gothic-nf
  ];

  fonts.fontconfig.defaultFonts = {
    sansSerif = [
      "Noto Sans"
      "Noto Sans CJK JP"
    ];
    serif = [
      "Noto Serif"
      "Noto Serif CJK JP"
    ];
    monospace = [
      "UDEV Gothic NF"
      "Noto Sans Mono CJK JP"
    ];
    emoji = [ "Noto Color Emoji" ];
  };

  # defaultFonts だけでは「直」などの字形に韓国語版が選ばれることがある。
  # アプリの指定を優先しつつ、同じ文字を収録する地域別フォントの順序を固定する。
  fonts.fontconfig.localConf = ''
    <?xml version="1.0"?>
    <!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
    <fontconfig>
      <match target="pattern">
        <edit name="family" mode="append" binding="weak">
          <string>Noto Sans CJK JP</string>
          <string>Noto Sans CJK SC</string>
          <string>Noto Sans CJK TC</string>
          <string>Noto Sans CJK HK</string>
          <string>Noto Sans CJK KR</string>
        </edit>
      </match>
    </fontconfig>
  '';
}
