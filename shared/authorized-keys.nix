# shishi の SSH 公開鍵。**公開鍵なので public repo に置いてよい**
# (github.com/shishi.keys で既に公開されている)。秘密鍵は置かない。
#
# ここを唯一の真実にする。書き写した先が増えると、鍵を差し替えたときに
# 片方だけ直して自分を締め出す。導出先:
#   - nixos/users.nix       本体 sshd のログイン鍵
#   - hosts/jupiter         initrd SSH(command= を足して map する)
#
# 空リストにすると flake/checks.nix の boot-contract が
# initrd.ssh.authorizedKeys.nonEmpty で落ちる(鍵を空にして実測済み)。
[
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILarf1PUuzo6XLQNwnOf2IZeyCqXGxgNdrSJUjgbp/94"
  "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAACAQDAX1IDOKwgOsmsQiycgXHkULdSISwLxfrKOlqcWDJJZuJ7UMOB/ZkZ63JejqbWZ/tVXXsFOO5lD++dWT992qi7U5R/FJHmmHGyDKR2BseOeZ97Iv3rZbpWMQP7QKJL4rn8AfiQS39NUSIVoMdJ5qlrE+WqUc5BZjL++I1iJHuVAyynyObGeeiT5wN6+kbqSM2JwnWZ928Wbk/CY62wm+Gi+1bJuidHOIaZbd8eNAwIeV1rl6nNNU8dual/8vkNUlVxhzLtINlom6N2MoA301XB+pl/7HHAmR1NkEsv5r0bVLNUZYvmbiqKPaFl8j8Y4lhsJbaUrqX/Ql0FDi9mMSwmkkGKwcV0br2v/9A+I7MqPxl68vcuK4JgaadVUPDwEqTS66ChD1ftZsaWlxQ4IelwIESN+6IzVx8DqFWWhtiR/EtfC/ZR5c+6yaDpIpkkDXYS8aZiM/3jWAYjqBz3hFTtcUdY9lpVx2dCIfKQBO7edFcFPabtAY9Ez6XqYZu/SS57ttwACMzIOJQ8hXP9SthT+P2NIPWPdaoXDa1oKgKMIIr/zHkf/hhL3ZTke7jw37PqXXTKRQXHrXi4spuuEbTruAYW2CEMrZrGBj0U3IPGKYLvLh7mDPgCxE0Z307Na9yHB8OMdcIpZ4l58EV37k4tYirZTm+7oZnYh2nE7ZeYAw=="
]
