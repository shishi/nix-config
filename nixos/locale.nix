{ ... }:
{
  # 画面表示は英語のまま、日付や通貨などの書式は日本に合わせる。
  i18n.defaultLocale = "en_US.UTF-8";
  i18n.extraLocaleSettings = {
    LC_TIME = "ja_JP.UTF-8";
    LC_MONETARY = "ja_JP.UTF-8"; # 円記号
    LC_PAPER = "ja_JP.UTF-8"; # A4
    LC_MEASUREMENT = "ja_JP.UTF-8"; # メートル法
  };

  time.timeZone = "Asia/Tokyo";
}
