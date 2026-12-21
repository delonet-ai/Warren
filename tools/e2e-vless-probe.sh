#!/bin/sh
# Проверка с LAN-клиента: DNS FakeIP, маршрут к тестовому роутеру и TLS.
# Подключается из test-e2e.sh; не запускает настройки и не меняет маршруты.

e2e_probe_resolve() {
  dig +time=5 +tries=1 +short A "@$1" "$2" 2>/dev/null
}

e2e_probe_gateway() {
  if command -v ip >/dev/null 2>&1; then
    ip route get "$1" 2>/dev/null | awk '{for (i=1;i<=NF;i++) if ($i=="via") {print $(i+1); exit}}'
  elif command -v route >/dev/null 2>&1; then
    route -n get "$1" 2>/dev/null | awk '$1=="gateway:" {print $2; exit}'
  fi
}

e2e_probe_https() {
  curl --noproxy '*' --silent --show-error --output /dev/null \
    --connect-timeout 10 --max-time 20 --resolve "$1:443:$2" "https://$1/" >/dev/null 2>&1
}

e2e_probe_vless() {
  _probe_router="$1"
  _probe_domain="$2"
  _probe_fakeip="$(e2e_probe_resolve "$_probe_router" "$_probe_domain" | awk '
    /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/ {
      split($0,a,"."); if (a[1]==198 && (a[2]==18 || a[2]==19) && a[3]<=255 && a[4]<=255) {print; exit}
    }')"
  [ -n "$_probe_fakeip" ] || return 1
  [ "$(e2e_probe_gateway "$_probe_fakeip")" = "$_probe_router" ] || return 1
  e2e_probe_https "$_probe_domain" "$_probe_fakeip"
}
