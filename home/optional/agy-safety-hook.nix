{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.my.agySafetyHook;
in
{
  options.my.agySafetyHook = {
    enable = lib.mkEnableOption "the agy-safety-hook PreToolUse safety hook for the Antigravity CLI";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ../../pkgs/agy-safety-hook { };
      defaultText = lib.literalExpression "pkgs.callPackage ../../pkgs/agy-safety-hook { }";
      description = "agy-safety-hook のパッケージ";
    };

    judgeBackend = lib.mkOption {
      type = lib.types.enum [
        "claude-cli"
        "openai-http"
        "disabled"
      ];
      default = "claude-cli";
      description = ''
        高リスクの操作を判定する役。claude-cli は `claude -p`、openai-http は
        localEndpoint の OpenAI 互換 API。disabled は判定役を呼ばず onJudgeError の判定を返す。
      '';
    };

    judgeModel = lib.mkOption {
      type = lib.types.str;
      default = "sonnet";
      description = "判定役のモデル名 (claude-cli なら sonnet・haiku など、openai-http ならサーバーのモデル名)";
    };

    localEndpoint = lib.mkOption {
      type = lib.types.str;
      default = "http://127.0.0.1:8179/v1/chat/completions";
      description = "judgeBackend = openai-http のときの /v1/chat/completions の URL";
    };

    onJudgeError = lib.mkOption {
      type = lib.types.enum [
        "ask"
        "deny"
      ];
      default = "ask";
      description = "判定役が失敗・時間切れになったときの判定。ask を Antigravity へどう返すかは askDecision で決まる";
    };

    askDecision = lib.mkOption {
      type = lib.types.enum [
        "deny"
        "force_ask"
      ];
      default = "deny";
      description = ''
        判定が ask のときに Antigravity へ返す値。ask には次の 2 つがある。
        - 判定役の ASK: deny なら実行を止め、利用者の明示の承認を得てから再実行するようエージェントへ理由で伝える。
        - fail_safe (onJudgeError = "ask" のときに、判定役が失敗・時間切れになった場合と judgeBackend = "disabled" の場合):
          deny なら実行を止め、承認しても通らないので判定役を直すまで再実行しないようエージェントへ理由で伝える。
        agy 1.5.24 は toolPermission = "always-proceed" のとき force_ask を確認なしに実行するため、
        既定は deny。force_ask は Antigravity が利用者に確認を出す設定でだけ使う。
      '';
    };

    judgeTimeoutSeconds = lib.mkOption {
      type = lib.types.ints.positive;
      default = 75;
      description = "判定役を待つ上限 (秒)。Antigravity の hooks.json の timeout はこれより長くする";
    };

    extraProtectedPaths = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "~/.agent-shared/hooks" ];
      description = ''
        書き換え・削除を safety_bypass として判定役へ回すパス (前方一致、~ はホーム)。
        エージェントのフック登録の hooks.json (.agents・.claude・.codex・.gemini・.antigravity・antigravity の直下、
        ~/.gemini の下、.claude・.codex・.agents・~/.gemini/config の plugins の下)・action-policy.json・
        このフックの設定ディレクトリは既定で保護する。これらの祖先と個別の plugin のディレクトリの削除・移動と、
        git checkout・git restore での復元も回す。
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [ cfg.package ];

    xdg.configFile."agy-safety-hook/config.json".text = builtins.toJSON {
      enabled = true;
      policy_version = "1";
      judge = {
        backend = cfg.judgeBackend;
        model = cfg.judgeModel;
        claude_bin = "claude";
        endpoint = cfg.localEndpoint;
        timeout_seconds = cfg.judgeTimeoutSeconds;
        on_error = cfg.onJudgeError;
      };
      cache = {
        enabled = true;
        ttl_seconds = 3600;
        dir = "";
        cacheable_categories = [
          "management_access_loss"
          "out_of_scope_remote_destructive"
        ];
      };
      log = {
        path = "";
        max_bytes = 5 * 1024 * 1024;
      };
      protected_paths = cfg.extraProtectedPaths;
      antigravity.ask_decision = cfg.askDecision;
    };
  };
}
