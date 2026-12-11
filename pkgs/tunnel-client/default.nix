{
  lib,
  stdenvNoCC,
  fetchurl,
  unzip,
}:
let
  # Renovate が tag と配布物の SHA-256 を一緒に更新するので、この 2 行は隣接させて書く。
  tag = "v0.0.23";
  sha256 = "efec9415c4a565f569d93cb535782428bf53d0ec9566afbb80a352e8525c192f";
in
stdenvNoCC.mkDerivation {
  pname = "tunnel-client";
  version = lib.removePrefix "v" tag;
  src = fetchurl {
    url = "https://github.com/openai/tunnel-client/releases/download/${tag}/tunnel-client-${tag}-linux-amd64.zip";
    inherit sha256;
  };
  nativeBuildInputs = [ unzip ];
  dontUnpack = true;
  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    unzip -j "$src" '*tunnel-client' -d $out/bin
    chmod +x $out/bin/tunnel-client
    runHook postInstall
  '';
  meta = {
    description = "OpenAI private MCP tunnel client";
    homepage = "https://github.com/openai/tunnel-client";
    license = lib.licenses.asl20;
    platforms = [ "x86_64-linux" ];
    mainProgram = "tunnel-client";
  };
}
