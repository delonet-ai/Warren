#!/bin/sh
# Build private media outside Git. No account data is part of this archive.
set -eu
umask 077
project_dir="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
. "$project_dir/lib/common.sh"
WARREN_PAYLOAD_DIR=$project_dir/payload
[ "$#" -eq 3 ] || fail "Нужны каталог пакетов ARM64, исходники cisco-backend и новый закрытый каталог."
src=$(CDPATH= cd -- "$1" && pwd)
backend=$(CDPATH= cd -- "$2" && pwd)
mkdir -m 700 "$3"
out=$(CDPATH= cd -- "$3" && pwd)
case "$out/" in "$project_dir/.warren-dev/"*) : ;; "$project_dir/"*) fail "Используйте каталог вне Git." ;; esac
cp "$src/ubuntu-base-24.04.3-arm64.tgz" "$out/ubuntu.tgz"
for p in vpn posture; do
    cp "$src/cisco-secure-client-${p}_5.1.20.333_arm64.deb" "$out/$p.deb"
done
# Apply the Warren shutdown contract only to a disposable private build.
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R "$backend/." "$work/"
(
    cd "$work"
    patch -s -F 0 -p1 < "$project_dir/tools/vivpn-stop.patch"
    export GOWORK=off GOPROXY=off CGO_ENABLED=0
    go test ./cmd/vivpn-cisco-ui
    GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags='-s -w' -o "$out/cisco-ui" ./cmd/vivpn-cisco-ui
)
for f in warren-vivpn-rootfs warren-vivpn-prepare warren-vivpn-cisco.init warren-vivpn-network.init warren-vivpn-network; do
    warren_install_payload "$f" "$out/$f"
done
cp "$project_dir/assets/warren-vivpn-lxc.conf" "$out/lxc.conf"
chmod 600 "$out"/*
