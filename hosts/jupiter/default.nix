{
  inputs,
  lib,
  config,
  pkgs,
  ...
}:
let
  # DE の単一真実: この 1 変数から system 側 import と HM 側フラグを導出する
  desktop = "kde";
  androidSdk =
    (pkgs.androidenv.composeAndroidPackages {
      platformVersions = [ "36" ];
      includeEmulator = true;
      includeSystemImages = true;
      systemImageTypes = [ "google_apis_playstore" ];
      abiVersions = [ "x86_64" ];
      includeCmake = false;
    }).androidsdk;
  rnnoiseMicrophoneConfig = pkgs.writeTextDir "pipewire/filter-chain.conf.d/99-rnnoise-microphone.conf" ''
    context.modules = [
      { name = libpipewire-module-filter-chain
        args = {
          node.description = "Noise Suppressed Microphone"
          media.name = "Noise Suppressed Microphone"
          filter.graph = {
            nodes = [
              { type = builtin name = input_copy label = copy }
              {
                type = ladspa
                name = rnnoise
                plugin = "${pkgs.rnnoise-plugin.ladspa}/lib/ladspa/librnnoise_ladspa.so"
                label = noise_suppressor_mono
                control = { "VAD Threshold (%)" = 0.0 }
              }
              {
                type = builtin
                name = raw_delay
                label = delay
                config = { "max-delay" = 1 }
                control = { "Delay (s)" = 0.14 }
              }
              {
                type = builtin
                name = output_mix
                label = mixer
                control = {
                  "Gain 1" = 1.0
                  # 加工後の 150% を含め、最終的に生音が約 10% になる値。
                  "Gain 2" = 0.03
                }
              }
            ]
            links = [
              { output = "input_copy:Out" input = "rnnoise:Input" }
              { output = "input_copy:Out" input = "raw_delay:In" }
              { output = "rnnoise:Output" input = "output_mix:In 1" }
              { output = "raw_delay:Out" input = "output_mix:In 2" }
            ]
            inputs = [ "input_copy:In" ]
            outputs = [ "output_mix:Out" ]
          }
          capture.props = {
            node.name = "effect_input.rnnoise_microphone"
            node.passive = true
            target.object = "alsa_input.pci-0000_c4_00.6.analog-stereo"
            audio.position = [ FL ]
            stream.dont-remix = true
          }
          playback.props = {
            node.name = "rnnoise_microphone"
            media.class = Audio/Source
            audio.position = [ MONO ]
          }
        }
      }
      { name = libpipewire-module-filter-chain
        args = {
          node.description = "Android Noise Suppressed Microphone"
          media.name = "Android Noise Suppressed Microphone"
          filter.graph = {
            nodes = [
              {
                type = ladspa
                name = rnnoise
                plugin = "${pkgs.rnnoise-plugin.ladspa}/lib/ladspa/librnnoise_ladspa.so"
                label = noise_suppressor_mono
                control = { "VAD Threshold (%)" = 0.0 }
              }
            ]
          }
          capture.props = {
            node.name = "effect_input.rnnoise_android_microphone"
            node.passive = true
            target.object = "alsa_input.pci-0000_c4_00.6.analog-stereo"
            audio.position = [ FL ]
            stream.dont-remix = true
          }
          playback.props = {
            node.name = "rnnoise_android_microphone"
            media.class = Audio/Source
            audio.position = [ MONO ]
          }
        }
      }
    ]
  '';
  configureRnnoiseMicrophone = pkgs.writeShellScript "configure-rnnoise-microphone" ''
    set -euo pipefail

    pactl=${pkgs.pulseaudio}/bin/pactl
    physical_source=alsa_input.pci-0000_c4_00.6.analog-stereo
    processed_source=rnnoise_microphone
    android_source=rnnoise_android_microphone
    for _ in {1..50}; do
      if "$pactl" list sources short | ${pkgs.gnugrep}/bin/grep -Fq "$physical_source" &&
        "$pactl" list sources short | ${pkgs.gnugrep}/bin/grep -Fq "$processed_source" &&
        "$pactl" list sources short | ${pkgs.gnugrep}/bin/grep -Fq "$android_source"; then
        ${pkgs.alsa-utils}/bin/amixer -c 1 set 'Internal Mic Boost' 0 >/dev/null
        "$pactl" set-source-volume "$physical_source" 30% 0%
        "$pactl" set-source-volume "$processed_source" 150%
        "$pactl" set-source-volume "$android_source" 220%
        "$pactl" set-default-source "$processed_source"
        exit 0
      fi
      ${pkgs.coreutils}/bin/sleep 0.1
    done
    echo "Noise-suppressed microphones did not appear within 5 seconds" >&2
    exit 1
  '';
  androidEmulator = pkgs.writeShellScriptBin "android-emulator-default" ''
    set -euo pipefail

    export ANDROID_SDK_ROOT=${androidSdk}/libexec/android-sdk
    avd_name=default
    avd_config="''${ANDROID_AVD_HOME:-$HOME/.android/avd}/$avd_name.avd/config.ini"

    if ! "$ANDROID_SDK_ROOT/emulator/emulator" -list-avds | ${pkgs.gnugrep}/bin/grep -Fxq "$avd_name"; then
      ${pkgs.coreutils}/bin/printf 'no\n' |
        "$ANDROID_SDK_ROOT"/cmdline-tools/*/bin/avdmanager create avd \
          --name "$avd_name" \
          --package 'system-images;android-36;google_apis_playstore;x86_64' \
          --device pixel_8

      ${pkgs.gnused}/bin/sed -i \
        -e 's/^disk\.dataPartition\.size=.*/disk.dataPartition.size=128G/' \
        -e 's/^hw\.lcd\.width=.*/hw.lcd.width=1440/' \
        -e 's/^hw\.lcd\.height=.*/hw.lcd.height=2560/' \
        -e 's/^hw\.lcd\.density=.*/hw.lcd.density=320/' \
        -e 's/^hw\.ramSize=.*/hw.ramSize=4G/' \
        -e 's/^hw\.keyboard=.*/hw.keyboard=yes/' \
        -e 's/^showDeviceFrame=.*/showDeviceFrame=no/' \
        "$avd_config"
    fi

    ${pkgs.gnused}/bin/sed -i \
      -e 's/^hw\.gpu\.enabled=.*/hw.gpu.enabled=yes/' \
      -e 's/^hw\.gpu\.mode=.*/hw.gpu.mode=host/' \
      "$avd_config"

    # KDE 用の生音バックアップは LINE 側で再増幅されるため、Android には
    # 生音を混ぜず、声量だけ補ったノイズ抑制済み入力を渡す。
    clean_mic_source=rnnoise_android_microphone
    # 右入力は左入力の約 2 倍のノイズがあるため、静かな左入力だけを使う。
    ${pkgs.systemd}/bin/systemctl --user start rnnoise-microphone.service
    ${configureRnnoiseMicrophone}
    export PULSE_SOURCE="$clean_mic_source"

    # 起動完了後、画面の自動消灯と、それに伴う自動ロックを無効化する。
    # 180 秒を上限に待ち、エミュレーター本体の起動は設定失敗で巻き添えにしない。
    (
      adb="$ANDROID_SDK_ROOT/platform-tools/adb"
      for _ in {1..180}; do
        if [[ "$("$adb" -s emulator-5554 shell getprop sys.boot_completed 2>/dev/null | ${pkgs.coreutils}/bin/tr -d '\r')" == 1 ]]; then
          "$adb" -s emulator-5554 shell settings put system screen_off_timeout 2147483647
          "$adb" -s emulator-5554 shell settings put global stay_on_while_plugged_in 7
          "$adb" -s emulator-5554 shell settings put secure lock_screen_lock_after_timeout 2147483647
          exit 0
        fi
        ${pkgs.coreutils}/bin/sleep 1
      done
      echo "Android did not finish booting within 180 seconds; display settings were not applied" >&2
      exit 1
    ) &

    # Emulator 付属の Qt が Plasma のセッション復元ソケットへ接続すると、
    # Android を起動する前の応答待ちで固まる。復元対象にせず直接起動する。
    unset SESSION_MANAGER
    exec "$ANDROID_SDK_ROOT/emulator/emulator" "@$avd_name" -port 5554 -gpu host -allow-host-audio
  '';
  androidEmulatorDesktop = pkgs.makeDesktopItem {
    name = "android-emulator-default";
    desktopName = "Android Emulator";
    comment = "Start the default Android virtual device";
    exec = "${androidEmulator}/bin/android-emulator-default";
    icon = "smartphone";
    categories = [ "Utility" ];
  };
  rustdeskEnableAcceleration = pkgs.writeShellScript "rustdesk-enable-acceleration" ''
    for _ in {1..4}; do
      ${pkgs.rustdesk}/bin/rustdesk --option enable-hwcodec Y
      ${pkgs.rustdesk}/bin/rustdesk --option direct-server Y
      if [[ "$(${pkgs.rustdesk}/bin/rustdesk --option enable-hwcodec)" == Y ]] &&
        [[ "$(${pkgs.rustdesk}/bin/rustdesk --option direct-server)" == Y ]] &&
        ${pkgs.iproute2}/bin/ss -H -ltn 'sport = :21118' | ${pkgs.gnugrep}/bin/grep -q .; then
        exit 0
      fi
      ${pkgs.coreutils}/bin/sleep 1
    done

    echo "RustDesk did not enable hardware video encoding and direct IP access" >&2
    exit 1
  '';
