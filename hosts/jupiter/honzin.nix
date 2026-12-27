{
  config,
  lib,
  pkgs,
  ...
}:
let
  # flake の入力にすると CI から repo が見えず評価に失敗するため、Slate と同じく文字列のパスで持つ。
  # 作業中の変更を配備に混ぜないよう、作業ツリーではなく master の commit から組み立てる。
  flakeRef = "git+file:///home/shishi/dev/src/github.com/shishi/honzin?ref=master#honzin";
  bookDirectory = "/mnt/mars/shishi/book";
  buildDirectory = "/var/lib/honzin-build";
  dataDirectory = "/var/lib/honzin";
  port = "8390";
  honzinUpdate = pkgs.writeShellApplication {
    name = "honzin-update";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.findutils
      pkgs.systemd
    ];
    text = builtins.readFile ../../scripts/honzin-update.sh;
  };
in
{
  environment.systemPackages = [ honzinUpdate ];

  # honzin-update は current と previous を普通のリンクで付け替えるので、指す先を Nix に消されないよう固定で登録する。
  systemd.tmpfiles.rules = [
    "L+ /nix/var/nix/gcroots/honzin-current - - - - ${buildDirectory}/current"
    "L+ /nix/var/nix/gcroots/honzin-previous - - - - ${buildDirectory}/previous"
  ];

  # 結果を candidate に置くだけで、動いている版は替えない。切り替えは honzin-update が行う。
  systemd.services.honzin-build = {
    description = "Build honzin from the master branch";
    path = [ config.nix.package ];
    environment.XDG_CACHE_HOME = "/var/cache/honzin-build";
    script = ''
      nix build --no-update-lock-file --print-out-paths \
        --out-link ${buildDirectory}/candidate ${lib.escapeShellArg flakeRef}
    '';
    serviceConfig = {
      Type = "oneshot";
      User = "shishi";
      Group = "users";
      WorkingDirectory = "/";
      TimeoutStartSec = "15min";
      CacheDirectory = "honzin-build";
      StateDirectory = "honzin-build";
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectSystem = "strict";
      ProtectHome = "read-only";
    };
  };

  systemd.services.honzin = {
    description = "honzin reading server";
    wantedBy = [ "multi-user.target" ];
    wants = [
      "network-online.target"
      "tailscaled-autoconnect.service"
      "mnt-mars-shishi.automount"
    ];
    after = [
      "network-online.target"
      "tailscaled-autoconnect.service"
      "mnt-mars-shishi.automount"
    ];
    unitConfig = {
      # NAS が戻るまで 30 秒おきに起動をやり直し続ける。
      StartLimitIntervalSec = 0;
      # 初回の honzin-update の前は、失敗ではなく条件を満たさないとして起動しない。
      ConditionPathExists = "${buildDirectory}/current/bin/honzin";
    };
    path = [ pkgs.curl ];
    environment = {
      HONZIN_BOOK_DIRS = "/srv/honzin-books";
      HONZIN_DATA_DIR = dataDirectory;
      HONZIN_HOST = "127.0.0.1";
      HONZIN_PORT = port;
    };
    postStart = ''
      for attempt in $(seq 1 60); do
        if curl --fail --silent --max-time 1 http://127.0.0.1:${port}/api/health >/dev/null; then
          exit 0
        fi
        # 本体が終わっても systemd はこの待ちが終わるまで起動中のままでやり直さないので、残りを待たずに失敗で終わる。
        if ! kill -0 "$MAINPID" 2>/dev/null; then
          echo "honzin exited before becoming ready" >&2
          exit 1
        fi
        sleep 1
      done
      echo "honzin did not become ready: http://127.0.0.1:${port}/api/health" >&2
      exit 1
    '';
    serviceConfig = {
      Type = "exec";
      # NAS のマウントは uid 1000 にしか読めないため、専用のユーザーは使えない。
      User = "shishi";
      Group = "users";
      WorkingDirectory = "/";
      ExecStart = "${buildDirectory}/current/bin/honzin";
      StateDirectory = "honzin";
      Restart = "on-failure";
      RestartSec = "30s";
      TimeoutStartSec = "90s";
      TimeoutStopSec = "60s";
      UMask = "0077";
      NoNewPrivileges = true;
      PrivateTmp = true;
      PrivateDevices = true;
      ProtectSystem = "strict";
      # shishi の権限で動くので、ホーム・秘密・NAS のほかの場所を見せず、本のフォルダだけを読み取り専用で見せる。
      ProtectHome = true;
      TemporaryFileSystem = [ "/mnt:ro" ];
      BindReadOnlyPaths = [ "${bookDirectory}:/srv/honzin-books" ];
      InaccessiblePaths = [
        "-/run/secrets"
        "-/run/user"
        "-/run/docker.sock"
      ];
      ProtectProc = "invisible";
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectKernelLogs = true;
      ProtectControlGroups = true;
      RestrictSUIDSGID = true;
      CapabilityBoundingSet = "";
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_INET"
        "AF_INET6"
      ];
      # 外へは接続しない。NAS の読み取りはカーネルの CIFS が行うので、この制限を受けない。
      IPAddressDeny = "any";
      IPAddressAllow = "localhost";
    };
  };

  systemd.services.honzin-serve = {
    description = "Publish honzin through a Tailscale Service";
    wantedBy = [ "multi-user.target" ];
    requires = [ "tailscaled.service" ];
    wants = [ "tailscaled-autoconnect.service" ];
    after = [
      "tailscaled.service"
      "tailscaled-autoconnect.service"
    ];
    unitConfig.StartLimitIntervalSec = 0;
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = "${lib.getExe config.services.tailscale.package} serve --yes --service=svc:honzin --https=443 http://127.0.0.1:${port}";
      ExecStop = "${lib.getExe config.services.tailscale.package} serve clear svc:honzin";
      Restart = "on-failure";
      RestartSec = "30s";
      TimeoutStartSec = "60s";
    };
  };
}
