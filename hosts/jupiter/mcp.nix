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
      name = "work";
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
  agentgateway = pkgs.callPackage ../../pkgs/agentgateway { };
  slate = config.systemd.services.slate.environment;
  gatewayUpstreams = [
    "slate.service"
    "xsh-mcp.service"
  ];
  gatewayPort = 18190;
  readinessAddr = "127.0.0.1:18191";
  gatewayConfig = pkgs.writeText "mcp-gateway.json" (
    builtins.toJSON {
      config = {
        adminAddr = "off";
        statsAddr = "off";
        inherit readinessAddr;
      };
      gateways.default = {
        bindAddress = "127.0.0.1";
        port = gatewayPort;
      };
      mcp = {
        gateways = [ "default" ];
        prefixMode = "always";
        failureMode = "failOpen";
        policies.timeout.backendRequestTimeout = "60s";
        targets = [
          {
            name = "slate";
            mcp = {
              host = "127.0.0.1";
              port = lib.toInt slate.PORT;
              path = "/mcp";
            };
            policies.requestHeaderModifier.set.Host = lib.removePrefix "https://" slate.SLATE_ALLOWED_ORIGIN;
          }
          {
            name = "xsh";
            mcp = {
              host = "127.0.0.1";
              port = lib.toInt xshPort;
              path = "/mcp";
            };
          }
        ];
      };
    }
  );
  tunnelArgs = "--config %d/config --control-plane.api-key=file:%d/api-key --mcp.server-url=url=http://127.0.0.1:${toString gatewayPort}/mcp,channel=main --mcp.oauth-discovery=disabled";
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
        systemd.services.mcp-gateway = {
          description = "Loopback gateway for MCP servers";
          wantedBy = [ "multi-user.target" ];
          wants = gatewayUpstreams;
          after = gatewayUpstreams;
          path = [
            pkgs.coreutils
            pkgs.curl
          ];
          environment.MCP_GATEWAY_CONFIG = gatewayConfig;
          script = ''
            SESSION_KEY="$(${pkgs.openssl}/bin/openssl rand -hex 32)"
            export SESSION_KEY
            exec ${lib.getExe agentgateway} -f "$MCP_GATEWAY_CONFIG"
          '';
          postStart = ''
            for attempt in $(seq 1 60); do
              if curl --fail --silent --max-time 1 http://${readinessAddr}/healthz/ready >/dev/null; then
                exit 0
              fi
              sleep 1
            done
            echo "MCP gateway did not become ready at ${readinessAddr}" >&2
            exit 1
          '';
          serviceConfig = {
            DynamicUser = true;
            NoNewPrivileges = true;
            PrivateTmp = true;
            PrivateDevices = true;
            ProtectSystem = "strict";
            ProtectHome = true;
            ProtectProc = "invisible";
            ProtectKernelTunables = true;
            ProtectKernelModules = true;
            ProtectControlGroups = true;
            RestrictSUIDSGID = true;
            CapabilityBoundingSet = "";
            IPAddressDeny = "any";
            IPAddressAllow = "localhost";
            UMask = "0077";
            Restart = "on-failure";
            RestartSec = "5s";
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
        sops.secrets = {
          "${tunnel.apiKey}" = {
            restartUnits = [ "openai-mcp-tunnel-${tunnel.name}.service" ];
          };
          "${tunnel.configKey}" = {
            restartUnits = [ "openai-mcp-tunnel-${tunnel.name}.service" ];
          };
        };
        systemd.services."openai-mcp-tunnel-${tunnel.name}" = {
          description = "OpenAI MCP tunnel (${tunnel.name})";
          wantedBy = [ "multi-user.target" ];
          wants = [
            "network-online.target"
            "mcp-gateway.service"
          ];
          after = [
            "network-online.target"
            "mcp-gateway.service"
          ];
          serviceConfig = {
            ExecStartPre = "${lib.getExe package} doctor ${tunnelArgs} --explain";
            ExecStart = "${lib.getExe package} run ${tunnelArgs}";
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
