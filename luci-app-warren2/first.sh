#!/bin/sh
# rpcd starts this short-lived helper only before the Go store exists.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
home=/etc/warren-first
check_target() {
  [ "$(id -u)" = 0 ] && [ ! -L "$home" ] &&
    [ ! -e /etc/warren/routing-generations ] &&
    [ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s ] &&
    [ "$(cat /sys/class/net/br-lan/address)" = "$(cat "$home/lan")" ] &&
    grep -Fqx "DISTRIB_RELEASE='25.12.7'" /etc/openwrt_release
}
set_step() {
  printf '%s\n' "$1" >"$home/status.new"
  mv "$home/status.new" "$home/status"
  sync
}
inspect_step() {
  free=$(df -k /etc | awk 'END {print $4}')
  case "$free" in ''|*[!0-9]*) exit 1 ;; esac
  status=$(cat "$home/status")
  next=none
  if [ -e /etc/rootpt-resize ] && [ -e /etc/rootfs-resize ] && [ "$free" -ge 131072 ]; then
    next=install
  elif [ -e /etc/rootpt-resize ] || [ -e /etc/rootfs-resize ] ||
       [ -e /etc/uci-defaults/70-rootpt-resize ] || [ -e /etc/uci-defaults/80-rootfs-resize ]; then
    status=reboot
  elif [ "$free" -ge 131072 ]; then
    next=install
  elif [ "$(cat /tmp/sysinfo/board_name)" != friendlyarm,nanopi-r5c ] &&
       [ "$(cat /sys/block/mmcblk1/mmcblk1p2/size)" = 212992 ] &&
       [ "$(cat /sys/block/mmcblk1/device/type)" = MMC ]; then
    next=expand
  fi
  if [ "$next" = none ]; then
    [ "$status" = reboot ] || status=blocked
  else
    case "$status" in
      expand|install) status=interrupted ;;
      ready|failed) ;;
      *) status=blocked; next=none ;;
    esac
    if [ "$status" = interrupted ] && [ "$next" = install ] && [ -f /etc/rootfs-resize ] &&
       [ "$(cat "$home/status")" = expand ]; then status=ready; fi
  fi
}
prepare_portal() {
  [ ! -L "$home" ] || exit 1
  if [ -e "$home" ]; then
    cmp -s "$home/manifest" SHA256SUMS && cmp -s "$home/first.sh" luci-app-warren2/first.sh &&
      check_target && (cd "$home" && sha256sum -c cache.sha256 >/dev/null) || exit 1
  else
    tmp=$(mktemp -d /etc/.warren-first.XXXXXX)
    trap 'rm -rf "$tmp"' EXIT
    if [ -n "${WARREN_CACHE_PATH:-}" ]; then
      cp "$WARREN_CACHE_PATH" "$tmp/kit.tgz"
    else
      tar -czf "$tmp/kit.tgz" bin lib assets payload luci-app-warren2 install.sh manifest.json SHA256SUMS
    fi
    (cd "$tmp" && sha256sum kit.tgz >cache.sha256)
    cp SHA256SUMS "$tmp/manifest"
    cp luci-app-warren2/first.sh "$tmp/first.sh"
    printf '%s\n' "$WARREN_TEST_LAN_MAC" >"$tmp/lan"
    echo ready >"$tmp/status"
    mv "$tmp" "$home"
    trap - EXIT
    sync
  fi
  sh luci-app-warren2/install-ui.sh --portal
  echo 'Откройте https://192.168.1.1 → Службы → Warren 2.0. Разметка и маршруты сохранены.'
}
run_step() {
  scratch=
  complete=0
  finish_step() {
    if [ "$complete" = 0 ]; then set_step failed; fi
    if [ -n "$scratch" ]; then rm -rf "$scratch"; fi
  }
  trap finish_step EXIT
  trap 'exit 1' HUP INT TERM
  check_target
  cd "$home"
  sha256sum -c cache.sha256 >/dev/null
  scratch=$(mktemp -d /tmp/warren-step.XXXXXX)
  tar -xzf kit.tgz -C "$scratch"
  cd "$scratch"
  cmp -s "$home/manifest" SHA256SUMS
  sha256sum -c SHA256SUMS >/dev/null
  WARREN_TEST_LAN_MAC=$(cat "$home/lan")
  export WARREN_TEST_LAN_MAC
  case "$1" in
    expand)
      sh install.sh expand
      complete=1 ;;
    install)
      if [ ! -d /etc/warren/.install-pending ]; then
        sh install.sh packages
        sh install.sh check
      fi
      sh install.sh bootstrap
      complete=1
      rm -f "$home/kit.tgz" "$home/cache.sha256" "$home/lan" "$home/manifest" "$home/status" "$home/first.sh"
      rmdir "$home" ;;
    *) exit 2 ;;
  esac
}
case "${1-}" in
  init) prepare_portal; exit 0 ;;
  worker) run_step "$2"; exit 0 ;;
  overview|expand|install) ;;
  *) exit 2 ;;
esac
check_target
exec 7>/var/lock/warren-first.lock
if ! flock -n 7; then
  echo '{"schema":1,"portal":true,"status":"working","next":"none"}'
  exit 0
fi
inspect_step
if [ "$1" = overview ]; then
  printf '{"schema":1,"portal":true,"free_kb":%s,"status":"%s","next":"%s"}\n' "$free" "$status" "$next"
  exit 0
fi
# No arguments from the JSON document are interpreted as commands or paths.
if [ "$1" != "$next" ] || [ "$(jsonfilter -e '@.confirm')" != "warren-$1" ]; then
  echo '{"refused":true}'
  exit 0
fi
set_step "$1"
# FD 7 remains locked in the detached child through completion.
setsid sh "$home/first.sh" worker "$1" </dev/null >/dev/null 2>&1 &
echo '{"accepted":true}'
