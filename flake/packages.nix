{ inputs, ... }:
{
  perSystem =
    { pkgs, ... }:
    {
      packages = {
        inherit (pkgs) brave yaskkserv2;
        heeler-host-helper = pkgs.callPackage ../pkgs/heeler-host-helper { src = inputs.heeler; };
        tunnel-client = pkgs.callPackage ../pkgs/tunnel-client { };
        agentgateway = pkgs.callPackage ../pkgs/agentgateway { };
        crosspaste = pkgs.callPackage ../pkgs/crosspaste { };
        agy-safety-hook = pkgs.callPackage ../pkgs/agy-safety-hook { };
      };
    };
}