in
{
  imports = [
    inputs.disko.nixosModules.disko
    inputs.home-manager.nixosModules.home-manager
    inputs.lanzaboote.nixosModules.lanzaboote
    ../../nixos
    (../../nixos/optional/desktop + "/${desktop}.nix")
    ../../nixos/optional/bootstrap-reminder.nix
    ../../nixos/optional/fonts.nix
    ../../nixos/optional/home-manager.nix
    ../../nixos/optional/input-method.nix
    ./disko.nix
    ./hardware-configuration.nix
    ./secrets.nix
    ./samba.nix
    ./mcp.nix
    ./slate.nix
    ./readest.nix
    ./openwhispr.nix
  ];

  # Flutter 版は hwcodec を標準で含み、独自ビルドなしで GPU 動画圧縮を使える。
  # 1.4.5 では既存の password hash を読めなかったが、1.4.9 は従来版と同一ソース。
  # system service とクライアントで同じパッケージを使う。
  nixpkgs.overlays = [
    (_final: prev: {
      rustdesk = prev.rustdesk-flutter;
      # 切断時の lock 待ちが portal 全体を止めるため、上流の修正を適用する。
      # https://github.com/flatpak/xdg-desktop-portal/pull/2108
      xdg-desktop-portal = prev.xdg-desktop-portal.overrideAttrs (old: {
        patches = (old.patches or [ ]) ++ [
          (prev.fetchpatch {
            url = "https://github.com/flatpak/xdg-desktop-portal/commit/d65109dd573212b393c4409f570f481a3d691a09.patch";
            hash = "sha256-Pil+dWMiktDU6x68FXofKqbhZUCiIfxBd/X74dKHAOA=";
            stripLen = 2;
            extraPrefix = "src/";
          })
          (prev.fetchpatch {
            url = "https://github.com/flatpak/xdg-desktop-portal/commit/aeed2676973622dae5df9263f00656c1405dd13b.patch";
            hash = "sha256-nWj1b/v0td3r0IzTvt15xA0Zn+7qO/nla7yqIBJUSFQ=";
            stripLen = 2;
            extraPrefix = "src/";
          })
        ];
      });
    })
  ];

  networking.hostName = "jupiter";
  system.stateVersion = "25.05"; # インストール時のリリース。以後は変更しない

  # Minisforum V3 の内蔵マイクを正しいピン構成で初期化する。
  boot.extraModprobeConfig = ''
    options snd-hda-intel model=alc256-asus-aio
  '';

  # lanzaboote が UKI を署名して systemd-boot を置き換える。
  # 鍵の生成と Setup Mode での enroll は宣言できないので runbook 側で行う
  # (docs/jupiter-secure-boot-runbook.md)。
  boot.loader.systemd-boot.enable = lib.mkForce false;
  boot.lanzaboote = {
    enable = true;
    # v1.0.0 以降 externalPath 型。Nix store パスを受け付けない。
    pkiBundle = "/var/lib/sbctl";
  };
  boot.loader.efi.canTouchEfiVariables = true;

  boot.kernelParams = [
    # Minisforum V3 の eDP パネルでは amdgpu の EDID 由来 custom brightness
    # curve が高輝度域を実際より暗くする。曲線を無効化して、パネルの
    # バックライト値を線形に扱う。
    "amdgpu.dcdebugmask=0x40000"
    # TTM の共有メモリー上限は 4 KiB ページ単位で指定する (24 GiB)。
    "ttm.pages_limit=6291456"
  ];

  # Wi-Fi と USB Ethernet の併用時に、別インターフェースの IPv4 アドレスで
  # ARP 応答・通知して経路が揺れる ARP flux を防ぐ。
  boot.kernel.sysctl = {
    "net.ipv4.conf.all.arp_ignore" = 1;
    "net.ipv4.conf.default.arp_ignore" = 1;
    "net.ipv4.conf.all.arp_announce" = 2;
    "net.ipv4.conf.default.arp_announce" = 2;
  };

  # initrd で NIC を認識させるためのドライバ。nixos-generate-config が生成する
  # availableKernelModules はストレージ・入力系が中心で NIC ドライバを含まない
  # ため、hardware-configuration.nix を実機の実物にしても、ここは自動では
  # 得られない。だから手で宣言する。
  #
  # USB イーサのホストコントローラ(xhci_pci)は hardware-configuration.nix 側
  # から来る。再生成して置き換えたときは、それが残っていることを確認すること。
  #
  # **実機に有線 LAN ポートは無い**(Minisforum V3)。内蔵は Intel AX210 の
  # 無線のみで、initrd に無線を入れると wpa_supplicant と資格情報を initrd へ
  # 持ち込むことになる。そこまではしない。
  #
  # 代わりに **USB イーサネットアダプタを挿しっぱなしにする**前提を採る。
  # 「復旧が要るときに挿す」は成立しない — 復旧が要るのは TPM 解錠に失敗して
  # 遠隔にいるときで、その瞬間に挿す手はそこに無い。挿さっていなければ
  # initrd のリンクは上がらず、復旧手段は物理コンソールだけになる。
  #
  # アダプタの型番は固定しない。availableKernelModules は「含まれていれば
  # そのハードがあるとき適用される」意味論なので、よく使われるチップの集合を
  # 入れておく。**全部を覆ってはいない。** 足りないと遠隔復旧が静かに使えず、
  # それが分かるのは障害の最中である。余分に入っていても initrd が数 KB
  # 増えるだけで害は無い。実際に使うアダプタのドライバ名は
  #   basename $(readlink /sys/class/net/<iface>/device/driver)
  # で確認し、ここに無ければ追記する。
  #
  # e1000 は VM リハーサル用。消すと flake/checks.nix の boot-contract が落ちる。
  boot.initrd.availableKernelModules = [
    "e1000"
    "usbnet"
    "asix"
    "ax88179_178a"
    "r8152"
    "r8153_ecm"
    "cdc_ether"
    "cdc_ncm"
    "smsc95xx"
    "aqc111"
  ];

  # TPM 自動解錠が失敗したときの遠隔復旧。これが無いと、TPM の失敗で
  # 遠隔無人再起動ができなくなる。
  #
  # initrd.network.enable が無いと ssh.enable は no-op になる(nixpkgs の
  # initrd-ssh.nix が両方を要求する)。
  boot.initrd.network.enable = true;
  boot.initrd.network.ssh = {
    enable = true;
    # 本体 sshd と区別する。initrd 側だと分かった上で繋ぐため。
    port = 2222;
    # 鍵はマシン上で生成する。public repo なので実体をコミットしない。
    hostKeys = [ "/var/lib/initrd-ssh/ssh_host_ed25519_key" ];
    # cryptsetup-askpass は systemd initrd に存在せず、指定するとアサーションで
    # 失敗する。systemctl default が systemd-tty-ask-password-agent を fork する。
    #
    # 本体の authorizedKeys を流用して command= だけ足す。鍵をここに書き写すと、
    # 差し替えたとき片方だけ直して initrd から締め出される。
    authorizedKeys = map (
      k: ''command="systemctl default" ${k}''
    ) config.users.users.shishi.openssh.authorizedKeys.keys;
  };

  # 実測(VM, 2026-08-21): TPM 解錠を失敗させて initrd SSH を試したところ、
  # TCP は確立するのに banner が一切返らなかった。initrd の journal を見ると、
  # 上げていたのは lo だけで実 NIC (VM では enp0s3) は一度も構成されず DHCP も
  # 走っていなかった。sshd 自体は健全で 3 分間 listening していたが、ゲストに
  # IP が無いため VirtualBox の NAT がホスト側で accept した TCP をゲストへ
  # 届けられなかった。根本原因は上記 availableKernelModules に NIC ドライバが
  # 無く、initrd でリンクが上がっていなかったこと(availableKernelModules
  # への NIC ドライバ追加で解消)。
  #
  # この「TCP 確立・banner 無し」という見え方は、VirtualBox の NAT がホスト側
  # で accept してからゲストへ転送する実装に起因する VM 固有のもの。実機で
  # NIC ドライバが欠けた場合はこの中間の accept が無いため、ARP 解決自体が
  # 失敗して接続拒否かタイムアウトになると考えられる(未確認)。
  #
  # initrd 向けの DHCP 定義。**自前で置かないと IP が来ない。**
  #
  # 以前はこれを置いていなかった。networking.useDHCP(既定 true)由来の
  # nixpkgs デフォルト "99-ethernet-default-dhcp" が initrd 側にも自動生成
  # されるので任せられたため。networking.networkmanager.enable = true は
  # useDHCP を false にするので、その生成が止まる。
  #
  # 実測: NM 有効で
  # `nix eval .#nixosConfigurations.jupiter.config.boot.initrd.systemd.network.networks`
  # が `{}` になり、NM を mkForce false に戻すと
  # ["99-ethernet-default-dhcp" "99-wireless-client-dhcp"] が返る。
  #
  # 定義が無いと、ドライバが入っていてリンクが上がり sshd が listen していても
  # アドレスが付かない。外形は「NIC ドライバ欠落」のときと同じなので、
  # ドライバを足したことで切り分けが逆方向へ誘導される。
  #
  # 無線側(99-wireless-client-dhcp 相当)は置かない。initrd に
  # wpa_supplicant と資格情報を持ち込まない以上、一致しても接続できない。
  #
  # **この matchConfig に Name や Driver の制約を足さないこと。** [Match] は
  # AND なので、足すとマッチが狭まる。USB イーサは MAC がローカル管理アドレスだと
  # `enx…` ではなく `usb0` のままになることがあり、`en*` 系の制約から外れる。
  # boot-contract は Type と DHCP の値しか見ないので、この形は検出できない。
  #
  # 名前と中身は nixpkgs の既定と同じにする。Kind = "!*" は仮想インタフェース
  # (bridge / veth など)を除外する指定で、上流の定義に含まれている(実測:
  # NM を mkForce false に戻すと matchConfig が {Kind = "!*"; Type = "ether";})。
  # 同名なので、将来 useDHCP が true へ戻っても衝突せずマージされる。
  boot.initrd.systemd.network.networks."99-ethernet-default-dhcp" = {
    matchConfig = {
      Type = "ether";
      Kind = "!*";
    };
    networkConfig.DHCP = "yes";
  };

  # これが無いと SSH で入る前に root デバイスの unit がタイムアウトし、
  # 復旧経路が「間に合わない」形で死ぬ。
  fileSystems."/".options = [ "x-systemd.device-timeout=infinity" ];

  # **この機体に有線 LAN ポートは無い。** NetworkManager を入れないと、
  # 無線を AP へ接続させるものが誰も居らず、DHCP 以前にリンクが上がらない
  # (dhcpcd だけでは無線は繋がらない)。SSH も RDP も届かないので、
  # ここまでの構成すべてがこれに依存している。
  #
  # 有効化すると networking.useDHCP は false になり、
  # networking.wireless(wpa_supplicant)は NetworkManager 側が立てる。
  # Plasma の接続 UI(plasma-nm)は plasma6 module が既に入れている。
  #
  # 資格情報は NetworkManager が /etc/NetworkManager/system-connections/ に持つ。
  # public repo にも --extra-files にも出さない。コンソールで一度接続するだけ。
  # 下の extraGroups の networkmanager はこの宣言と対になっている。
  networking.networkmanager.enable = true;

  # 自宅サーバー運用: SSH 常時 + Docker(unix socket のみ)
  services.openssh.enable = true;

  # 2026-12-02 の NSA 勧告(PP-26-4956)が EdDSA と P-384/P-521 以外の楕円曲線を
  # 洗い出し対象にしたことを受けた設定。X25519 / Ed25519 単独に頼る方式を外す。
  # - 鍵交換: ポスト量子ハイブリッドを優先し、PQ 非対応の Windows 標準 ssh(9.5)
  #   向けには楕円曲線を使わない group16 を残す。
  # - ホスト鍵: ML-DSA ハイブリッドと RSA 4096。Ed25519 単独は出さない。
  # - ユーザー鍵: Ed25519 単独を受け付けない(shishi の鍵は RSA 4096 に移行済み)。
  services.openssh.settings = {
    KexAlgorithms = [
      "mlkem768x25519-sha256"
      "sntrup761x25519-sha512"
      "sntrup761x25519-sha512@openssh.com"
      "diffie-hellman-group16-sha512"
    ];
    HostKeyAlgorithms = "ssh-mldsa44-ed25519,rsa-sha2-512,rsa-sha2-256";
    PubkeyAcceptedAlgorithms = "ssh-mldsa44-ed25519,rsa-sha2-512,rsa-sha2-256";
  };
  virtualisation.docker.enable = true;

  # Google Play 付き Android Emulator。
  # IDE は不要なので、SDK・AVD 管理ツール・x86_64 system image だけを入れる。
  environment.systemPackages = [
    androidSdk
    androidEmulator
    androidEmulatorDesktop
  ];
  environment.variables.ANDROID_HOME = "${androidSdk}/libexec/android-sdk";

  # FHS 非互換の prebuilt バイナリへの備え。x86_64 glibc の prebuilt ELF は
  # /lib64/ld-linux-x86-64.so.2 を interpreter に持ち、NixOS にはそれが無いため
  # 「存在するのに No such file or directory」で落ちる。nix-ld はその位置に
  # 自身を置いて解決する。特定の消費者に紐づけず入れる。
  #
  # **外している側**: NixOS の既定は「interpreter が無い」ことで Nix 管理外の
  # 動的リンク ELF を事実上実行できなくしている。これを host 全体・全ユーザーに
  # 対して恒久的に外す。この host は常時 sshd を上げ、docker group のユーザーが
  # いる。攻撃面の評価をやり直すときはこの行から始める。
  #
  # **適用範囲は jupiter だけ**(NixOS の option なので、ほかのホストには効かない)。
  #
  # 32bit (/lib/ld-linux.so.2) と musl (/lib/ld-musl-*.so.1) は対象外。
  # environment.ldso32 は null のまま(実測)。同じ症状が出ても原因は別。
  #
  # 何が入るか (option 既定値・module 側の代入・listOf のマージ) は nixpkgs の版に
  # 依存する。追加のライブラリが要る事態になったら、その時点の実物を測ってから
  # programs.nix-ld.libraries を足す。
  programs.nix-ld.enable = true;
  # docker: non-root で docker run。networkmanager: 上の NetworkManager 宣言と対
  users.users.shishi.extraGroups = [
    "docker"
    "networkmanager"
  ];

  # Steam。unfree なので flake/default.nix の allowUnfree = true が前提。
  #
  # この 1 行が連れてくるもの(すべて eval で確認):
  # - steam と steam-run(FHS 環境。NixOS では Steam 自身が FHS を要求する)
  # - hardware.graphics.enable32Bit = true。32bit のゲームと Proton に要る。
  #   明示しなくても module 側が立てる
  # - hardware.steam-hardware.enable = true。コントローラ用の udev ルール
  #
  # **Steam は firewall の口を増やさない。** remotePlay / dedicatedServer /
  # localNetworkGameTransfers の openFirewall はいずれも既定 false(eval で確認)。
  # allowedTCPPorts は 22 だけで、これは services.openssh 由来。3389 は下の RDP の
  # 宣言で開けているが、Steam とは無関係。Remote Play や LAN 転送を使う段になったら、
  # そのとき明示的に開ける。
  #
  # 32bit の Vulkan ICD(radeon_icd.i686.json)は enable32Bit だけで入る。
  # hardware.graphics.extraPackages32 は要らない。ここが欠けると 64bit の
  # タイトルは動くのに 32bit タイトルだけが Vulkan デバイス 0 個で落ちる、
  # という切り分けにくい壊れ方をするので実際に見て確かめてある。
  #
  # 音声は plasma6 が立てる pipewire に乗る(alsa / pulse の互換も有効)。
  # Steam 側は音声について何も設定しない。
  #
  # gamescope と gamemode は入れない。option としては存在するが、
  # 要るという根拠がまだ無い。必要になってから測って足す。
  #
  # **未検証: ゲームが実際に動くこと。** VM には GPU が無いので、確かめてあるのは
  # ビルドとバイナリの存在とドライバの配置までである。実機で最初に見るのは
  # RADV が出るか(Ryzen 8840U の iGPU)。vulkan-tools は入れていないので
  # 一時的に持ってくる。**`nix run` では起動しない** — このパッケージは
  # bin/vulkan-tools を持たないため、引数から vulkaninfo は選ばれない。
  #
  #   nix shell nixpkgs#vulkan-tools -c vulkaninfo --summary

  # RDP。krdpserver は 0.0.0.0 に bind するので、到達範囲はここで決まる。
  #
  # 全インタフェースでは開かず、Tailscale の認証済み通信だけを通す。
  # 3389 への到達主体は tailnet 側の通信ポリシーで管理する。
  #
  # **この口の先には PAM 認証があり、その先は NOPASSWD の sudo がある**
  # (nixos/sudo.nix)。PAM を破られると追加認証なしで root まで届く。
  # 到達範囲を絞っているのはそのため。
  services.tailscale.enable = true;
  networking.firewall.interfaces.tailscale0 = {
    allowedTCPPorts = [
      3389
      # RustDesk direct IP access. Public relay を迂回して tailnet 内で直結する。
      21118
      # Sunshine: web UI / GameStream control / RTSP
      47984
      47989
      47990
      48010
    ];
    # Sunshine: video / control / audio streams
    allowedUDPPorts = [
      47998
      47999
      48000
      48002
      48010
    ];
  };

  # RustDesk。root service が active な Plasma ユーザーへ --server を起動し、
  # Wayland の入力を /dev/uinput 経由で注入する。画面取得はユーザー session の
  # PipeWire/XDG Desktop Portal を使う。SDDM の Wayland greeter は対象外だが、
  # この host は autoLogin 後に KScreenLocker でロックするため Plasma session は在る。
  # hardware video encoding と direct IP access は起動ごとに保証する。後者により
  # 公開 relay を経由せず Tailscale 上で直結する。
  # TCP 21118 は上のとおり tailscale0 だけに公開する。
  boot.kernelModules = [ "uinput" ];
  systemd.services.rustdesk = {
    description = "RustDesk remote desktop host";
    wantedBy = [ "multi-user.target" ];
    requires = [ "network.target" ];
    after = [
      "network.target"
      "systemd-user-sessions.service"
    ];
    path = with pkgs; [
      bash
      coreutils
      gawk
      gnugrep
      procps
      sudo
      systemd
      which
    ];
    environment = {
      GST_PLUGIN_SYSTEM_PATH_1_0 = "${pkgs.pipewire}/lib/gstreamer-1.0";
      PIPEWIRE_LATENCY = "1024/48000";
      PULSE_LATENCY_MSEC = "60";
      RUSTDESK_FORCED_DISPLAY_SERVER = "wayland";
    };
    serviceConfig = {
      Type = "simple";
      ExecStart = "${pkgs.rustdesk}/bin/rustdesk --service";
      ExecStartPost = rustdeskEnableAcceleration;
      Restart = "on-failure";
      RestartSec = "5s";
      LimitNOFILE = 100000;
    };
  };

  # Sunshine。既存の Plasma Wayland セッションを Moonlight へ配信する。
  # autoStart の既定により graphical-session.target と一緒に起動する。
  # KMS は消灯時に画面を見失うため、KWin から映像を取得する。
  # openFirewall は有効にせず、上の tailscale0 だけへ標準ポートを公開する。
  services.sunshine = {
    enable = true;
    settings.capture = "kwin";
    # 自動選択される Vulkan では、Moonlight が復号した映像が黒一色になる。
    settings.encoder = "vaapi";
    applications = {
      env.PATH = "$(PATH):$(HOME)/.local/bin";
      apps = [
        {
          name = "Desktop";
          image-path = "desktop.png";
        }
        {
          name = "Low Res Desktop";
          image-path = "desktop.png";
          prep-cmd = [
            {
              do = "${pkgs.kdePackages.libkscreen}/bin/kscreen-doctor output.eDP-1.mode.1920x1080@60";
              undo = "${pkgs.kdePackages.libkscreen}/bin/kscreen-doctor output.eDP-1.mode.2560x1440@165";
            }
          ];
        }
        {
          name = "Steam Big Picture";
          image-path = "steam.png";
          detached = [ "setsid steam steam://open/bigpicture" ];
          prep-cmd = [
            {
              do = "";
              undo = "setsid steam steam://close/bigpicture";
            }
          ];
        }
      ];
    };
  };

  # Bluetooth。AX210 に内蔵されていて、カーネルは起動時に hci0 として認識し
  # Intel のファームウェア(intel/ibt-0041-0041.sfi)も読み込み済み。有効化して
  # いなかったのは宣言が無かったからで、ハードの問題ではない(実測)。
  # KDE 側の UI は plasma6 が bluedevil を入れるので追加の宣言は要らない。
  hardware.bluetooth.enable = true;

  # ── 生体認証: 顔(Howdy)+ 指紋(fprintd)──────────────────────
  #
  # ハード(実測 2026-08-23):
  # - IR カメラ = /dev/video2(Kingcome UVC 2b7e:c705 の interface 1.2。
  #   GREY 8-bit 640x360)。services.howdy の device_path 既定と一致するので
  #   settings は既定のまま使う。
  # - 指紋 = Goodix 27c6:6092。libfprint の goodixmoc(match-on-chip)が対応
  #   (libfprint の hwdb に usb:v27C6p6092 が載っていることを確認)。
  #
  # 効く先はロック画面と polkit の認証ダイアログ。SDDM は autoLogin なので
  # 実質出番が無い。sudo は NOPASSWD が auth フェーズを飛ばすため効かない
  # (account/session フェーズは通るので「PAM 全体が無関係」ではない。効かせる
  # 場合の手順は nixos/sudo.nix の選択肢 (d) に記録してある)。
  #
  # ロック画面の PAM 配線(生成される text を nix eval で確認済み 2026-08-23):
  # - "kde"(パスワード経路)= howdy(11500)→ pam_unix。指紋は乗らない。
  #   howdy の顔スキャン(timeout 4 秒 = settings.video.timeout の既定値。
  #   nixpkgs モジュール定義で確認)が
  #   パスワード照合の前に直列で入るため、実機の前に誰もいない RDP からの
  #   解除は最大 4 秒待ってからパスワードが照合される。
  # - "kde-fingerprint"(fprintd 11400 → howdy 11500 → pam_unix)は
  #   kscreenlocker がパスワード経路と並行して使う指紋専用の別サービスで、
  #   指紋待ちがパスワード入力を塞ぐことはない。
  #
  # control = "sufficient": 既定の "required"(nixpkgs モジュール定義で確認)は
  # 「顔 AND パスワード」の
  # 2 要素になる。sufficient なら顔・指紋のどれか 1 つで通り、失敗すれば
  # パスワードに落ちる。上流の注意書きどおり顔認証は写真で騙されうるが、
  # このカメラは IR(可視光の印刷物が写らない)であり、受け入れる。
  #
  # 顔モデルは /var/lib/howdy/models(nixpkgs がパッチ済み)、指紋は
  # /var/lib/fprint に保存される。生体データなので repo には入れない =
  # 再インストール後は登録し直す。登録は本人が実機の前で 1 回:
  #   sudo linux-enable-ir-emitter configure   # IR エミッタの点灯設定(対話)
  #   sudo howdy add                           # 顔の登録
  #   fprintd-enroll                           # 指紋の登録
  services.howdy = {
    enable = true;
    control = "sufficient";
  };
  # 別の USB カメラ類を挿したまま起動すると /dev/videoN の番号はずれうる。
  # 症状(顔認証が常時失敗し、各認証点に 4 秒待ちだけ残る)が出たら
  # services.howdy.settings.video.device_path に /dev/v4l/by-id/ の安定パスを
  # 指定する。
  services.linux-enable-ir-emitter.enable = true; # device 既定 "video2" が実機と一致
  services.fprintd.enable = true;

  # system authentication の polkit policy と、browser extension が接続元を
  # 検証する setgid wrapper を system-wide に配置する。home.packages だけでは
  # どちらも生成されず、指紋 unlock と browser integration が失敗する。
  programs._1password-gui = {
    enable = true;
    polkitPolicyOwners = [ "shishi" ];
  };

  # krdp(RDP)は PAM サービス "login" を使う(journal の
  # pam_unix(login:account): setuid failed が krdp 由来であることを実測)。
  # login に howdy と fprintd が乗ると、RDP 接続のたびに顔スキャン(上記の
  # 4 秒)と指紋待ちを直列で消化してからパスワード照合へ進み、
  # 接続が遅くなるだけなので外す。TTY ログインも巻き添えで生体認証なしに
  # なるが、使っていないので許容。SSH は鍵認証で PAM の auth スタックを
  # 通らないため元から影響しない。
  security.pam.services.login.howdy.enable = false;
  security.pam.services.login.fprintAuth = false;

  programs.steam.enable = true;

  # pipewire は plasma6 が既に立てているが、rtkit が無いとリアルタイム優先度を
  # 取れない。負荷が高いときに音が途切れる側に倒れる。増えるのは
  # rtkit-daemon 1 本で、polkit は既に有効、firewall の口も増えない。
  security.rtkit.enable = true;

  systemd.user.services.rnnoise-microphone = {
    description = "Noise suppression for the internal microphone";
    wantedBy = [ "default.target" ];
    after = [ "pipewire.service" ];
    serviceConfig = {
      ExecStart = "${pkgs.pipewire}/bin/pipewire -c filter-chain.conf";
      ExecStartPost = configureRnnoiseMicrophone;
      Restart = "on-failure";
    };
    environment = {
      XDG_CONFIG_HOME = rnnoiseMicrophoneConfig;
      LADSPA_PATH = "${pkgs.rnnoise-plugin.ladspa}/lib/ladspa";
    };
  };

  # 初回インストールで nixos-anywhere --extra-files に渡した鍵は、tar が
  # --no-same-owner で展開されるため所有者が root になる(mode だけが保存される)。
  # ユーザーの存在有無とは無関係で、--chown home/shishi <uid>:<gid> で直すしかない。
  # その <uid> を宣言しないと activation が動的に割り当てるため、手順に書く数字を
  # 構成の側から裏付けられない。ずれた場合の症状は 2 通りで紛らわしい:
  # uid がずれると鍵は「uid 1000」(= shishi ではない id)の所有になり shishi から
  # 読めない。home がずれると chown が宛先を外し、鍵は root 所有のまま別の場所に
  # 残る。どちらかを確かめるには ls -ln で数値 id を見る。
  users.users.shishi.uid = 1000;

  # 初回ログイン用のパスワード。値は repo に置かず、SSH / GPG 鍵と同じ
  # nixos-anywhere --extra-files の経路でインストール時に置く。
  #
  # mutableUsers = true なので、これが効くのはユーザーが新規に作られるときだけで、
  # 以後 passwd で変えた値は switch しても戻らない(update-users-groups.pl が
  # 既存ユーザーの shadow を上書きするのは mutableUsers = false のときだけ)。
  # つまり initialPassword と同じ役割で、値だけが public repo から出る。
  #
  # ファイルが無いと activation は警告を出して続行し、新規に作られた
  # ユーザーの shadow は `!` になる(実測: passwd -S が L)。既知の文字列が
  # 残るよりは安全側だが、**どのパスワードも通らないので autoLogin で上がった
  # セッションのロックを解除できず、コンソールからも入れない**。
  # 復旧は SSH 鍵で入って `sudo passwd shishi`(sudo.nix によりパスワード不要)。
  # 手順書との対応は flake/checks.nix の install-keys-contract が固定する。
  users.users.shishi.hashedPasswordFile = "/var/lib/secrets/shishi-password-hash";

  # KRdp は動作中の KWin セッションに寄生するため、セッションが無い時間帯は
  # 遠隔から入れない。この機体は常にモニタを持つノート PC 型なので、
  # 画面を常時立ち上げたままにして遠隔の入口を確保する。
  #
  # **外している側**: LUKS が TPM で自動解錠される構成では、SDDM のログイン画面が
  # 起動後に残る唯一の資格情報要求点である。autoLogin はそれを消すため、
  # 持ち出された機体は電源を入れるだけでデスクトップが出ることになる。
  # 消したぶんは home 側の programs.plasma.kscreenlocker の
  # lockOnStartup と passwordRequired が戻す。**autoLogin をここで有効にする
  # 以上、あちらは外せない。** 片方だけ消すと、起動もログインも RDP も
  # 成功したまま、物理アクセスに対する認証だけが 0 個になる。
  #
  # **この対は check で固定していない。** autoLogin を触るときは手で両方を見る。
  # ロックが掛からなかったことは systemd にも journal にも残らないので、
  # 気づく手段は画面を見るか、`busctl --user call org.kde.screensaver
  # /ScreenSaver org.freedesktop.ScreenSaver GetActive` を叩くことだけである。
  #
  # pam_kwallet はログインパスワードから鍵を導出するため autoLogin とは
  # 両立しない。セッション開始直後の kwalletd6 はバス上で activatable のまま
  # である(実測)。ロック解除で開くかどうかは測っていない。
  services.displayManager.autoLogin = {
    enable = true;
    user = "shishi";
  };

  # RDP から見えているのは autoLogin で上がったセッションであり、そこで
  # ログアウトすると krdpserver も一緒に落ちる(PartOf=plasma-workspace.target)。
  # relogin が偽だと SDDM はグリーターで止まり、遠隔からは二度と入れない。
  # 「ログアウトしないこと」を手順で守らせる代わりに、構成で戻す。
  services.displayManager.sddm.autoLogin.relogin = true;

  # nh は NixOS 側 programs.nh を使う
  # (HM 側 programs.nh は有効にしない — nh home の第 2 適用経路防止)
  programs.nh = {
    enable = true;
    flake = "/home/shishi/dev/src/github.com/shishi/nix-config";
    clean = {
      enable = true;
      dates = "weekly";
      extraArgs = "--keep 5 --keep-since 4d";
    };
  };

  home-manager = {
    useGlobalPkgs = true;
    useUserPackages = true;
    # 共有 home/ は inputs に依存(nix-index-database 等)— 渡し忘れは即ビルド失敗
    extraSpecialArgs = { inherit inputs; };
    users.shishi = {
      imports = [
        ../../home
        ../../home/optional/skk
        ../../home/optional/gui
        ../../home/optional/agy-safety-hook.nix
        ./heeler-host-helper.nix
      ];
      my.desktopSession = desktop;
      my.skk.enable = true;
      programs.opencode = {
        enable = true;
        settings.model = "opencode/muse-ember-1.1-free";
      };
      # Antigravity の PreToolUse で高リスクの操作だけを判定役へ回す。
      # 判定役は既存の permission-judge と同じ claude -p (sonnet)。
      # openai-http へ切り替えるときは openwhispr の llama-server (127.0.0.1:8179) を使う。
      my.agySafetyHook = {
        enable = true;
        judgeBackend = "claude-cli";
        judgeModel = "sonnet";
        localEndpoint = "http://127.0.0.1:8179/v1/chat/completions";
      };
    };
  };

  # DE 不一致の防御(単一真実からの導出が壊された場合に備える)
  assertions = [
    {
      assertion = config.home-manager.users.shishi.my.desktopSession == desktop;
      message = "jupiter: HM desktopSession must match the host desktop variable";
    }
  ];
}
