{ config, ... }:
{
  virtualisation.oci-containers.backend = "docker";
  virtualisation.oci-containers.containers.adguardhome-sync = {
    image = "ghcr.io/bakito/adguardhome-sync:v0.10.4@sha256:53300819d310796215f7cf2ced19ef0bbf536f543b8111f42c43f3348f56778b";
    cmd = [ "run" ];
    extraOptions = [ "--network=host" ];
    environmentFiles = [ config.sops.secrets."adguard-sync-env".path ];
    environment = {
      ORIGIN_URL = "http://127.0.0.1:3000";
      API_PORT = "0";
      CRON = "0 * * * *";
      RUN_ON_START = "true";
      FEATURES_DNS_ACCESS_LISTS = "false";
      FEATURES_DNS_SERVER_CONFIG = "false";
      FEATURES_DNS_REWRITES = "false";
      FEATURES_DHCP_SERVER_CONFIG = "false";
      FEATURES_DHCP_STATIC_LEASES = "false";
      FEATURES_GENERAL_SETTINGS = "true";
      FEATURES_PROTECTION_STATUS = "true";
      FEATURES_QUERY_LOG_CONFIG = "false";
      FEATURES_STATS_CONFIG = "false";
      FEATURES_CLIENT_SETTINGS = "false";
      FEATURES_SERVICES = "false";
      FEATURES_FILTERS_BLACKLIST = "true";
      FEATURES_FILTERS_WHITELIST = "true";
      FEATURES_FILTERS_USER_RULES = "true";
      FEATURES_THEME = "false";
      FEATURES_TLS_CONFIG = "false";
    };
  };
  systemd.services.docker-adguardhome-sync = {
    wants = [ "tailscaled-autoconnect.service" ];
    after = [
      "tailscaled-autoconnect.service"
      "adguardhome.service"
    ];
  };
}
