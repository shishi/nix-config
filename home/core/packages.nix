{ pkgs, inputs, ... }:
{
  home.packages = with pkgs; [
    _1password-cli
    bat
    bind.dnsutils
    bottom
    bun
    curl
    # deno
    emacs
    eza
    fd
    fish
    fish-lsp
    fzf
    gh
    git
    git-wt
    gitleaks
    gnupg
    jq
    leaf-markdown-viewer
    less
    llm-agents.antigravity-cli
    llm-agents.claude-code
    llm-agents.codex
    llm-agents.herdr-core
    llm-agents.hunk
    lua-language-server
    luajit
    neovim # 上流 nightly の配布 package
    p7zip
    pass
    ghq
    pkg-config
    prettier
    pyright
    rclone
    ripgrep
    shfmt
    sops
    stylua
    tailscale
    tree-sitter
    typescript-language-server
    unar
    unzip
    uv
    vim
    wget
    xclip
    xsel
    yq
    zip
    zoxide

    # デバッガ
    gdb
    lldb

    # fonts
    noto-fonts
    noto-fonts-cjk-sans
    noto-fonts-cjk-serif
    noto-fonts-color-emoji
    udev-gothic
    udev-gothic-nf

    # 言語ランタイム
    # ruby はプロジェクト側(.ruby-version 追従)と供給元を揃えるため nixpkgs-ruby から。
    # "ruby-3.4" は 3.4 系の最新パッチを指す(旧 pkgs.ruby_3_4 と同じ粒度)
    inputs.nixpkgs-ruby.packages.${pkgs.stdenv.hostPlatform.system}."ruby-3.4"
    nodejs_24
    python314
    go
    clang

    # DB
    mysql84
    libmysqlclient
    postgresql
    postgresql.dev
    sqlite
    sqlite.dev
  ];
}
