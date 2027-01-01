#!/bin/sh
# Offline ARM64 adapter fixture. The provided local image needs POSIX sh.
set -eu
umask 077
root="$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)"
image="${1:?Укажите локальный образ Linux ARM64 с /bin/sh}"
scratch="$(mktemp -d "$root/.warren-dev/modules.XXXXXX")"
trap 'rm -rf "$scratch"' EXIT
export CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOTOOLCHAIN=local GOWORK=off GOPROXY=off GOSUMDB=off
go -C "$root/core" test -c -o "$scratch/check" ./vps/remote
cat >"$scratch/module" <<'FIXTURE'
#!/bin/sh
case "$1" in
  capabilities) echo state-v1 ;;
  state) read -r value </tmp/state; echo "$value" ;;
  status) read -r value </tmp/admin; echo "TUNNEL_STATUS=$value";echo ENDPOINTS=PRIVATE ;;
  up|down) echo "$1" >/tmp/state ;;
  start) echo up >/tmp/admin ;;
  stop) echo down >/tmp/admin ;;
  poll|restart) : ;;
  *) exit 1 ;;
esac
case "$1" in state|status|capabilities) exit 0 ;; esac
echo "$1" >>/tmp/actions
echo SECRET
FIXTURE
chmod 700 "$scratch/module"
docker run --rm --pull=never --network none --platform linux/arm64 --user 0 \
  --cap-drop=ALL --security-opt=no-new-privileges --read-only --tmpfs /tmp \
  --tmpfs /etc/openconnect \
  -v "$scratch/module:/usr/bin/vivpn:ro" -v "$scratch/module:/usr/bin/warren-remote-agent:ro" \
  -v "$scratch/module:/etc/init.d/warren-tg-bot:ro" -v "$scratch:/fixture:ro" --entrypoint /bin/sh "$image" -ec '
    umask 077
    echo fixture > /tmp/warren-module-fixture
    echo fixture > /etc/openconnect/totp-vpn-corp.seed
    echo down > /tmp/state
    echo down > /tmp/admin

    WARREN_MODULE_FIXTURE=1 /fixture/check -test.run "^TestModuleFixture$" -test.v
  '
