# jupiter: LUKS2(TPM2 自動解錠はインストール後に systemd-cryptenroll で登録)
# + btrfs subvolume + zstd
{ ... }:
{
  disko.devices.disk.main = {
    type = "disk";
    # NVMe は 1 本だけの実機なので列挙順に依存しない。増設するなら
    # /dev/disk/by-id のパスへ切り替える
    device = "/dev/nvme0n1";
    content = {
      type = "gpt";
      partitions = {
        ESP = {
          size = "1G";
          type = "EF00";
          content = {
            type = "filesystem";
            format = "vfat";
            mountpoint = "/boot";
            mountOptions = [ "umask=0077" ];
          };
        };
        luks = {
          size = "100%";
          content = {
            type = "luks";
            name = "cryptroot";
            settings.allowDiscards = true;
            # initrd が TPM を見に行く口。これが無いと enroll だけしても解錠されない。
            # 封印する PCR は enroll 側で決める(runbook 参照)。
            settings.crypttabExtraOpts = [ "tpm2-device=auto" ];
            # nixos-anywhere の --disk-encryption-keys で渡すインストール専用の
            # パスワード。disko はトップレベルの passwordFile を非対話で読み、initrd へ渡さない。
            # settings.keyFile は initrd に伝播し、systemd-cryptsetup が LUKS2 ヘッダーの
            # TPM トークンを探さず、起動時に存在しないファイルを読んで解錠に失敗する。
            passwordFile = "/tmp/secret.key";
            # TPM2 enroll は初回起動後: sudo systemd-cryptenroll --tpm2-device=auto <dev>
            content = {
              type = "btrfs";
              extraArgs = [ "-f" ];
              subvolumes = {
                "@root" = {
                  mountpoint = "/";
                  mountOptions = [
                    "compress=zstd"
                    "noatime"
                  ];
                };
                "@home" = {
                  mountpoint = "/home";
                  mountOptions = [
                    "compress=zstd"
                    "noatime"
                  ];
                };
                "@nix" = {
                  mountpoint = "/nix";
                  mountOptions = [
                    "compress=zstd"
                    "noatime"
                  ];
                };
                "@swap" = {
                  mountpoint = "/.swap";
                  swap.swapfile.size = "16G";
                };
              };
            };
          };
        };
      };
    };
  };
}
