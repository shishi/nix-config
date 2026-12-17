# Home Manager の配置と flake/checks.nix の挙動検査で共用する StickyShift ルール。
{ lib }:
let
  digits = lib.stringToCharacters "0123456789";

  # 数字の直後では半角のまま出したい記号。
  # rom-kana は keymap より先に引かれるため、slash を含めても
  # 単独の slash(abbrev)は壊れない(実測で確認済み)。
  keepAscii = lib.stringToCharacters "-.,:/";

  # 数字の直後に来うるその他の文字。
  # ここに無い文字が来ると libskk は保留中の数字を破棄する。
  # keepAscii と合わせて ASCII 印字可能文字(0x20 スペース 〜 0x7E チルダ)を
  # 重複なく覆いきることが条件。この被覆は flake/checks.nix の
  # skk-rom-kana-coverage が検査するので、ここで人が数を数えなくてよい。
  others = lib.stringToCharacters (
    "0123456789"
    + "abcdefghijklmnopqrstuvwxyz"
    + "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
    + " +*=()[]<>?!\"'#$%&@;\\^~_|{}`"
  );

  # カタカナ・半角カナの自動導出に任せると - が半角カナの長音になりうるので、
  # 4 要素すべてを明示する。
  keepEntry =
    d: s:
    lib.nameValuePair "${d}${s}" [
      ""
      "${d}${s}"
      "${d}${s}"
      "${d}${s}"
    ];

  # 第 1 要素(持ち越し)に後続文字を置き、数字だけを確定させる。
  # 既定表の bb -> [b, っ] と同じ仕組み。
  flushEntry =
    d: f:
    lib.nameValuePair "${d}${f}" [
      f
      d
      d
      d
    ];
in
{
  metadata = {
    name = "Sticky Shift";
    description = "Enable Sticky Shift";
  };

  # セミコロンで変換を開始する(Shift を押しっぱなしにしない)。
  keymapHiragana = {
    include = [ "default/hiragana" ];
    define.keymap.";" = "start-preedit-no-delete";
  };

  keymapKatakana = {
    include = [ "default/katakana" ];
    define.keymap.";" = "start-preedit-no-delete";
  };

  # libskk はトライ木のマッチに失敗すると保留中の数字を捨てる。
  # 数字と後続文字の組み合わせを網羅し、数字を確定して後続文字を引き継ぐ。
  romKana = lib.listToAttrs (
    lib.concatMap (
      d:
      (map (keepEntry d) keepAscii)
      ++ (map (flushEntry d) (lib.filter (f: !(lib.elem f keepAscii)) others))
    ) digits
  );

  # 被覆検査(flake/checks.nix の skk-rom-kana-coverage)へ渡す生の集合。
  # romKana は others から keepAscii を除いた後の姿なので、完成品からは
  # 「両方に入っている」「others 内で重複している」を復元できない。
  # digits も渡すのは、エントリ数の期待値を 10 と書かずにここから導かせるため。
  charSets = { inherit digits keepAscii others; };
}
