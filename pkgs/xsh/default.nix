{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  tag = "v0.2.4";
  sha256 = "8adf0c9943af6693a16ee06a3ce3264bda884a414ea59e5829b76bac10723770";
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
