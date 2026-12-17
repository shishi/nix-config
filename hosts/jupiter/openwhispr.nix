{
  config,
  lib,
  pkgs,
  utils,
  ...
}:
let
  models = [
    {
      name = "whisper.bin";
      url = "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/ggml-large-v3-q5_0.bin";
      sha256 = "d75795ecff3f83b5faa89d1900604ad8c780abd5739fae406de19f23ecd98ad1";
    }
    {
      name = "cleanup.gguf";
      url = "https://huggingface.co/unsloth/Qwen3.5-9B-MTP-GGUF/resolve/9716a636ee4bddc3fed678220b7a33dd2a4160ae/Qwen3.5-9B-Q4_K_M.gguf";
      sha256 = "e8dd94817e95d6c0939102049d068418269978377b13616c4726235e232841fe";
    }
    {
      name = "mmproj.gguf";
      url = "https://huggingface.co/unsloth/Qwen3.5-9B-MTP-GGUF/resolve/9716a636ee4bddc3fed678220b7a33dd2a4160ae/mmproj-BF16.gguf";
      sha256 = "73c90471c349fec797f3969b59249259318ee3fa855a684da7ef35a46f063a9e";
    }
  ];
  generation = builtins.hashString "sha256" (builtins.toJSON models);
  stateDirectory = "/var/lib/openwhispr-models";
  modelDirectory = "${stateDirectory}/${generation}";
  # モデルのバイト列を closure に入れると、システム用の公開キャッシュにも配布される。
  manifest =
    (pkgs.writeText "openwhispr-models.json" (builtins.toJSON { inherit generation models; }))
    // {
      inherit models;
    };
  prepare = pkgs.writeShellApplication {
    name = "openwhispr-prepare-models";
    runtimeInputs = with pkgs; [
      coreutils
      curl
      jq
    ];
    text = ''
      exec ${pkgs.bash}/bin/bash ${../../scripts/openwhispr-models.sh} ${manifest} ${stateDirectory}
    '';
  };
  readinessSeconds = 10 * 60;
  ready = pkgs.writeShellApplication {
    name = "openwhispr-ready";
    runtimeInputs = with pkgs; [
      coreutils
      curl
      jq
    ];
    text = ''
      endpoint=$1
      deadline=$((SECONDS + ${toString readinessSeconds}))
      until response=$(curl --fail --silent --show-error --max-time 5 "$endpoint" 2>/dev/null) &&
        jq -e '.status == "ok"' <<< "$response" >/dev/null; do
        if (( SECONDS >= deadline )); then
          echo "OpenWhispr did not become ready at $endpoint within ${toString readinessSeconds} seconds." >&2
          exit 1
        fi
        sleep 1
      done
    '';
  };
  whisper = pkgs.whisper-cpp-vulkan;
  cleanup = pkgs.llama-cpp.override { vulkanSupport = true; };
  cleanupWarmup = pkgs.writeText "openwhispr-cleanup-warmup.json" (
    builtins.toJSON {
      model = "qwen35";
      messages = [
        {
          role = "system";
          content = "日本語の音声入力に句読点を補い、整形した本文だけを返してください。";
        }
        {
          role = "user";
          content = "今日は朝からよく晴れています図書館へ行く前に返却する本をまとめてください駅の北口から歩いて十分ほどで到着します開館時間は午前九時から午後六時までです入口の右側に返却用の箱があります読み終えた本を返したら次に借りたい本を探してください二階には旅行の本と地図があります読みたい本が貸し出し中なら受付で予約できます帰りは公園を通って駅へ向かいます";
        }
      ];
      temperature = 0;
      max_tokens = 16;
    }
  );
  inferenceServices = [
    "openwhispr-whisper.service"
    "openwhispr-cleanup.service"
  ];
  inference = {
    wantedBy = [ "multi-user.target" ];
    # Requires は失敗した準備の再起動待ちまで再始動し、再試行間隔を迂回する。
    unitConfig.Requisite = [ "openwhispr-models.service" ];
    after = [ "openwhispr-models.service" ];
    preStart = lib.concatMapStringsSep "\n" (model: "test -r ${modelDirectory}/${model.name}") models;
    serviceConfig = {
      User = "openwhispr";
      Group = "openwhispr";
      Restart = "on-failure";
      RestartSec = "5s";
      TimeoutStartSec = "${toString ((readinessSeconds / 60) + 1)}min";
      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      UMask = "0077";
    };
  };
