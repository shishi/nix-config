{ ... }:
let
  aliases = {
    ll = "ls -la";
    n = "nvim";
    g = "git";
    gs = "git status -sb";
    gco = "git checkout";
    gci = "git commit -m";
    gcia = "git commit --amend";
    gl = "git log --graph --decorate --name-status";
    gg = "git grep";
    gd = "git diff";
    ga = "git add";
    gb = "git branch";
    gP = "git push";
    gPf = "git push --force-with-lease";
    gPF = "git push --force";
    gp = "git pull";
    gr = "git rebase";
    grc = "git rebase --continue";
    gra = "git rebase --abort";
    gm = "git merge";
    gmc = "git merge --continue";
    gma = "git merge --abort";
    gcl = "git clean --force";
  };
in
{
  programs.bash = {
    enable = true;
    initExtra = ''
      if [[ ! "$PATH" =~ "$HOME/.local/bin" ]]; then
        export PATH="$HOME/.local/bin:$PATH"
      fi
    '';
    shellAliases = aliases;
  };

  # fish の PATH・環境変数・略語は dotfiles の config.fish が管理する。
  # ここから設定すると、config.fish の値を上書きする。
}
