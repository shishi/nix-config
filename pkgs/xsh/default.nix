{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  tag = "v0.2.3";
  sha256 = "0cd7bcb1f5c97ea04a72d648797da6d7996779c93d5c792b749930ecacfe3a35";
in
stdenvNoCC.mkDerivation {
  pname = "xsh";
  version = lib.removePrefix "v" tag;
  src = fetchurl {
    url = "https://github.com/benoitpetit/xsh/releases/download/${tag}/xsh-linux-amd64";
    inherit sha256;
  };
  dontUnpack = true;
  installPhase = ''
    runHook preInstall
    install -Dm755 "$src" "$out/bin/xsh"
    runHook postInstall
  '';
  meta = {
    description = "Command-line client and MCP server for X";
    homepage = "https://github.com/benoitpetit/xsh";
    license = lib.licenses.mit;
    platforms = [ "x86_64-linux" ];
    mainProgram = "xsh";
  };
}
