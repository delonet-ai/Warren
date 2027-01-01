#!/bin/sh
# T128. BusyBox ash, isolated R5S. Never installed by Warren.
# Keep stdin open during the test. EOF, newline or a 300s timeout stops it.
set -eu
case "$#:${1-}:${2-}:${3-}" in
  2:htb:1:|2:htb:10:|2:cake:1:|2:cake:10:|3:htb:1:10|3:htb:10:1) ;;
  *) echo 'Использование: sh awg-queue.sh htb|cake 1|10 [лимит второго клиента HTB]' >&2; exit 2 ;;
esac
mode=$1
first=$2
second=${3-}
[ "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s ]
[ "$(cat /sys/class/net/awg0/ifalias)" = warren-client-v1 ]
[ "$(cat /sys/class/net/awg0/mtu)" = 1380 ]
awg_id=$(cat /sys/class/net/awg0/ifindex)
expected=172.27.86.2/32
[ -z "$second" ] || expected="$expected
172.27.86.3/32"
[ "$(awg show awg0 allowed-ips | awk 'NF == 2 { print $2; next } { print "unexpected" }' | sort)" = "$expected" ]
qos=$(nft list table inet warren_qos)
case "$qos" in *'limit rate'*) exit 1 ;; esac
check_peer() {
  printf '%s\n' "$qos" | grep -Fq "iifname \"awg0\" ip saddr 172.27.86.$1 ip dscp set cs0 comment \"warren_w34-${1}_standard\""
}
check_peer 2
[ -z "$second" ] || check_peer 3
[ ! -e /sys/class/net/w34ifb ]
state=$(tc qdisc show dev awg0)
[ "$(printf '%s\n' "$state" | awk '{print $1,$2,$3,$4}')" = 'qdisc noqueue 0: root' ]

ifb_id=
root=0
ingress=0
cleanup() {
  rc=$?
  trap - EXIT
  trap '' INT TERM HUP
  if [ "$(cat /sys/class/net/awg0/ifindex)" = "$awg_id" ]; then
    if [ "$ingress" = 1 ]; then
      tc qdisc del dev awg0 ingress || rc=1
    fi
    if [ "$root" = 1 ]; then
      tc qdisc del dev awg0 root handle 342: || rc=1
    fi
  else
    rc=1
  fi
  if [ -n "$ifb_id" ]; then
    if [ "$(cat /sys/class/net/w34ifb/ifindex)" = "$ifb_id" ]; then
      ip link del w34ifb || rc=1
    else
      rc=1
    fi
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

# On a 1 Mbit/s link one full 1380-byte packet takes 11.04 ms.
peer_class() {
  target=5ms
  [ "$5" != 1 ] || target=12ms
  tc class add dev "$1" parent "$2:" classid "$2:$4" htb rate "${5}mbit" ceil "${5}mbit" burst 4096 cburst 4096 quantum 1380
  tc qdisc add dev "$1" parent "$2:$4" handle "35$4:" fq_codel limit 128 target "$target" interval 100ms
  tc filter add dev "$1" parent "$2:" protocol ip pref "$4" u32 match ip "$3" "172.27.86.$4/32" flowid "$2:$4"
}
shape() {
  if [ "$mode" = cake ]; then
    tc qdisc add dev "$1" root handle "$2:" cake bandwidth "${first}mbit" besteffort flows raw
    [ "$1" != awg0 ] || root=1
    return
  fi
  tc qdisc add dev "$1" root handle "$2:" htb
  [ "$1" != awg0 ] || root=1
  peer_class "$1" "$2" "$3" 2 "$first"
  [ -z "$second" ] || peer_class "$1" "$2" "$3" 3 "$second"
}
redirect_peer() {
  tc filter add dev awg0 parent ffff: protocol ip pref "$1" u32 match ip src "172.27.86.$1/32" action mirred egress redirect dev w34ifb
}
ip link add w34ifb type ifb
ifb_id=$(cat /sys/class/net/w34ifb/ifindex)
ip link set dev w34ifb mtu 1380 up
shape w34ifb 341 src
shape awg0 342 dst
tc qdisc add dev awg0 ingress
ingress=1
redirect_peer 2
[ -z "$second" ] || redirect_peer 3
echo ready
read -r -t 300 stop || :
tc -s qdisc show dev w34ifb
tc -s qdisc show dev awg0
