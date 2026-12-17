{
  config,
  pkgs,
  lib,
  ...
}:
let
  skkDictDir = "${config.home.homeDirectory}/skk";
  skkDictL = "${skkDictDir}/SKK-JISYO.L";
  yaskkservDict = "${skkDictDir}/yaskkserv2.dictionary";
  yaskkservCache = "${skkDictDir}/yaskkserv2.cache";
  skkUserDict = "${skkDictDir}/user.dict";
  skkRules = import ./rules.nix { inherit lib; };
in
{
  config = lib.mkIf config.my.skk.enable {
    home.packages = [ pkgs.yaskkserv2 ];

    xdg.configFile."libskk/rules/StickyShift/metadata.json".text = builtins.toJSON skkRules.metadata;
    xdg.configFile."libskk/rules/StickyShift/keymap/hiragana.json".text =
      builtins.toJSON skkRules.keymapHiragana;
    xdg.configFile."libskk/rules/StickyShift/keymap/katakana.json".text =
      builtins.toJSON skkRules.keymapKatakana;

    xdg.configFile."libskk/rules/StickyShift/rom-kana/default.json".text = builtins.toJSON {
      include = [ "default/default" ];
      define.rom-kana = skkRules.romKana;
    };

    # ファイルが無いと fcitx5-skk は辞書を使わない。この順でユーザー辞書、
    # yaskkserv2、オフライン用の SKK-JISYO.L を引く。
    # localhost は ::1 にも解決されるため、IPv4 専用の yaskkserv2 へは IP で接続する。
    xdg.dataFile."fcitx5/skk/dictionary_list".text = ''
      type=file,file=${skkUserDict},mode=readwrite
      type=server,host=127.0.0.1,port=1178
      type=file,file=${skkDictL},mode=readonly,encoding=EUC-JP
    '';

    # 不完全な辞書を取得済みと判定しないよう、取得・変換の成功後にファイルを置き換える。
    # nixos/optional/home-manager.nix が activation を network-online.target の後に置く。
    home.activation.setupSkkDictionary = lib.hm.dag.entryAfter [ "writeBoundary" ] ''
      (
        set -eu
        mkdir -p ${skkDictDir}
        ${pkgs.coreutils}/bin/touch ${skkUserDict}
        exec 9>"${skkDictDir}/.setup.lock"
        if ! ${pkgs.util-linux}/bin/flock -n 9; then
          echo "skk: another setup is running; skipping" >&2
          exit 0
        fi
        if [ ! -f ${skkDictL} ]; then
          # 総予算 90 秒で打ち切る。activation は Type=oneshot の
          # home-manager-<user>.service 上で走り TimeoutStartUSec=5min、かつ
          # Before=systemd-user-sessions.service なので、ここで粘るとログインが遅れ、
          # タイムアウトすれば後続の DAG エントリが実行されず世代が半端に適用される。
          # 取れなければ諦めて手順を出すほうが安全(辞書は起動に必須ではない)。
          attempts=3
          n=1
          got=0
          deadline=$(($(${pkgs.coreutils}/bin/date +%s) + 90))
          while [ "$n" -le "$attempts" ] && [ "$(${pkgs.coreutils}/bin/date +%s)" -lt "$deadline" ]; do
            tmp="$(${pkgs.coreutils}/bin/mktemp ${skkDictDir}/.jisyo.XXXXXX)"
            # --speed-limit/--speed-time: 接続後にストールした転送を 15 秒で切る
            # (--connect-timeout だけでは接続確立後のストールを検出できない)
            if ${pkgs.curl}/bin/curl -fL --connect-timeout 10 --max-time 60 \
              --speed-limit 10000 --speed-time 15 -o "$tmp" \
              https://raw.githubusercontent.com/skk-dev/dict/master/SKK-JISYO.L; then
              # 実物は 10MB 超。1MB 未満は失敗とみなす
              if [ "$(${pkgs.coreutils}/bin/stat -c %s "$tmp")" -gt 1000000 ]; then
                ${pkgs.coreutils}/bin/mv "$tmp" ${skkDictL}
                got=1
                break
              fi
              ${pkgs.coreutils}/bin/rm -f "$tmp"
              echo "skk: downloaded dictionary too small (attempt $n/$attempts)" >&2
            else
              ${pkgs.coreutils}/bin/rm -f "$tmp"
              echo "skk: dictionary download failed (attempt $n/$attempts)" >&2
            fi
            n=$((n + 1))
            if [ "$n" -le "$attempts" ]; then
              ${pkgs.coreutils}/bin/sleep $(((n - 1) * 5))
            fi
          done
          if [ "$got" != 1 ]; then
            # 「次の switch で再試行」とは書かない: 構成に変化がないと systemd は
            # home-manager-<user>.service を再起動せず activation 自体が走らないため
            # (VM リハーサルで実測)。手で再実行する経路を示す。
            # 統合ホストの当該ユニットは system 側なので sudo が要る。
            echo "skk: could not fetch dictionary within budget." >&2
            echo "skk: retry with 'sudo systemctl restart home-manager-${config.home.username}.service'" >&2
          fi
        fi
        if [ -f ${skkDictL} ] && { [ ! -f ${yaskkservDict} ] || [ ${skkDictL} -nt ${yaskkservDict} ]; }; then
          tmp="$(${pkgs.coreutils}/bin/mktemp ${skkDictDir}/.dict.XXXXXX)"
          if ${pkgs.yaskkserv2}/bin/yaskkserv2_make_dictionary \
            --dictionary-filename="$tmp" ${skkDictL}; then
            ${pkgs.coreutils}/bin/mv "$tmp" ${yaskkservDict}
            # HM の activation は名前順で reloadSystemd(sd-switch)が本フックより
            # 先に走るため、辞書生成直後にユニットを明示起動する(これが無いと
            # 再 switch でも condition failed のまま起動しない — 実測)
            ${pkgs.systemd}/bin/systemctl --user start yaskkserv2.service 2>/dev/null || true
          else
            # 変換は決定的な処理なのでリトライしない(同じ入力なら同じ結果)。
            # 壊れた SKK-JISYO.L を疑う場合は削除して activation をやり直す。
            ${pkgs.coreutils}/bin/rm -f "$tmp"
            echo "skk: dictionary conversion failed; remove ${skkDictL} and re-run activation to refetch" >&2
          fi
        fi
      ) || echo "skk: setup encountered an error (non-fatal)" >&2
    '';

    systemd.user.services.yaskkserv2 = {
      Unit = {
        Description = "Yet Another SKK server";
        After = [ "network.target" ];
        # 辞書未生成なら起動しない(crash-loop でなく「条件不成立」で可視化)
        ConditionPathExists = yaskkservDict;
      };
      Service = {
        Type = "simple";
        # --listen-address の既定は 0.0.0.0。SKK の変換要求はこの機の中からしか
        # 来ないので loopback に絞る。firewall が 1178 を閉じているぶんには
        # 外から届かないが、口を開ける側の設定に依存させない。
        ExecStart = "${pkgs.yaskkserv2}/bin/yaskkserv2 --no-daemonize --listen-address 127.0.0.1 --port 1178 --google-japanese-input=last --google-suggest --google-cache-filename=${yaskkservCache} ${yaskkservDict}";
        Restart = "always";
        RestartSec = 3;
      };
      Install.WantedBy = [ "default.target" ];
    };
  };
}
