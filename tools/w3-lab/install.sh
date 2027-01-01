#!/bin/sh
# Isolated clean R5S only. No apply, boot-enable or legacy auto.
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
cd -P "$(dirname "$0")"
kit=$(pwd -P)
action=${1:-}
input=${2:-}
store=/etc/warren/routing-generations
abort_install() { printf '%s\n' "$1" >&2; exit 1; }
case "$action" in
  check|packages|expand|bootstrap|portal) [ "$#" -eq 1 ] || exit 2 ;;
  install) [ "$#" -eq 2 ] && [ "${input#/}" != "$input" ] || abort_install "Укажите абсолютный путь к закрытому профилю." ;;
  *) abort_install "Режимы: portal, check, packages, expand, bootstrap, install /путь/к/профилю" ;;
esac

# Verify before sourcing shared code. The operator verifies the outer digest
# of the trusted kit before invoking this script.
for path in lib lib/common.sh bin bin/warren-core bin/mihomo payload payload/* assets assets/expand-root.sh SHA256SUMS; do
  [ ! -L "$path" ] || abort_install "Ссылка в комплекте установки."
done
sha256sum -c SHA256SUMS >/dev/null || abort_install "Контрольные суммы комплекта не совпали."
. ./lib/common.sh
WARREN_PAYLOAD_DIR="$kit/payload"

[ "$(id -u)" = 0 ] && [ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s ] &&
  [ "$(uname -m)" = aarch64 ] && grep -Fqx "DISTRIB_RELEASE='25.12.7'" /etc/openwrt_release ||
  abort_install "Нужен чистый тестовый NanoPi R5S с OpenWrt 25.12.7."
[ -d /etc/init.d ] && [ ! -L /etc/init.d ] && [ -d /usr/libexec ] && [ ! -L /usr/libexec ] ||
  abort_install "Неожиданные системные каталоги."
if [ "$action" != check ]; then
  [ -n "${WARREN_TEST_LAN_MAC:-}" ] &&
    [ "$(cat /sys/class/net/br-lan/address)" = "$WARREN_TEST_LAN_MAC" ] ||
    abort_install "Плата не совпала с заранее проверенным LAN MAC стенда."
  exec 9>/var/lock/warren-clean-install.lock
  flock -n 9 || abort_install "Установщик уже работает."
fi

for path in /etc/config/podkop /etc/init.d/podkop /usr/bin/sing-box /usr/bin/mihomo /usr/bin/vivpn /etc/rc.d/*warren*; do
  [ ! -e "$path" ] && [ ! -L "$path" ] || abort_install "Требуется чистая установка. Найдены старые файлы или службы."
done
[ "$(nft list tables)" = 'table inet fw4' ] || abort_install "Нужна штатная таблица fw4 без других перехватчиков."
pending=/etc/warren/.install-pending
targets="/etc/init.d/warren-awg /usr/libexec/warren-core /usr/libexec/warren-routing-firewall-stop /etc/init.d/warren-routing-engine /etc/init.d/warren-routing-guard /etc/init.d/warren-routing-core"
resume=0
if [ -e /etc/warren ] || [ -L /etc/warren ]; then
  { [ "$action" = install ] || [ "$action" = bootstrap ]; } && [ ! -L /etc/warren ] && [ ! -e "$store" ] && [ ! -L "$store" ] &&
    [ -d "$pending" ] && [ ! -L "$pending" ] && [ ! -L "$pending/kit" ] &&
    [ -f "$pending/kit" ] && [ "$(cat "$pending/kit")" = "$(sha256sum SHA256SUMS)" ] ||
    abort_install "Найдена другая или завершённая установка Warren."
  resume=1
  for path in /etc/warren/* /etc/warren/.[!.]* /etc/warren/..?*; do
    if [ -e "$path" ] || [ -L "$path" ]; then
      case "$path" in
        "$pending"|/etc/warren/.split-*) ;;
        /etc/warren/setup)
          [ "$action" = bootstrap ] && [ ! -L "$path" ] && [ -d "$path" ] &&
            { [ ! -e "$path/mihomo" ] || [ "$path/mihomo" -ef "$pending/mihomo" ]; } ||
            abort_install "Чужие файлы мастера."
          ;;
        *) abort_install "В каталоге Warren есть посторонние данные." ;;
      esac
    fi
  done
fi
for path in $targets /etc/init.d/warren-routing-*; do
  if [ -e "$path" ] || [ -L "$path" ]; then
    copy="$pending/$(basename "$path")"
    case " $targets " in *" $path "*) ;; *) abort_install "Обнаружена посторонняя служба." ;; esac
    [ "$resume" = 1 ] && [ ! -L "$path" ] && [ ! -L "$copy" ] && [ -f "$copy" ] &&
      [ "$path" -ef "$copy" ] || abort_install "Конфликт владельца файла. Установка остановлена."
  fi
done
free_kb=$(df -k /etc | awk 'END {print $4}')
case "$free_kb" in ''|*[!0-9]*) abort_install "Нет данных о месте на диске." ;; esac
printf 'Доступно %s КиБ. Требуются ip-full и kmod-nft-tproxy.\n' "$free_kb"
case "$action" in
  portal)
    [ "$free_kb" -ge 49152 ] || abort_install "Для хранения комплекта и подготовки расширения нужно 48 МиБ."
    [ -f /www/luci-static/resources/luci.js ] && [ -x /etc/init.d/rpcd ] ||
      abort_install "На прошивке нужны LuCI и rpcd."
    sh luci-app-warren2/first.sh init
    exit 0 ;;
  expand)
    [ "$(cat /tmp/sysinfo/board_name)" != friendlyarm,nanopi-r5c ] ||
      abort_install "На R5C нужна заранее подготовленная ext4. Разметка не менялась."
    # Only the stock eMMC layout seen on the clean target is supported.
    [ "$(cat /sys/block/mmcblk1/device/type)" = MMC ] &&
      [ "$(cat /sys/block/mmcblk1/mmcblk1p2/size)" = 212992 ] &&
      [ "$(awk '$5=="/" && $9=="/dev/root" {print $3}' /proc/self/mountinfo)" = "$(cat /sys/block/mmcblk1/mmcblk1p2/dev)" ] &&
      grep -q '^/dev/root / ext4 ' /proc/mounts || abort_install "Неизвестная разметка eMMC."
    for path in /etc/rootpt-resize /etc/rootfs-resize /etc/uci-defaults/70-rootpt-resize /etc/uci-defaults/80-rootfs-resize; do
      [ ! -e "$path" ] && [ ! -L "$path" ] || abort_install "Расширение уже начато."
    done
    apk update
    apk add parted losetup resize2fs blkid e2fsprogs block-mount
    sh -e ./assets/expand-root.sh
    chmod 0755 /etc/uci-defaults/70-rootpt-resize /etc/uci-defaults/80-rootfs-resize
    sync
    printf '%s\n' "Расширение подготовлено. После перезагрузок проверьте размер ext4 и запустите установщик заново."
    reboot
    exit 0 ;;
  packages)
    if [ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5c ]; then
      ip -j -4 rule show >/dev/null && apk info -e kmod-nft-tproxy >/dev/null ||
        abort_install "Установите офлайн-зависимости R5C перед запуском мастера."
      exit 0
    fi
    apk update
    apk add ip-full kmod-nft-tproxy
    exit 0 ;;
esac
[ "$free_kb" -ge 131072 ] || abort_install "Для стенда оставьте от 128 МиБ свободного места. Расширение запускается отдельно."
ip -j -4 rule show >/dev/null && apk info -e kmod-nft-tproxy >/dev/null ||
  abort_install "Сначала установите зависимости через packages."
case "$action" in
  install) "$kit/bin/warren-core" split plan --input-dir "$input" >/dev/null ;;
  bootstrap) [ -f /www/luci-static/resources/luci.js ] && [ -x /etc/init.d/rpcd ] ||
    abort_install "Для мастера нужен OpenWrt с LuCI и rpcd." ;;
  *) exit 0 ;;
esac

if [ "$resume" = 1 ]; then
  # Only unlink our own hardlinks. Keep the unfinished store private for
  # diagnosis. An already published store is never replaced.
  backup=$(mktemp -d /etc/.warren-interrupted.XXXXXX)
  for path in $targets; do
    if [ "$path" -ef "$pending/$(basename "$path")" ]; then rm "$path"; fi
  done
  mv /etc/warren "$backup/partial"
  printf 'Прерванная установка сохранена в %s. Каталог может содержать секреты.\n' "$backup"
fi

# Keep init scripts disabled. Publish by hardlink in the destination filesystem
# so that a concurrent file is never overwritten, even between check and copy.
created=
staging=
made_parent=0
finished=0
undo_install() {
  if [ "$finished" = 0 ] && [ ! -e "$store" ] && [ ! -L "$store" ]; then
    if [ "$action" = bootstrap ] && [ "$made_parent" = 1 ]; then
      if [ /etc/warren/setup/mihomo -ef "$staging/mihomo" ]; then rm -f /etc/warren/setup/mihomo; fi
      rmdir /etc/warren/setup 2>/dev/null || :
    fi
    for target in $created; do
      if [ "$target" -ef "$staging/$(basename "$target")" ]; then rm -f "$target"; fi
    done
  fi
  if [ -n "$staging" ]; then rm -rf "$staging"; fi
  if [ "$made_parent" = 1 ]; then rmdir /etc/warren 2>/dev/null || :; fi
}
trap undo_install EXIT
trap 'exit 1' HUP INT TERM
mkdir /etc/warren
made_parent=1
mkdir "$pending"
staging=$pending
sha256sum SHA256SUMS >"$staging/kit"
sync
place_file() {
  dest=$2
  staged="$staging/$(basename "$dest")"
  if [ "$1" = core ]; then
    cp "$kit/bin/warren-core" "$staged"
  else
    warren_install_payload "$1" "$staged"
  fi
  chmod 0755 "$staged"
  created="$dest $created"
  ln "$staged" "$dest"
}
place_file warren-awg.init /etc/init.d/warren-awg
place_file warren-routing-engine.init /etc/init.d/warren-routing-engine
place_file warren-routing-guard.init /etc/init.d/warren-routing-guard
place_file warren-routing-core.init /etc/init.d/warren-routing-core
place_file warren-routing-firewall-stop /usr/libexec/warren-routing-firewall-stop
place_file core /usr/libexec/warren-core
sync
if [ "$action" = bootstrap ]; then
  mkdir /etc/warren/setup
  cp "$kit/bin/mihomo" "$staging/mihomo"
  chmod 0500 "$staging/mihomo"
  ln "$staging/mihomo" /etc/warren/setup/mihomo
  sync
  if [ -d /etc/warren-first ]; then
    printf '%s\n' '{}' | /usr/libexec/warren-core panel overview | jsonfilter -e '@.fresh' | grep -qx true
  fi
  sh ./luci-app-warren2/install-ui.sh
  finished=1
  exit 0
fi
/usr/libexec/warren-core split install --input-dir "$input" --engine "$kit/bin/mihomo"
printf '%s\n' "Первое поколение сохранено. Сеть и автозапуск не изменены."
