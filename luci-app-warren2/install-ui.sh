#!/bin/sh
# Run from a verified kit, with the matching core already installed.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
cd -P "$(dirname "$0")/.."
[ "$(id -u)" = 0 ] && [ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s ] || exit 1
[ -n "${WARREN_TEST_LAN_MAC:-}" ] && [ "$(cat /sys/class/net/br-lan/address)" = "$WARREN_TEST_LAN_MAC" ] || exit 1
grep -Fqx "DISTRIB_RELEASE='25.12.7'" /etc/openwrt_release
sha256sum -c SHA256SUMS >/dev/null
case "${1-}" in
  --portal)
    [ ! -e /usr/libexec/warren-core ] && [ ! -e /etc/warren ] || exit 1
    cmp -s luci-app-warren2/first.sh /etc/warren-first/first.sh ;;
  '') cmp -s bin/warren-core /usr/libexec/warren-core ;;
  *) exit 2 ;;
esac
exec 8>/var/lock/warren-panel.lock
flock -n 8
base=/www/luci-static/resources/view
menu=/usr/share/luci/menu.d/luci-app-warren2.json
acl=/usr/share/rpcd/acl.d/luci-app-warren2.json
rpc=/usr/libexec/rpcd/warren2
[ -f /www/luci-static/resources/luci.js ] && [ -x /etc/init.d/rpcd ] || { echo "Нужна LuCI с rpcd." >&2; exit 1; }
for d in "$base" /usr/share/luci/menu.d /usr/share/rpcd/acl.d; do
  [ -d "$d" ] && [ ! -L "$d" ] || exit 1
done
[ ! -L /usr/libexec/rpcd ] || exit 1
[ -d /usr/libexec/rpcd ] || mkdir -m 755 /usr/libexec/rpcd
scratch=$(mktemp -d /tmp/warren-panel.XXXXXX)
created=
done_ui=0
finish_ui() {
  if [ "$done_ui" != 1 ]; then
    for path in $created; do rm -f "$path"; done
    /etc/init.d/rpcd reload >/dev/null 2>&1 || :
  fi
  rm -rf "$scratch"
}
trap finish_ui EXIT
trap 'exit 1' HUP INT TERM
{ printf "%s\n" "'use strict';'require view';'require rpc';"; cat luci-app-warren2/panel.js luci-app-warren2/luci.js; } >"$scratch/view.js"
publish_ui() {
  [ ! -L "$2" ] || exit 1
  if [ -e "$2" ]; then
    [ -f "$2" ] && cmp -s "$1" "$2" || { echo "Конфликт файла Warren 2.0" >&2; exit 1; }
    return
  fi
  tmp=$(mktemp "$2.XXXXXX")
  if ! cat "$1" >"$tmp" || ! chmod "$3" "$tmp" || ! ln "$tmp" "$2"; then rm -f "$tmp"; exit 1; fi
  created="$2 $created"
  rm "$tmp"
}
publish_ui "$scratch/view.js" "$base/warren2.js" 644
publish_ui luci-app-warren2/panel.css "$base/warren2.css" 644
publish_ui luci-app-warren2/acl.json "$acl" 644
publish_ui luci-app-warren2/rpc "$rpc" 755
publish_ui luci-app-warren2/menu.json "$menu" 644
if [ -n "$created" ]; then
  rm -f /tmp/luci-indexcache
  /etc/init.d/rpcd reload
fi
tries=0
until ubus list warren2 2>/dev/null | grep -qx warren2; do
  tries=$((tries+1))
  [ "$tries" -lt 12 ] || { echo "rpcd не зарегистрировал Warren." >&2; exit 1; }
  sleep 1
done
ubus call warren2 overview '{}' | jsonfilter -e '@.schema' | grep -qx 1
done_ui=1
echo "Warren 2.0 доступен в LuCI → Службы."
