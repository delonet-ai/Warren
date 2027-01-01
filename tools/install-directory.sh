#!/bin/sh
# Optional VPS catalog. Run from a trusted, verified release directory on Linux.
set -eu
umask 077
cd -P "$(dirname "$0")"
[ "$#" = 1 ] && [ "$(id -u)" = 0 ] && [ "$(uname -m)" = x86_64 ] || exit 1
case "$1" in ''|*[!0-9.]*) exit 1 ;; esac
[ -d /run/systemd/system ] && [ -x /usr/sbin/runuser ] || exit 1
sha256sum -c directory.sha256 >/dev/null
binary=/usr/local/libexec/warren-directory
unit=/etc/systemd/system/warren-directory.service
config=/etc/warren-directory.conf
for p in "$binary" "$unit" "$config" /var/lib/warren-directory; do
    if [ -e "$p" ] || [ -L "$p" ]; then
        echo "Установка уже существует или обнаружен конфликт. Реестр сохранён." >&2
        exit 1
    fi
done
if id warren-directory >/dev/null 2>&1; then
    echo "Проверьте существующую учётную запись warren-directory." >&2
    exit 1
fi
# No changes to the firewall, existing Xray, SSH or the router.
useradd --system --user-group --home-dir /var/lib/warren-directory --no-create-home --shell /usr/sbin/nologin warren-directory
install -d -m 755 /usr/local/libexec
install -m 755 warren-directory "$binary"
install -m 644 warren-directory.service "$unit"
printf 'WARREN_ENTRY_IP=%s\n' "$1" >"$config"
systemctl daemon-reload
systemctl start warren-directory.service
sleep 2
if ! systemctl is-active --quiet warren-directory.service || [ ! -s /var/lib/warren-directory/server ]; then
    systemctl stop warren-directory.service
    echo "Сервис не запущен. Проверьте IPv4, порт и журнал systemd. Файлы оставлены для диагностики." >&2
    exit 1
fi
systemctl enable warren-directory.service
echo "Каталог запущен. Доступ к TCP 18443 настраивается отдельно."
