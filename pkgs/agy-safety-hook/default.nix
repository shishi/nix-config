{
  lib,
  buildGoModule,
  git,
}:
buildGoModule {
  pname = "agy-safety-hook";
  version = "0.1.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      ./cmd
      ./internal
    ];
  };
  # 標準ライブラリだけを使う
  vendorHash = null;
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
  ];
  doCheck = true;
  # 作業ツリーに変更が無ければ判定役を省く経路を、実際の git で試すテストがある
  nativeCheckInputs = [ git ];
  meta = {
    description = "Three-stage PreToolUse safety hook for the Antigravity CLI";
    platforms = lib.platforms.linux;
    mainProgram = "agy-safety-hook";
  };
}
