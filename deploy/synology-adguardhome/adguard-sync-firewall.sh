#!/bin/sh
set -eu

restrict_sync() {
    if ! /usr/bin/iptables -w -t mangle -C PREROUTING "$@"; then
        /usr/bin/iptables -w -t mangle -I PREROUTING 1 "$@"
    fi
}

restrict_sync -d 100.71.227.37/32 -p tcp --dport 3001 ! -i tailscale0 -j DROP
restrict_sync -d 100.71.227.37/32 -p tcp --dport 3001 ! -s 100.124.231.118/32 -j DROP
