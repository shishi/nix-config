{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  tag = "v1.8.1";
  sha256 = "69ed119d794b772eaeab84e7384043a8557c3b336c7a1988284ad682549bb191";
in
stdenvNoCC.mkDerivation {
  pname = "agentgateway";
  version = lib.removePrefix "v" tag;
  src = fetchurl {
    url = "https://github.com/agentgateway/agentgateway/releases/download/${tag}/agentgateway-linux-amd64";
    inherit sha256;
  };
  dontUnpack = true;
  installPhase = ''
    runHook preInstall
    install -Dm755 "$src" "$out/bin/agentgateway"
    runHook postInstall
  '';
  meta = {
    description = "Gateway for MCP servers and AI agents";
    homepage = "https://github.com/agentgateway/agentgateway";
    license = lib.licenses.asl20;
    platforms = [ "x86_64-linux" ];
    mainProgram = "agentgateway";
  };
}
