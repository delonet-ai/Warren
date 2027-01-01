#!/bin/sh
# Run on the router with a verified relay public host key in relay.pub.
set -eu
umask 077
cd -P "$(dirname "$0")"
dir=/etc/warren-support
init=/etc/init.d/warren-support
[ "$(id -u)" = 0 ] && [ -f /etc/openwrt_release ] || exit 1
case "${1:-}" in
  prepare)
    [ "$#" -eq 5 ] || exit 1
    for f in "$dir" "$init"; do
      if [ -e "$f" ] || [ -L "$f" ]; then echo "Существующая настройка сохранена" >&2; exit 1; fi
    done
    command -v dropbearkey >/dev/null
    command -v dbclient >/dev/null
    dbclient -o help 2>&1 | grep -q ExitOnForwardFailure || exit 1
    sha256sum -c SHA256SUMS >/dev/null
    host=$2; port=$3; user=$4; reverse=$5
    case "$user" in ''|-*|root|*[!a-zA-Z0-9_-]*) exit 1;; esac
    case "$host" in ''|*[!0-9.]*) exit 1;; esac
    printf '%s\n' "$host" | awk -F. 'NF!=4 || $1==0 || $1==127 || $1>=224 {exit 1} {for(i=1;i<=4;i++) if ($i=="" || $i>255 || $i~/^0[0-9]/) exit 1}' || exit 1
    for n in "$port" "$reverse"; do
      case "$n" in ''|*[!0-9]*) exit 1;; esac
      [ "$n" -gt 0 ] && [ "$n" -le 65535 ] || exit 1
    done
    [ "$reverse" -ge 1024 ] || exit 1
    read -r type key rest < relay.pub
    [ "$type" = ssh-ed25519 ] && [ "${#key}" = 68 ] || exit 1
    case "$key" in *[!A-Za-z0-9+/=]*) exit 1;; esac
    mkdir -m 700 "$dir"
    mkdir -m 700 "$dir/.ssh"
    addr=$host
    printf '%s %s %s\n' "$addr" "$type" "$key" > "$dir/.ssh/known_hosts"
    printf '%s %s %s %s\n' "$host" "$port" "$user" "$reverse" > "$dir/peer"
    dropbearkey -t ed25519 -f "$dir/identity" >/dev/null 2>&1
    cp warren-support.init "$init"
    chmod 755 "$init"
    dropbearkey -y -f "$dir/identity" | awk -v port="$reverse" '$1=="ssh-ed25519" {printf "restrict,port-forwarding,permitlisten=\"127.0.0.1:%s\" %s %s warren-support\n",port,$1,$2}'
    ;;
  start) "$init" start;;
  enable) "$init" running && "$init" enable;;
  off) "$init" disable || :; "$init" stop;;
  *) echo "prepare IP PORT USER REVERSE_PORT | start | enable | off" >&2;exit 2;;
esac
