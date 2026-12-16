{
  appimageTools,
  fetchurl,
  lib,
}:
let
  tag = "2.3.2.2845";
  sha256 = "dec2f331f87a384eb7edaebb0cac00a2c147d02bbdd52983b0a3b2c226115546";
  tagParts = lib.splitString "." tag;
  assetVersion = "${lib.concatStringsSep "." (lib.init tagParts)}-${lib.last tagParts}";
in
appimageTools.wrapType2 (finalAttrs: {
  pname = "crosspaste";
  version = tag;
  src = fetchurl {
    url = "https://github.com/CrossPaste/crosspaste-desktop/releases/download/${tag}/crosspaste-${assetVersion}-amd64.AppImage";
    inherit sha256;
  };
  extraInstallCommands = ''
    install -Dm444 ${finalAttrs.contents}/com.crosspaste.desktop "$out/share/applications/com.crosspaste.desktop"
    cp -r ${finalAttrs.contents}/share/icons "$out/share/"
  '';
  meta = {
    description = "Cross-device clipboard synchronization";
    homepage = "https://crosspaste.com";
    license = lib.licenses.agpl3Only;
    platforms = [ "x86_64-linux" ];
    mainProgram = "crosspaste";
  };
})