in
{
  system.build.openwhisprModelManifest = manifest;
  hardware.graphics.enable = true;
  users.groups.openwhispr = { };
  users.users.openwhispr = {
    isSystemUser = true;
    group = "openwhispr";
    extraGroups = [ "render" ];
  };
  systemd.tmpfiles.rules = [ "d /var/lib/openwhispr-model-import 0700 root root -" ];
  systemd.services = {
    openwhispr-models = {
      description = "Prepare verified OpenWhispr models";
      stopIfChanged = false;
      wantedBy = [ "multi-user.target" ];
      wants = inferenceServices ++ [ "network-online.target" ];
      after = [ "network-online.target" ];
      environment.SSL_CERT_FILE = "${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt";
      unitConfig.StartLimitIntervalSec = 0;
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        User = "root";
        Group = "openwhispr";
        StateDirectory = "openwhispr-models";
        StateDirectoryMode = "0750";
        UMask = "0027";
        ExecStart = lib.getExe prepare;
        Restart = "on-failure";
        RestartSec = "30s";
        RestartPreventExitStatus = [ 65 ];
        TimeoutStartSec = "2h";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
      };
    };
    openwhispr-whisper = lib.recursiveUpdate inference {
      description = "OpenWhispr transcription with Whisper Large Q5";
      serviceConfig = {
        RuntimeDirectory = "openwhispr-whisper";
        RuntimeDirectoryMode = "0700";
        ExecStart = "${whisper}/bin/whisper-server --host 127.0.0.1 --port 8178 --model ${modelDirectory}/whisper.bin --language auto --convert --tmp-dir /run/openwhispr-whisper --inference-path /v1/audio/transcriptions";
        ExecStartPost = "${lib.getExe ready} http://127.0.0.1:8178/health";
      };
    };
    openwhispr-cleanup = lib.recursiveUpdate inference {
      description = "OpenWhispr cleanup and chat with Qwen3.5 9B";
      serviceConfig = {
        ExecStart =
          "${cleanup}/bin/llama-server --host 127.0.0.1 --port 8179 --model ${modelDirectory}/cleanup.gguf --mmproj ${modelDirectory}/mmproj.gguf --alias qwen35,gemma-4-e4b --parallel 1 --ctx-size 32768 --gpu-layers auto --sleep-idle-seconds -1 --spec-type draft-mtp --spec-draft-n-min 0 --spec-draft-n-max 6 -fa on --jinja --chat-template-kwargs "
          + utils.escapeSystemdExecArg (builtins.toJSON { enable_thinking = false; });
        ExecStartPost = [
          "${lib.getExe ready} http://127.0.0.1:8179/health"
          "-${lib.getExe pkgs.curl} --silent --show-error --fail --max-time 30 --output /dev/null --json @${cleanupWarmup} http://127.0.0.1:8179/v1/chat/completions"
        ];
      };
    };
    openwhispr-serve = {
      description = "Publish OpenWhispr through its Tailscale Service";
      wantedBy = [ "multi-user.target" ];
      requires = [ "tailscaled.service" ];
      wants = [ "tailscaled-autoconnect.service" ];
      after = [
        "tailscaled.service"
        "tailscaled-autoconnect.service"
      ];
      path = [ config.services.tailscale.package ];
      unitConfig.StartLimitIntervalSec = 0;
      script = ''
        tailscale serve --yes --service=svc:openwhispr --https=443 --set-path=/stt http://127.0.0.1:8178
        tailscale serve --yes --service=svc:openwhispr --https=443 --set-path=/llm http://127.0.0.1:8179
      '';
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStopPost = "${config.services.tailscale.package}/bin/tailscale serve clear svc:openwhispr";
        Restart = "on-failure";
        RestartSec = "30s";
        TimeoutStartSec = "60s";
      };
    };
    tailscaled.wants = [ "openwhispr-serve.service" ];
  };
}
