{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  tag = "v1.9.0";
  sha256 = "7116cbf0095f142ed3c614aea80fb6738c917097038282fc30b0e30654d7c72c";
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
