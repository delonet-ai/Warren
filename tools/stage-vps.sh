#!/bin/sh
# Stage the fixed SSH helper and systemd unit from a local checkout.
set -eu
umask 077
project_dir="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
. "$project_dir/lib/common.sh"
WARREN_PAYLOAD_DIR="$project_dir/payload"
[ "$#" -eq 1 ] && [ -d "$1" ] || fail "Нужен закрытый каталог узла VPS."
warren_install_payload warren-vps.py "$1/warren-vps.py"
warren_install_payload warren-xray.service "$1/warren-xray.service"
warren_install_payload warren-hop.py "$1/warren-hop.py"
warren_install_payload warren-hop.service "$1/warren-hop.service"
warren_install_payload warren-recovery.py "$1/warren-recovery.py"
chmod 0600 "$1/warren-recovery.py"
