{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  tag = "v0.2.2";
  sha256 = "732da1be41da761a7a1b3b41026e069fbc58932c8c1533a793d0845df3e62eae";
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
