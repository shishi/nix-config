{
  config,
  lib,
  pkgs,
  ...
}:
let
  encryptedRuntime = "\n" + builtins.readFile config.sops.defaultSopsFile;
  tunnels = [
    {
      name = "slate";
      apiKey = "openai-mcp-api-key";
      configKey = "openai-mcp-slate-config";
    }
    {
      name = "secondary";
      apiKey = "openai-mcp-secondary-api-key";
      configKey = "openai-mcp-secondary-config";
    }
  ];
  configured =
    tunnel:
    lib.hasInfix "\n${tunnel.apiKey}:" encryptedRuntime
    && lib.hasInfix "\n${tunnel.configKey}:" encryptedRuntime;
  package = pkgs.callPackage ../../pkgs/tunnel-client { };
  xsh = pkgs.callPackage ../../pkgs/xsh { };
  xshPort = "8180";
in
{
  config = lib.mkMerge (
    [
      {
        environment.systemPackages = [ xsh ];
        systemd.services.xsh-mcp = {
          description = "X MCP server over HTTP";
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            ExecStart = "${lib.getExe pkgs.mcp-proxy} --host 127.0.0.1 --port ${xshPort} -e XSH_CONFIG_DIR /var/lib/xsh-mcp -- ${lib.getExe xsh} mcp";
            DynamicUser = true;
            StateDirectory = "xsh-mcp";
            StateDirectoryMode = "0700";
            WorkingDirectory = "/var/lib/xsh-mcp";
            ProtectHome = true;
            ProtectSystem = "strict";
            PrivateTmp = true;
            UMask = "0077";
            Restart = "on-failure";
          };
        };
        systemd.services.xsh-serve = {
          description = "Publish the X MCP server through Tailscale";
          wantedBy = [ "multi-user.target" ];
          wants = [ "tailscaled-autoconnect.service" ];
          after = [
            "tailscaled-autoconnect.service"
            "tailscaled.service"
            "xsh-mcp.service"
          ];
          requires = [
            "tailscaled.service"
            "xsh-mcp.service"
          ];
          serviceConfig = {
            Type = "oneshot";
            RemainAfterExit = true;
            ExecStart = "${lib.getExe config.services.tailscale.package} serve --yes --service=svc:xsh --https=443 http://127.0.0.1:${xshPort}";
            ExecStop = "${lib.getExe config.services.tailscale.package} serve clear svc:xsh";
            Restart = "on-failure";
            RestartSec = "15s";
          };
        };
        warnings =
          lib.optional (!(configured (builtins.head tunnels)))
            "Slate MCP tunnel is not configured. Run nix run .#jupiter-secrets in nix-config, then rebuild jupiter.";
      }
    ]
    ++ map (
      tunnel:
      lib.mkIf (configured tunnel) {
        services.tailscale.enable = true;
        sops.secrets = {
          "${tunnel.apiKey}" = {
            restartUnits = [ "openai-mcp-tunnel-${tunnel.name}.service" ];
          };
          "${tunnel.configKey}" = {
            restartUnits = [ "openai-mcp-tunnel-${tunnel.name}.service" ];
          };
        };
        systemd.services."openai-mcp-tunnel-${tunnel.name}" = {
          description = "Slate private OpenAI MCP tunnel";
          wantedBy = [ "multi-user.target" ];
          wants = [
            "network-online.target"
            "tailscaled-autoconnect.service"
            "slate.service"
            "slate-serve.service"
          ];
          requires = [ "tailscaled.service" ];
          # doctor in ExecStartPre fails on the 502 returned while Slate is still starting.
          after = [
            "network-online.target"
            "tailscaled.service"
            "tailscaled-autoconnect.service"
            "slate.service"
            "slate-serve.service"
          ];
          serviceConfig = {
            ExecStartPre = "${lib.getExe package} doctor --config %d/config --control-plane.api-key=file:%d/api-key --explain";
            ExecStart = "${lib.getExe package} run --config %d/config --control-plane.api-key=file:%d/api-key";
            LoadCredential = [
              "api-key:${config.sops.secrets.${tunnel.apiKey}.path}"
              "config:${config.sops.secrets.${tunnel.configKey}.path}"
            ];
            DynamicUser = true;
            Restart = "on-failure";
            RestartSec = "5s";
            UMask = "0077";
            NoNewPrivileges = true;
            PrivateTmp = true;
            ProtectHome = true;
            ProtectSystem = "strict";
          };
        };
      }
    ) tunnels
  );

}
