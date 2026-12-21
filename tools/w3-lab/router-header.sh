#!/bin/sh
# The release builder appends the verified kit as a gzip archive.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
[ "$#" = 1 ] && [ -n "$1" ] || { echo 'Укажите проверенный LAN MAC тестового R5S.' >&2; exit 2; }
[ "$(id -u)" = 0 ] && [ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s ] &&
  [ "$(cat /sys/class/net/br-lan/address)" = "$1" ] || { echo 'Плата не совпала.' >&2; exit 1; }
scratch=$(mktemp -d /tmp/warren-first.XXXXXX)
trap 'rm -rf "$scratch"' EXIT
trap 'exit 1' HUP INT TERM
tail -c @BYTES@ "$0" > "$scratch/kit.tgz"
echo "@SHA@  $scratch/kit.tgz" | sha256sum -c - >/dev/null
mkdir "$scratch/kit"
tar -xzf "$scratch/kit.tgz" -C "$scratch/kit"
WARREN_TEST_LAN_MAC="$1" WARREN_CACHE_PATH="$scratch/kit.tgz" sh "$scratch/kit/install.sh" portal
exit 0
