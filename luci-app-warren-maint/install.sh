#!/bin/sh
set -eu
umask 077
cd -P "$(dirname "$0")"
[ "$(id -u)" = 0 ] && [ "$(uname -m)" = aarch64 ] && [ -f /etc/openwrt_release ]
[ -f /www/luci-static/resources/luci.js ] && [ -x /www/cgi-bin/cgi-upload ]
[ -x /usr/libexec/warren-core ] || [ -x /root/warren/app/warren.sh ] || exit 1
[ "$(wc -c < public)" -eq 32 ] || exit 1
sha256sum -c SHA256SUMS >/dev/null
app=/usr/libexec/rpcd/warren_maint
init=/etc/init.d/warren-maint
js=/www/luci-static/resources/view/warren-maint.js
menu=/usr/share/luci/menu.d/luci-app-warren-maint.json
acl=/usr/share/rpcd/acl.d/luci-app-warren-maint.json
home=/etc/warren-maint
# Explicit upgrade for installations predating the GitHub release channel.
# Keep the existing trust root, boot script, menu and rollback journal.
if [ "${1:-}" = upgrade ]; then
  [ "$#" = 1 ] && [ -x "$app" ] && [ -x "$init" ] &&
    cmp -s public "$home/public" && cmp -s warren-maint.init "$init" &&
    cmp -s menu.json "$menu" || exit 1
  for target in "$app" "$js" "$acl"; do
    [ -f "$target" ] && [ ! -L "$target" ] && [ ! -e "$target.next" ] && [ ! -L "$target.next" ] || exit 1
  done
  status=$("$app" status)
  [ "$(printf '%s' "$status" | jsonfilter -e '@.Ready')" = true ] &&
    [ -z "$(printf '%s' "$status" | jsonfilter -e '@.Trial')" ] || exit 1
  case "$(printf '%s' "$status" | jsonfilter -e '@.Release.Phase')" in
    checking|saving|installing) exit 1 ;;
  esac
  old=$(mktemp -d "$home/.upgrade.XXXXXX")
  cp -p "$app" "$old/app"
  cp -p "$js" "$old/view"
  cp -p "$acl" "$old/acl"
  undo_upgrade() {
    mv -f "$old/app" "$app"
    mv -f "$old/view" "$js"
    mv -f "$old/acl" "$acl"
    rm -f "$app.next" "$js.next" "$acl.next"
    rmdir "$old"
    "$init" restart
    /etc/init.d/rpcd reload
  }
  trap undo_upgrade EXIT
  trap 'exit 1' HUP INT TERM
  cp warren-maint "$app.next"
  cp view.js "$js.next"
  cp acl.json "$acl.next"
  chmod 755 "$app.next"
  chmod 644 "$js.next" "$acl.next"
  mv -f "$app.next" "$app"
  mv -f "$js.next" "$js"
  mv -f "$acl.next" "$acl"
  "$init" restart
  rm -f /tmp/luci-indexcache
  /etc/init.d/rpcd reload
  n=0
  until ubus -v list warren_maint | grep -q '"upgrade-file"' &&
    ubus call warren_maint status '{}' | jsonfilter -e '@.Ready' | grep -qx true; do
    n=$((n+1))
    [ "$n" -lt 15 ] || exit 1
    sleep 1
  done
  trap - EXIT HUP INT TERM
  rm -f "$old/app" "$old/view" "$old/acl"
  rmdir "$old"
  echo "Модуль обновлений Warren обновлён."
  exit 0
fi
[ "$#" = 0 ] || exit 1
for p in "$app" "$init" "$js" "$menu" "$acl" "$home" /tmp/warren-maint; do
  if [ -e "$p" ] || [ -L "$p" ]; then echo "Уже установлен модуль или найден конфликт файлов" >&2;exit 1;fi
done
mkdir -p /usr/libexec/rpcd
mkdir -m 700 "$home"
undo_install() {
  if [ -x "$init" ]; then "$init" stop || :; "$init" disable || :; fi
  rm -f "$app" "$init" "$js" "$menu" "$acl" "$home/public" "$home/lock"
  rmdir "$home" /tmp/warren-maint 2>/dev/null || :
  rm -f /tmp/luci-indexcache
  /etc/init.d/rpcd reload || :
}
trap undo_install EXIT
trap 'exit 1' HUP INT TERM
cp public "$home/public"
cp warren-maint "$app"
cp warren-maint.init "$init"
cp view.js "$js"
cp menu.json "$menu"
cp acl.json "$acl"
chmod 755 "$app" "$init"
chmod 644 "$js" "$menu" "$acl"
"$init" enable
"$init" start
rm -f /tmp/luci-indexcache
/etc/init.d/rpcd reload
n=0
until ubus call warren_maint status '{}' 2>/dev/null | jsonfilter -e '@.OK' | grep -qx true; do
  n=$((n+1))
  [ "$n" -lt 12 ] || exit 1
  sleep 1
done
trap - EXIT HUP INT TERM
echo "LuCI → Службы → Обновления Warren"
