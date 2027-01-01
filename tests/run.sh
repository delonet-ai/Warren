#!/bin/sh
# Fast POSIX-shell regression tests. No router, network or root access required.

set -u
WARREN_WARN_SLEEP=0

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
TEST_TMP="${TMPDIR:-/tmp}/warren-tests.$$"
PASS_COUNT=0
FAIL_COUNT=0

mkdir -p "$TEST_TMP"
trap 'rm -rf "$TEST_TMP"' EXIT HUP INT TERM

pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  printf "ok %d - %s\n" "$PASS_COUNT" "$1"
}

fail_test() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  printf "not ok - %s\n" "$1" >&2
  [ -z "${2:-}" ] || printf "  %s\n" "$2" >&2
}

assert_eq() {
  expected="$1"
  actual="$2"
  label="$3"
  if [ "$actual" = "$expected" ]; then
    pass "$label"
  else
    fail_test "$label" "expected=[$expected] actual=[$actual]"
  fi
}

assert_success() {
  label="$1"
  shift
  if "$@"; then
    pass "$label"
  else
    fail_test "$label" "command failed: $*"
  fi
}

assert_failure() {
  label="$1"
  shift
  if "$@"; then
    fail_test "$label" "command unexpectedly succeeded: $*"
  else
    pass "$label"
  fi
}

WARREN_PAYLOAD_DIR="$PROJECT_DIR/payload"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/common.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/ui.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/state.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/modes.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/versions.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/basic.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/podkop.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/vps_report.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/vps_ssh.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/vps_3xui.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/vps_reality.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/vps.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/watchdog.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/remote_admin.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/lib/amneziawg.sh"
# shellcheck disable=SC1091
. "$PROJECT_DIR/tools/e2e-vless-probe.sh"

printf "1..72\n"

# Не считать прямой DNS/другой шлюз/ошибку TLS работающим VLESS.
e2e_probe_case() (
  e2e_probe_resolve() { printf '%s\n' "$TEST_PROBE_DNS"; }
  e2e_probe_gateway() { printf '%s\n' "$TEST_PROBE_GATEWAY"; }
  e2e_probe_https() { [ "$TEST_PROBE_HTTPS" = ok ]; }
  e2e_probe_vless 192.0.2.1 instagram.com
)
TEST_PROBE_DNS=198.18.0.1 TEST_PROBE_GATEWAY=192.0.2.1 TEST_PROBE_HTTPS=ok
assert_success "E2E VLESS probe accepts FakeIP via test router with HTTPS" e2e_probe_case
TEST_PROBE_DNS=203.0.113.1
assert_failure "E2E VLESS probe rejects direct DNS" e2e_probe_case
TEST_PROBE_DNS=198.18.0.1 TEST_PROBE_GATEWAY=192.0.2.2
assert_failure "E2E VLESS probe rejects a different gateway" e2e_probe_case
TEST_PROBE_GATEWAY=192.0.2.1 TEST_PROBE_HTTPS=fail
assert_failure "E2E VLESS probe rejects a failed HTTPS connection" e2e_probe_case

# Generate the actual panel payload without SSH; empty minClientVer breaks sing-box.
reality_payload_accepts_sing_box() (
  vps_workspace_dir() { printf '%s\n' "$TEST_TMP"; }
  vps_write_remote_file() { return 0; }
  CLIENT_COMMENT=test CLIENT_EMAIL=test CLIENT_UUID=11111111-2222-4333-8444-555555555555
  CLIENT_SUBID=test REALITY_PRIVATE_KEY=test REALITY_PUBLIC_KEY=test
  SID_PRIMARY=abcd SID_EXTRA_1=01 SID_EXTRA_2=02 SID_EXTRA_3=03
  SID_EXTRA_4=04 SID_EXTRA_5=05 SID_EXTRA_6=06 SID_EXTRA_7=07
  create_vless_reality_payload || return 1
  grep -Fq '\"minClientVer\":\"1.8.1\"' "$TEST_TMP/inbound-vless-reality.json"
)
assert_success "Reality payload explicitly accepts sing-box client version" reality_payload_accepts_sing_box

# Version policy and generated dependency URLs.
assert_eq "24" "$(warren_openwrt_family 24.05.0)" "OpenWrt 24.x maps to family 24"
assert_eq "25" "$(warren_openwrt_family 25.07.2)" "OpenWrt 25.x maps to family 25"
assert_eq "unknown/graceful" "$(warren_openwrt_family 26.01.0)" "OpenWrt 26.x enters graceful family"
assert_eq "unknown/graceful" "$(warren_openwrt_family 30.2.1)" "future OpenWrt major enters graceful family"
WARREN_ALLOW_UNKNOWN_OPENWRT=1
assert_success "CI flag accepts unknown OpenWrt without prompt" warren_check_pkg_manager_matches_openwrt 26.01.0 apk
unset WARREN_ALLOW_UNKNOWN_OPENWRT
assert_eq "opkg" "$(warren_expected_pkg_manager_for_release 24.10.6)" "24.x expects opkg"
assert_eq "apk" "$(warren_expected_pkg_manager_for_release 25.12.3)" "25.x expects apk"
assert_eq "1.0" "$(warren_awg_protocol_version_for_release 24.05.0)" "older 24.x selects AWG protocol 1.0"
assert_eq "2.0" "$(warren_awg_protocol_version_for_release 24.10.6)" "newer 24.x selects AWG protocol 2.0"
assert_eq \
  "https://raw.githubusercontent.com/itdoginfo/podkop/refs/tags/0.7.21/install.sh" \
  "$(warren_podkop_install_url_default)" \
  "Podkop pinned installer URL contains one canonical tag"
assert_eq "25.12.6" "$WARREN_OPENWRT_PINNED_RELEASE" "tested OpenWrt release is pinned"
PODKOP_INSTALL_SHA256=""
WARREN_3XUI_RELEASE_TAG=""
warren_versions_apply_defaults
assert_eq "$WARREN_PODKOP_INSTALL_SHA256" "$PODKOP_INSTALL_SHA256" "Podkop installer SHA256 is applied by default"
assert_eq "v3.9.0" "$WARREN_3XUI_RELEASE_TAG" "3x-ui release tag is applied by default"
assert_eq "18616fe26c8f6c92db6daa2dcd7cd53c5143ee69ecfd26d8ea6dc9b2c78607a6" \
  "$WARREN_3XUI_INSTALL_SHA256" \
  "3x-ui installer SHA256 is pinned"

# Safe config round-trip: shell-looking text must stay data.
STATE="$TEST_TMP/warren.state"
CONF="$TEST_TMP/warren.conf"
LOG="$TEST_TMP/warren.log"
AUTO_STATE_STORE="$TEST_TMP/runtime.tsv"
AUTO_STATE_JSON="$TEST_TMP/runtime.json"
injection_marker="$TEST_TMP/config-was-executed"
MODE="auto"
VLESS="vless://client@example.invalid:443"
VPS_ROOT_PASSWORD="pa'ss;\$(touch $injection_marker)"
REMOTE_ADMIN_ROUTER_NAME="router one"
save_conf

MODE=""
VLESS=""
VPS_ROOT_PASSWORD=""
REMOTE_ADMIN_ROUTER_NAME=""
load_conf_if_exists

assert_eq "auto" "$MODE" "config parser restores whitelisted mode"
assert_eq "vless://client@example.invalid:443" "$VLESS" "config parser restores proxy URL"
assert_eq "pa'ss;\$(touch $injection_marker)" "$VPS_ROOT_PASSWORD" "config parser preserves shell-looking text literally"
assert_eq "router one" "$REMOTE_ADMIN_ROUTER_NAME" "config parser preserves spaces"
assert_failure "config values are never executed" test -e "$injection_marker"

# A hand-written command after a quoted value is rejected as malformed.
printf "MODE='auto'; touch '%s'\n" "$injection_marker" > "$CONF"
MODE="sentinel"
load_conf_if_exists
assert_eq "sentinel" "$MODE" "malformed executable config line is ignored"
assert_failure "malformed config line cannot execute a command" test -e "$injection_marker"

# Atomic state and legacy mode normalization.
rm -f "$STATE" "${STATE}.tmp"
assert_eq "0" "$(get_state)" "missing state starts at zero"
set_state 60
assert_eq "60" "$(get_state)" "state transition persists"
assert_failure "atomic state leaves no temporary file" test -e "${STATE}.tmp"
MODE="3"
normalize_mode
assert_eq "add_private" "$MODE" "legacy mode is normalized"

# VLESS URL generation.
runtime_state_set() { :; }
CLIENT_UUID="11111111-2222-3333-4444-555555555555"
VPS_HOST="203.0.113.10"
INBOUND_PORT="443"
REALITY_PUBLIC_KEY="public-key"
REALITY_FINGERPRINT="chrome"
REALITY_SERVER_NAME_1="example.com"
SID_PRIMARY="abcd1234"
CLIENT_FLOW="xtls-rprx-vision"
CLIENT_COMMENT="warren"
build_vless_link
assert_eq \
  "vless://11111111-2222-3333-4444-555555555555@203.0.113.10:443?type=tcp&security=reality&pbk=public-key&fp=chrome&sni=example.com&sid=abcd1234&spx=%2F&flow=xtls-rprx-vision#warren" \
  "$VLESS_LINK" \
  "VLESS Reality URL is deterministic"

# Canonical Podkop runtime evidence model.
TEST_INIT=0
TEST_ENGINE=0
TEST_CONFIG=0
TEST_RULES=0
TEST_NFT=0
podkop_init_running() { [ "$TEST_INIT" = "1" ]; }
podkop_engine_running() { [ "$TEST_ENGINE" = "1" ]; }
podkop_config_ok() { [ "$TEST_CONFIG" = "1" ]; }
podkop_rules_active() { [ "$TEST_RULES" = "1" ]; }
podkop_nft_active() { [ "$TEST_NFT" = "1" ]; }

TEST_INIT=1
snapshot="$(podkop_runtime_snapshot)"
assert_eq "ok" "$(podkop_runtime_field "$snapshot" health)" "Podkop init status is healthy"

TEST_INIT=0
TEST_ENGINE=1
TEST_CONFIG=1
TEST_RULES=1
snapshot="$(podkop_runtime_snapshot)"
assert_eq "warn" "$(podkop_runtime_field "$snapshot" health)" "active Podkop evidence tolerates a broken init status"
assert_success "warning Podkop runtime still counts as active" podkop_runtime_healthy "$snapshot"

TEST_RULES=0
snapshot="$(podkop_runtime_snapshot)"
assert_eq "bad" "$(podkop_runtime_field "$snapshot" health)" "insufficient Podkop evidence is unhealthy"

# Remote Admin helper lifecycle: close must be delivered once to stop the
# router-side reverse tunnel, then disappear.
REMOTE_HELPER_TEST="$TEST_TMP/warren-remote"
REMOTE_HELPER_STATE="$TEST_TMP/remote-helper-state"
REMOTE_HELPER_CRON="$TEST_TMP/warren-remote.cron"
remote_admin_write_vps_helper "$REMOTE_HELPER_TEST"
assert_success "generated Remote Admin helper has valid POSIX syntax" sh -n "$REMOTE_HELPER_TEST"
assert_success "Remote Admin helper initializes isolated state" \
  env WARREN_REMOTE_ADMIN_BASE_DIR="$REMOTE_HELPER_STATE" \
      WARREN_REMOTE_ADMIN_CRON_FILE="$REMOTE_HELPER_CRON" \
      sh "$REMOTE_HELPER_TEST" init
remote_request="$(
  WARREN_REMOTE_ADMIN_BASE_DIR="$REMOTE_HELPER_STATE" \
  WARREN_REMOTE_ADMIN_CRON_FILE="$REMOTE_HELPER_CRON" \
    sh "$REMOTE_HELPER_TEST" request test-router 300
)"
assert_eq "OPEN" "$(printf "%s\n" "$remote_request" | sed -n 's/^ACTION=//p')" "Remote Admin request emits OPEN"
WARREN_REMOTE_ADMIN_BASE_DIR="$REMOTE_HELPER_STATE" \
WARREN_REMOTE_ADMIN_CRON_FILE="$REMOTE_HELPER_CRON" \
  sh "$REMOTE_HELPER_TEST" close test-router
remote_close_poll="$(
  WARREN_REMOTE_ADMIN_BASE_DIR="$REMOTE_HELPER_STATE" \
  WARREN_REMOTE_ADMIN_CRON_FILE="$REMOTE_HELPER_CRON" \
    sh "$REMOTE_HELPER_TEST" poll test-router
)"
assert_eq "CLOSE" "$(printf "%s\n" "$remote_close_poll" | sed -n 's/^ACTION=//p')" "Remote Admin close reaches router poll"
remote_idle_poll="$(
  WARREN_REMOTE_ADMIN_BASE_DIR="$REMOTE_HELPER_STATE" \
  WARREN_REMOTE_ADMIN_CRON_FILE="$REMOTE_HELPER_CRON" \
    sh "$REMOTE_HELPER_TEST" poll test-router
)"
assert_eq "NONE" "$(printf "%s\n" "$remote_idle_poll" | sed -n 's/^ACTION=//p')" "Remote Admin close is consumed exactly once"

# Shared Podkop health probes (payload/podkop-health.sh).
HEALTH_PROC="$TEST_TMP/health-proc"
podkop_engine_seen_in_proc() {
  rm -rf "$HEALTH_PROC"; mkdir -p "$HEALTH_PROC/77"
  printf "sing-box\n" > "$HEALTH_PROC/77/comm"
  (PODKOP_HEALTH_PROC="$HEALTH_PROC"; . "$PROJECT_DIR/payload/podkop-health.sh"; podkop_engine_running) &&
    printf "sing-box-helper\n" > "$HEALTH_PROC/77/comm" &&
    ! (PODKOP_HEALTH_PROC="$HEALTH_PROC"; . "$PROJECT_DIR/payload/podkop-health.sh"; podkop_engine_running)
}
assert_success "engine is detected by exact /proc comm name" podkop_engine_seen_in_proc

assert_success "LuCI can execute the health probe for a snapshot line" sh -c '
  PODKOP_HEALTH_PROC="$1" PODKOP_INIT_SCRIPT=/nonexistent sh "$2/payload/podkop-health.sh" snapshot |
    grep -Eq "^health=(ok|warn|bad) init=0 engine=0 config=[01] rules=[01] nft=[01] evidence=[0-9]+$"
' _ "$TEST_TMP/empty-proc" "$PROJECT_DIR"

assert_eq "sing-box-not-running" \
  "$(PODKOP_HEALTH_PROC="$TEST_TMP/empty-proc" sh "$PROJECT_DIR/payload/podkop-health.sh" reason)" \
  "watchdog reason reports a missing engine first"

# Mode registry: one table drives menu, dispatch and resume targets.
registry_handlers_exist() {
  missing=""
  for h in $(printf "%s\n" "$WARREN_MODES" | awk -F'|' 'NF >= 6 && $5 != "-" { print $5 }'); do
    grep -q "^${h}() {" "$PROJECT_DIR/warren.sh" "$PROJECT_DIR"/lib/*.sh || missing="$missing $h"
  done
  [ -z "$missing" ] || { printf "missing handlers:%s\n" "$missing" >&2; return 1; }
}
assert_success "every registry handler is a defined function" registry_handlers_exist

registry_menu_unique() {
  dup="$(printf "%s\n" "$WARREN_MODES" | awk -F'|' 'NF >= 6 && $2 != "-" { print $2 }' | sort | uniq -d)"
  [ -z "$dup" ]
}
assert_success "menu numbers are unique" registry_menu_unique

luci_modes_registered() {
  bad=""
  for m in $(sed -n 's/.*name="mode" value="\([a-z_]*\)".*/\1/p' "$PROJECT_DIR/luci-app-warren/luasrc/view/warren/index.htm" | sort -u); do
    warren_mode_known "$m" && [ "$(warren_mode_kind "$m")" != "submenu" ] || bad="$bad $m"
  done
  [ -z "$bad" ] || { printf "unknown LuCI modes:%s\n" "$bad" >&2; return 1; }
}
assert_success "every LuCI mode button maps to a registered mode" luci_modes_registered

assert_eq "0-17, 99" "$(warren_menu_range)" "menu prompt range is derived from the registry"
assert_eq "podkop_backup" "$(warren_mode_by_menu 4.2)" "submenu item resolves to its mode"
assert_eq "100 95 0" "$(MODE=auto mode_target_state) $(MODE=podkop_setup mode_target_state) $(MODE=vps mode_target_state)" \
  "flow modes keep their resume targets"
assert_success "service mode is one-shot" sh -c '. "$1/lib/modes.sh"; MODE=vps mode_is_one_shot_service' _ "$PROJECT_DIR"
assert_failure "flow mode is resumable" sh -c '. "$1/lib/modes.sh"; MODE=basic mode_is_one_shot_service' _ "$PROJECT_DIR"

registry_dispatches_service() {
  (
    watchdog_reset() { printf "ran" > "$TEST_TMP/dispatch"; }
    conf_set() { :; }
    cleanup_runtime_state() { :; }
    MODE=watchdog_reset
    run_service_mode
  )
  [ "$(cat "$TEST_TMP/dispatch" 2>/dev/null)" = "ran" ] &&
    ! (MODE=basic; run_service_mode)
}
assert_success "run_service_mode calls the registry handler and skips flow modes" registry_dispatches_service

menu_submenu_saves_service_mode() {
  (
    CONF="$TEST_TMP/menu.conf"; STATE="$TEST_TMP/menu.state"; LOG=/dev/null
    rm -f "$CONF"; printf "0\n" > "$STATE"
    clear_terminal() { :; }
    print_banner() { :; }
    say() { :; }
    ask() {
      case "$2" in
        MENU_CHOICE) MENU_CHOICE=4 ;;
        SUBMENU_CHOICE) SUBMENU_CHOICE=2 ;;
      esac
    }
    menu
    [ "$MODE" = "podkop_backup" ] && grep -q "^MODE='podkop_backup'$" "$CONF"
  )
}
assert_success "menu -> Podkop submenu -> backup mode is saved" menu_submenu_saves_service_mode

# Mac-side list backup/restore (tools/warren-settings.sh): parse, snapshot, uci batch.
SETTINGS_DIR="$TEST_TMP/settings"
mkdir -p "$SETTINGS_DIR"
cat > "$SETTINGS_DIR/router.uci" <<'SETTINGS_EOF'
config settings 'settings'
	option dns_type 'doh'
	list source_network_interfaces 'br-lan'
	list routing_excluded_ips '192.168.1.188'

config section 'main'
	option connection_type 'proxy'
	option user_domain_list_type 'dynamic'
	list community_lists 'cloudflare'
	list user_domains 'github.com'
	list user_domains 'o'\''reilly.com'
	list fully_routed_ips '192.168.1.137'
	list urltest_proxy_links 'vless://secret@1.2.3.4:443'

config section 'Exclusion'
	option connection_type 'exclusion'
	list user_domains 'gosuslugi.ru'
SETTINGS_EOF

cat > "$SETTINGS_DIR/live.uci" <<'SETTINGS_EOF'
config settings 'settings'
	option dns_type 'doh'

config section 'main'
	option connection_type 'proxy'
	list user_domains 'only-on-router.example'
SETTINGS_EOF

settings_tool() {
  WARREN_SETTINGS_LIB_ONLY=1 sh -c '
    set -eu
    . "$1/tools/warren-settings.sh"
    WS_TMP="$2/tmp"
    mkdir -p "$WS_TMP"
    shift 2
    "$@"
  ' _ "$PROJECT_DIR" "$SETTINGS_DIR" "$@"
}

settings_build_snapshot() {
  rm -rf "$SETTINGS_DIR/snap" "$SETTINGS_DIR/tmp"
  mkdir -p "$SETTINGS_DIR/snap"
  WARREN_SETTINGS_LIB_ONLY=1 sh -c '
    set -eu
    . "$1/tools/warren-settings.sh"
    WS_TMP="$2/tmp"
    mkdir -p "$WS_TMP"
    warren_settings_parse_export < "$2/router.uci" > "$WS_TMP/router.tsv"
    warren_settings_parse_export < "$2/live.uci" > "$WS_TMP/live.tsv"
    warren_settings_write_lists "$WS_TMP/router.tsv" "$2/snap"
  ' _ "$PROJECT_DIR" "$SETTINGS_DIR"
}
assert_success "settings backup builds a snapshot from uci export" settings_build_snapshot

assert_eq "list	main	section	user_domains	2" \
  "$(awk -F'\t' '$1 == "main.user_domains.txt" { print $2 "\t" $3 "\t" $4 "\t" $5 "\t" $6 }' \
     "$SETTINGS_DIR/snap/lists/index.tsv")" \
  "user domain list is captured with its section and kind"

assert_eq "192.168.1.188" "$(cat "$SETTINGS_DIR/snap/lists/settings.routing_excluded_ips.txt")" \
  "podkop bypass IPs are captured"

assert_eq "gosuslugi.ru" "$(cat "$SETTINGS_DIR/snap/lists/Exclusion.user_domains.txt")" \
  "extra sections (Exclusion) keep their own lists"

assert_eq "o'reilly.com" "$(sed -n '2p' "$SETTINGS_DIR/snap/lists/main.user_domains.txt")" \
  "quoted values are unescaped on save"

settings_no_secrets_in_snapshot() {
  ! grep -rq "urltest_proxy_links\|source_network_interfaces" "$SETTINGS_DIR/snap/lists/"
}
assert_success "proxy links and Warren-managed interfaces stay out of the list backup" \
  settings_no_secrets_in_snapshot

settings_commands() {
  settings_tool warren_settings_restore_commands "$SETTINGS_DIR/snap" "$SETTINGS_DIR/tmp/live.tsv" "$1"
}

assert_eq "1" "$(settings_commands replace | grep -c "^set podkop.Exclusion=section$")" \
  "a missing section is created once"

assert_eq "set podkop.Exclusion.connection_type='exclusion'" \
  "$(settings_commands replace | sed -n '2p')" \
  "a created section gets its connection_type back"

assert_eq "add_list podkop.main.user_domains='o'\''reilly.com'" \
  "$(settings_commands replace | grep "reilly")" \
  "values are re-quoted for uci batch"

assert_eq "0" "$(settings_commands replace | grep -c "only-on-router.example")" \
  "replace mode drops entries that are only on the router"

assert_eq "1" "$(settings_commands merge | grep -c "only-on-router.example")" \
  "merge mode keeps entries that are only on the router"

assert_eq "set podkop.main.user_domain_list_type='dynamic'" \
  "$(settings_commands replace | grep "user_domain_list_type")" \
  "scalar list-type options are restored with set, not add_list"

settings_plan_reports_diff() {
  settings_tool warren_settings_plan "$SETTINGS_DIR/snap" "$SETTINGS_DIR/tmp/live.tsv" replace |
    grep -q "podkop.main.user_domains: .* (+2 / -1)"
}
assert_success "restore plan counts additions and removals per option" settings_plan_reports_diff

# Network retry and download-integrity behavior.
RETRY_BIN="$TEST_TMP/retry-bin"
RETRY_COUNT="$TEST_TMP/retry-count"
RETRY_DELAYS="$TEST_TMP/retry-delays"
RETRY_OUT="$TEST_TMP/retry-output"
mkdir -p "$RETRY_BIN"
cat > "$RETRY_BIN/wget" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "--version" ]; then
  [ -n "${WARREN_TEST_WGET_GNU:-}" ] && printf "GNU Wget 1.24.5\n" && exit 0
  exit 1
fi
[ -z "${WARREN_TEST_WGET_ARGS:-}" ] || printf "%s\n" "$*" > "$WARREN_TEST_WGET_ARGS"
out=""
prev=""
for arg in "$@"; do
  case "$prev" in -qO|-O) out="$arg" ;; esac
  prev="$arg"
done
count_file="${WARREN_TEST_RETRY_COUNT:?}"
count="$(cat "$count_file" 2>/dev/null || printf 0)"
count=$((count + 1))
printf "%s\n" "$count" > "$count_file"
[ "$count" -ge "${WARREN_TEST_SUCCEED_ON:-1}" ] || exit 1
printf "%s" "${WARREN_TEST_PAYLOAD:-payload}" > "$out"
EOF
chmod +x "$RETRY_BIN/wget"

retry_recovers_after_temporary_failure() {
  (
    PATH="$RETRY_BIN:$PATH"
    WARREN_TEST_RETRY_COUNT="$RETRY_COUNT"
    WARREN_TEST_SUCCEED_ON=3
    WARREN_TEST_PAYLOAD="verified payload"
    export PATH WARREN_TEST_RETRY_COUNT WARREN_TEST_SUCCEED_ON WARREN_TEST_PAYLOAD
    sleep() { printf "%s\n" "$1" >> "$RETRY_DELAYS"; }
    rm -f "$RETRY_COUNT" "$RETRY_DELAYS" "$RETRY_OUT"
    expected_sha="$(printf "%s" "$WARREN_TEST_PAYLOAD" | sha256sum | awk '{print $1}')"
    warren_download_retry "https://example.invalid/payload" "$RETRY_OUT" "$expected_sha" "test payload" &&
      [ "$(cat "$RETRY_COUNT")" = "3" ] &&
      [ "$(tr '\n' ' ' < "$RETRY_DELAYS")" = "5 15 " ] &&
      [ "$(cat "$RETRY_OUT")" = "$WARREN_TEST_PAYLOAD" ]
  )
}
assert_success "temporary network failure retries with 5s/15s backoff" retry_recovers_after_temporary_failure

wget_timeout_flags() {
  (
    PATH="$RETRY_BIN:$PATH"
    WARREN_TEST_RETRY_COUNT="$RETRY_COUNT"
    WARREN_TEST_WGET_ARGS="$TEST_TMP/wget-args"
    export PATH WARREN_TEST_RETRY_COUNT WARREN_TEST_WGET_ARGS
    warren_wget -qO "$RETRY_OUT" https://example.invalid/a &&
      [ "$(cat "$WARREN_TEST_WGET_ARGS")" = "-T 20 -qO $RETRY_OUT https://example.invalid/a" ] &&
      WARREN_TEST_WGET_GNU=1 && export WARREN_TEST_WGET_GNU &&
      warren_wget -qO "$RETRY_OUT" https://example.invalid/b &&
      [ "$(cat "$WARREN_TEST_WGET_ARGS")" = "-T 20 --tries=1 -qO $RETRY_OUT https://example.invalid/b" ]
  )
}
assert_success "wget gets an inactivity timeout and GNU wget a single try" wget_timeout_flags

inet_waits_for_wan() {
  (
    PING_COUNT="$TEST_TMP/ping-count"
    rm -f "$PING_COUNT"
    ping() {
      n="$(cat "$PING_COUNT" 2>/dev/null || printf 0)"; n=$((n + 1))
      printf "%s\n" "$n" > "$PING_COUNT"
      [ "$n" -ge 5 ]
    }
    sleep() { :; }
    WARREN_DONE_SLEEP=0
    check_inet >/dev/null 2>&1 && [ "$(cat "$PING_COUNT")" = "5" ]
  )
}
assert_success "check_inet waits for WAN instead of failing on the first ping" inet_waits_for_wan

# AmneziaWG release resolver: transient probe failures retry, and a fallback
# release is used only when it ships the running kernel.
awg_stub_wget() {
  url=""; out=""; prev=""
  for arg in "$@"; do
    case "$prev" in -qO) out="$arg" ;; esac
    url="$arg"; prev="$arg"
  done
  case "$url" in
    */profiles.json)
      printf '{"linux_kernel":{"release":"1","version":"%s"}}' "${AWG_TEST_CANDIDATE_KERNEL:?}" > "$out" ;;
    */v25.12.5/*)
      n="$(cat "$AWG_TEST_COUNT" 2>/dev/null || printf 0)"; n=$((n + 1)); printf "%s" "$n" > "$AWG_TEST_COUNT"
      [ "$n" -gt "${AWG_TEST_EXACT_FAILS:-0}" ] ;;
    *) return 0 ;;
  esac
}

awg_select() {
  (
    AWG_TEST_COUNT="$TEST_TMP/awg-count"; rm -f "$AWG_TEST_COUNT"
    AWG_STAGE_DIR="$TEST_TMP/awg-stage"
    WARREN_RUNNING_KERNEL="6.12.94"
    warren_wget() { awg_stub_wget "$@"; }
    sleep() { :; }
    warren_awg_select_release 25.12.5 apk aarch64_generic rockchip armv8 | sed -n '1p'
  )
}

assert_eq "25.12.5|exact" "$(AWG_TEST_EXACT_FAILS=2 AWG_TEST_CANDIDATE_KERNEL=6.12.94 awg_select)" \
  "AWG exact release survives two transient probe failures"
assert_eq "" "$(AWG_TEST_EXACT_FAILS=999 AWG_TEST_CANDIDATE_KERNEL=6.12.74 awg_select)" \
  "AWG fallback built for another kernel is rejected"
assert_eq "25.12.4|fallback" "$(AWG_TEST_EXACT_FAILS=999 AWG_TEST_CANDIDATE_KERNEL=6.12.94 awg_select)" \
  "AWG fallback with the running kernel is accepted"

retry_rejects_tampered_payload() {
  (
    PATH="$RETRY_BIN:$PATH"
    WARREN_TEST_RETRY_COUNT="$RETRY_COUNT"
    WARREN_TEST_SUCCEED_ON=1
    WARREN_TEST_PAYLOAD="tampered"
    export PATH WARREN_TEST_RETRY_COUNT WARREN_TEST_SUCCEED_ON WARREN_TEST_PAYLOAD
    sleep() { :; }
    rm -f "$RETRY_COUNT" "$RETRY_OUT"
    warren_download_retry "https://example.invalid/payload" "$RETRY_OUT" \
      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" "tampered payload"
  )
}
assert_failure "tampered download is rejected after retries" retry_rejects_tampered_payload
assert_failure "rejected download is removed" test -e "$RETRY_OUT"

skip_hash_check_allows_dev_payload() {
  (
    PATH="$RETRY_BIN:$PATH"
    WARREN_TEST_RETRY_COUNT="$RETRY_COUNT"
    WARREN_TEST_SUCCEED_ON=1
    WARREN_TEST_PAYLOAD="dev payload"
    WARREN_SKIP_HASH_CHECK=1
    export PATH WARREN_TEST_RETRY_COUNT WARREN_TEST_SUCCEED_ON WARREN_TEST_PAYLOAD WARREN_SKIP_HASH_CHECK
    rm -f "$RETRY_COUNT" "$RETRY_OUT"
    warren_download_retry "https://example.invalid/payload" "$RETRY_OUT" "" "dev payload"
  )
}
assert_success "WARREN_SKIP_HASH_CHECK allows manifest-free dev download" skip_hash_check_allows_dev_payload

manifest_fixture="$TEST_TMP/SUMS.txt"
printf "%s  lib/common.sh\n" \
  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" > "$manifest_fixture"
assert_eq \
  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" \
  "$(warren_manifest_sha "$manifest_fixture" "lib/common.sh")" \
  "manifest resolves an exact payload path"

# Security hardening: dynamic prompt assignment and logs never execute or leak.
warren_set_var SECURITY_TEST_VALUE "literal;\$(touch $injection_marker)"
assert_eq "literal;\$(touch $injection_marker)" "$SECURITY_TEST_VALUE" "ask variable helper preserves shell-looking text"
assert_failure "ask variable helper cannot execute assigned text" test -e "$injection_marker"

: > "$LOG"
log "VPS_ROOT_PASSWORD=top-secret-value"
assert_failure "sensitive log value is redacted" grep -q "top-secret-value" "$LOG"
assert_success "sensitive log entry keeps a redaction marker" grep -q "\\*\\*\\*" "$LOG"

forget_vps_password_after_success() {
  VPS_ROOT_PASSWORD="temporary-root-password"
  save_conf
  vps_forget_root_password
  [ -z "$VPS_ROOT_PASSWORD" ] &&
    grep -q "^VPS_ROOT_PASSWORD=''$" "$CONF"
}
assert_success "successful VPS setup removes root password from config" forget_vps_password_after_success

# Shipped payloads install atomically and a missing payload stops the flow.
warren_install_payload warren-qos.init "$TEST_TMP/payload-install/warren-qos.init"
assert_success "payload installs byte-identical from payload/" \
  cmp -s "$PROJECT_DIR/payload/warren-qos.init" "$TEST_TMP/payload-install/warren-qos.init"
assert_failure "missing payload fails instead of writing an empty service" \
  sh -c '. "$1/lib/common.sh"; WARREN_PAYLOAD_DIR="$1/payload"; WARREN_WARN_SLEEP=0; LOG=/dev/null; warren_install_payload no-such-payload "$2/x" >/dev/null 2>&1' _ "$PROJECT_DIR" "$TEST_TMP"

# Remote Admin agent parses its config instead of sourcing it.
remote_agent_config_is_data() {
  ra_dir="$TEST_TMP/ra-config"; rm -rf "$ra_dir"; mkdir -p "$ra_dir"
  {
    printf "REMOTE_ADMIN_ROUTER_ID=r1\n"
    printf "REMOTE_ADMIN_ROUTER_NAME=My Router; touch %s/pwned\n" "$ra_dir"
    printf "REMOTE_ADMIN_ENDPOINTS='203.0.113.10:22'\n"
    printf "REMOTE_ADMIN_ROUTER_KEY_PATH=%s/key\n" "$ra_dir"
    printf "REMOTE_ADMIN_LOCAL_SSH_PORT=22x\n"
    printf "EVIL=\$(touch %s/pwned2)\n" "$ra_dir"
  } > "$ra_dir/agent.conf"
  out="$(WARREN_REMOTE_ADMIN_CONFIG="$ra_dir/agent.conf" \
    WARREN_REMOTE_ADMIN_RUNTIME_DIR="$ra_dir/run" \
    WARREN_REMOTE_ADMIN_LOG_FILE="$ra_dir/log" \
    sh "$PROJECT_DIR/payload/warren-remote-agent" status)" &&
    printf "%s\n" "$out" | grep -qx "ROUTER_NAME=My Router; touch $ra_dir/pwned" &&
    printf "%s\n" "$out" | grep -qx "ENDPOINTS=203.0.113.10:22" &&
    printf "%s\n" "$out" | grep -qx "LOCAL_SSH_PORT=2201" &&
    [ ! -e "$ra_dir/pwned" ] && [ ! -e "$ra_dir/pwned2" ]
}
assert_success "Remote Admin agent config values are data, not shell" remote_agent_config_is_data

remote_agent_start_test() (
  ra_dir="$TEST_TMP/ra-start"
  mkdir -p "$ra_dir/bin"
  export WARREN_REMOTE_ADMIN_CONFIG="$ra_dir/agent.conf" WARREN_REMOTE_ADMIN_RUNTIME_DIR="$ra_dir/run"
  export WARREN_REMOTE_ADMIN_LOG_FILE="$ra_dir/log" RA_ARGS="$ra_dir/args"
  agent="$PROJECT_DIR/payload/warren-remote-agent"
  printf '%s\n' 'REMOTE_ADMIN_ROUTER_ID=r1' 'REMOTE_ADMIN_ENDPOINTS=server.example.org:3322,spare.example.org' \
    "REMOTE_ADMIN_ROUTER_KEY_PATH=$ra_dir/key with spaces" > "$WARREN_REMOTE_ADMIN_CONFIG"
  printf '%s\n' '#!/bin/sh' 'printf "%s\n" "$@" > "$RA_ARGS"' 'exec sleep 15' > "$ra_dir/bin/ssh"
  chmod +x "$ra_dir/bin/ssh"
  cp "$ra_dir/bin/ssh" "$ra_dir/bin/autossh"
  PATH="$ra_dir/bin:$PATH"
  trap 'sh "$agent" stop' EXIT
  if sh "$agent" start 8081 8081 || sh "$agent" start 70000 8081; then return 1; fi
  sh "$agent" start 2222 8888 &&
    grep -Fxq "$ra_dir/key with spaces" "$RA_ARGS" &&
    grep -Fxq '3322' "$RA_ARGS" &&
    grep -Fxq '127.0.0.1:2222:127.0.0.1:22' "$RA_ARGS" &&
    grep -Fxq '127.0.0.1:8888:127.0.0.1:80' "$RA_ARGS" &&
    grep -Fxq 'root@server.example.org' "$RA_ARGS"
)
assert_success "Remote Admin start uses configured endpoint and distinct loopback ports" remote_agent_start_test

# Podkop Watchdog generated service and bounded recovery state machine.
WARREN_WATCHDOG_BIN="$TEST_TMP/warren-watchdog"
WARREN_WATCHDOG_INIT="$TEST_TMP/warren-watchdog.init"
WARREN_WATCHDOG_CONF="$TEST_TMP/warren-watchdog.conf"
WARREN_WATCHDOG_STATE="$TEST_TMP/warren-watchdog.state"
PODKOP_HEALTH_BIN="$TEST_TMP/podkop-health.sh"
watchdog_write_worker
watchdog_write_init
assert_success "generated Podkop Watchdog worker has valid POSIX syntax" sh -n "$WARREN_WATCHDOG_BIN"
assert_success "generated Podkop Watchdog init has valid POSIX syntax" sh -n "$WARREN_WATCHDOG_INIT"

WATCHDOG_TEST_BIN="$TEST_TMP/watchdog-bin"
WATCHDOG_HEALTHY="$TEST_TMP/watchdog-healthy"
WATCHDOG_RESTARTS="$TEST_TMP/watchdog-restarts"
mkdir -p "$WATCHDOG_TEST_BIN"
cat > "$WATCHDOG_TEST_BIN/ip" <<'EOF'
#!/bin/sh
printf "%s\n" "100: from all fwmark 0x2023 lookup 2023"
EOF
cat > "$WATCHDOG_TEST_BIN/podkop-init" <<'EOF'
#!/bin/sh
printf "%s\n" "${1:-}" >> "${WARREN_TEST_WATCHDOG_RESTARTS:?}"
mkdir -p "${PODKOP_HEALTH_PROC:?}/4242"
printf "sing-box\n" > "$PODKOP_HEALTH_PROC/4242/comm"
EOF
chmod +x "$WATCHDOG_TEST_BIN/ip" "$WATCHDOG_TEST_BIN/podkop-init"
WATCHDOG_PROC="$TEST_TMP/watchdog-proc"
{
  printf "WARREN_WATCHDOG_INTERVAL=1\n"
  printf "WARREN_WATCHDOG_RESTART_DELAY=0\n"
  printf "WARREN_WATCHDOG_STABLE_WINDOW=1\n"
} > "$WARREN_WATCHDOG_CONF"

watchdog_recovers_engine() {
  rm -rf "$WATCHDOG_HEALTHY" "$WATCHDOG_RESTARTS" "$WARREN_WATCHDOG_STATE" "$WATCHDOG_PROC"
  mkdir -p "$WATCHDOG_PROC"
  PATH="$WATCHDOG_TEST_BIN:$PATH" \
  WARREN_TEST_WATCHDOG_HEALTHY="$WATCHDOG_HEALTHY" \
  WARREN_TEST_WATCHDOG_RESTARTS="$WATCHDOG_RESTARTS" \
  WARREN_WATCHDOG_CONF="$WARREN_WATCHDOG_CONF" \
  WARREN_WATCHDOG_STATE="$WARREN_WATCHDOG_STATE" \
  WARREN_WATCHDOG_PODKOP_INIT="$WATCHDOG_TEST_BIN/podkop-init" \
  WARREN_WATCHDOG_HEALTH="$PODKOP_HEALTH_BIN" \
  PODKOP_HEALTH_PROC="$WATCHDOG_PROC" \
    "$WARREN_WATCHDOG_BIN" run-once
  grep -q "^STATUS=restarted$" "$WARREN_WATCHDOG_STATE" &&
    grep -q "^restart$" "$WATCHDOG_RESTARTS"
}
assert_success "Podkop Watchdog restarts a missing engine once" watchdog_recovers_engine

watchdog_waits_after_boot() {
  rm -rf "$WATCHDOG_RESTARTS" "$WARREN_WATCHDOG_STATE" "$WATCHDOG_PROC"
  mkdir -p "$WATCHDOG_PROC"
  printf "42.17 80.00\n" > "$TEST_TMP/uptime-early"
  PATH="$WATCHDOG_TEST_BIN:$PATH" \
  WARREN_TEST_WATCHDOG_RESTARTS="$WATCHDOG_RESTARTS" \
  WARREN_WATCHDOG_CONF="$WARREN_WATCHDOG_CONF" \
  WARREN_WATCHDOG_STATE="$WARREN_WATCHDOG_STATE" \
  WARREN_WATCHDOG_PODKOP_INIT="$WATCHDOG_TEST_BIN/podkop-init" \
  WARREN_WATCHDOG_HEALTH="$PODKOP_HEALTH_BIN" \
  WARREN_WATCHDOG_UPTIME_FILE="$TEST_TMP/uptime-early" \
  PODKOP_HEALTH_PROC="$WATCHDOG_PROC" \
    "$WARREN_WATCHDOG_BIN" run-once
  [ ! -e "$WATCHDOG_RESTARTS" ] && [ ! -e "$WARREN_WATCHDOG_STATE" ]
}
assert_success "Podkop Watchdog does not restart Podkop during the boot grace period" watchdog_waits_after_boot

watchdog_skips_self_recovered_podkop() {
  rm -rf "$WATCHDOG_RESTARTS" "$WARREN_WATCHDOG_STATE" "$WATCHDOG_PROC"
  mkdir -p "$WATCHDOG_PROC"
  sleep_bin="$TEST_TMP/watchdog-sleep-bin"; mkdir -p "$sleep_bin"
  # The engine comes back while the watchdog waits RESTART_DELAY.
  cat > "$sleep_bin/sleep" <<'EOF'
#!/bin/sh
mkdir -p "$PODKOP_HEALTH_PROC/4343" && printf "sing-box\n" > "$PODKOP_HEALTH_PROC/4343/comm"
EOF
  chmod +x "$sleep_bin/sleep"
  printf "WARREN_WATCHDOG_RESTART_DELAY=5\n" > "$TEST_TMP/watchdog-delay.conf"
  PATH="$sleep_bin:$WATCHDOG_TEST_BIN:$PATH" \
  WARREN_TEST_WATCHDOG_RESTARTS="$WATCHDOG_RESTARTS" \
  WARREN_WATCHDOG_CONF="$TEST_TMP/watchdog-delay.conf" \
  WARREN_WATCHDOG_STATE="$WARREN_WATCHDOG_STATE" \
  WARREN_WATCHDOG_PODKOP_INIT="$WATCHDOG_TEST_BIN/podkop-init" \
  WARREN_WATCHDOG_HEALTH="$PODKOP_HEALTH_BIN" \
  PODKOP_HEALTH_PROC="$WATCHDOG_PROC" \
    "$WARREN_WATCHDOG_BIN" run-once
  grep -q "^STATUS=healthy$" "$WARREN_WATCHDOG_STATE" && [ ! -e "$WATCHDOG_RESTARTS" ]
}
assert_success "Podkop Watchdog does not restart a Podkop that recovered during the delay" watchdog_skips_self_recovered_podkop

watchdog_stops_after_three_failures() {
  rm -rf "$WATCHDOG_HEALTHY" "$WATCHDOG_RESTARTS" "$WATCHDOG_PROC"
  mkdir -p "$WATCHDOG_PROC"
  {
    printf "STATUS=backoff\n"
    printf "LAST_CHECK=1\n"
    printf "LAST_RESTART=1\n"
    printf "RESTART_COUNT=3\n"
    printf "FAILURE_COUNT=3\n"
    printf "BACKOFF_UNTIL=0\n"
    printf "STABLE_SINCE=0\n"
    printf "LAST_REASON=sing-box-not-running\n"
  } > "$WARREN_WATCHDOG_STATE"
  PATH="$WATCHDOG_TEST_BIN:$PATH" \
  WARREN_TEST_WATCHDOG_HEALTHY="$WATCHDOG_HEALTHY" \
  WARREN_TEST_WATCHDOG_RESTARTS="$WATCHDOG_RESTARTS" \
  WARREN_WATCHDOG_CONF="$WARREN_WATCHDOG_CONF" \
  WARREN_WATCHDOG_STATE="$WARREN_WATCHDOG_STATE" \
  WARREN_WATCHDOG_PODKOP_INIT="$WATCHDOG_TEST_BIN/podkop-init" \
  WARREN_WATCHDOG_HEALTH="$PODKOP_HEALTH_BIN" \
  PODKOP_HEALTH_PROC="$WATCHDOG_PROC" \
    "$WARREN_WATCHDOG_BIN" run-once >/dev/null 2>&1 || true
  grep -q "^STATUS=exhausted$" "$WARREN_WATCHDOG_STATE" &&
    [ ! -e "$WATCHDOG_RESTARTS" ]
}
assert_success "Podkop Watchdog stops after three rapid failures" watchdog_stops_after_three_failures

# --- TG bot: Vivpn --------------------------------------------------------
TG_BOT_BIN="$PROJECT_DIR/payload/warren-tg-bot"
CORP_TMP="$TEST_TMP/corp"
mkdir -p "$CORP_TMP"

CORP_DNSMASQ="$CORP_TMP/dnsmasq.conf"
cat > "$CORP_DNSMASQ" <<'EOF'
# corp-vpn-gateway
server=/vpn.example.com/8.8.8.8
# corp-vpn-dns: корп-имена резолвим через DNS, приехавший по туннелю.
server=/wiki.example.com/10.242.112.11
server=/wiki.example.com/10.242.112.12
server=/jira.example.com/10.242.112.11
rebind-domain-ok=/wiki.example.com/jira.example.com/
# end corp-vpn-dns
EOF

# Заглушка vivpn: пишет свои аргументы в файл, печатает цветную строку,
# как настоящий, и читает stdin — так видно зависание, если бот его не закроет.
CORP_FAKE_VIVPN="$CORP_TMP/vivpn"
cat > "$CORP_FAKE_VIVPN" <<'EOF'
#!/bin/sh
printf "%s\n" "$*" > "$VIVPN_ARGS_FILE"
printf '  \033[0;32m✓\033[0m  готово: %s\n' "$*"
read -r _ignored
exit "${VIVPN_FAKE_RC:-0}"
EOF
chmod +x "$CORP_FAKE_VIVPN"

corp_bot_env() {
  WARREN_TG_BOT_LIB_ONLY=1 \
  WARREN_TG_BOT_VIVPN="$CORP_FAKE_VIVPN" \
  WARREN_TG_BOT_CORP_DNSCONF="$CORP_DNSMASQ" \
  VIVPN_ARGS_FILE="$CORP_TMP/args" \
    sh -c '. "$1"; eval "$2"' sh "$TG_BOT_BIN" "$1"
}

assert_success "TG bot sources cleanly in library-only mode" \
  env WARREN_TG_BOT_LIB_ONLY=1 sh -c '. "$1"' sh "$TG_BOT_BIN"

assert_eq "wiki.example.com jira.example.com" \
  "$(corp_bot_env 'corp_dns_names | tr "\n" " " | sed "s/ $//"')" \
  "TG bot still reads corp DNS names written only as server= lines"

# vivpn keeps the names in "# corp-vpn-name=" comments and drops the server=
# lines while the tunnel is down, so the list must survive without them.
CORP_DNSMASQ_UNBOUND="$CORP_TMP/dnsmasq-unbound.conf"
cat > "$CORP_DNSMASQ_UNBOUND" <<'EOF'
# corp-vpn-dns: привязки нет, имена резолвятся публично.
# corp-vpn-name=wiki.example.com
# corp-vpn-name=jira.example.com
# end corp-vpn-dns
EOF

corp_unbound_env() {
  WARREN_TG_BOT_LIB_ONLY=1 \
  WARREN_TG_BOT_VIVPN="$CORP_FAKE_VIVPN" \
  WARREN_TG_BOT_CORP_DNSCONF="$CORP_DNSMASQ_UNBOUND" \
  VIVPN_ARGS_FILE="$CORP_TMP/args" \
    sh -c '. "$1"; eval "$2"' sh "$TG_BOT_BIN" "$1"
}

assert_eq "wiki.example.com jira.example.com" \
  "$(corp_unbound_env 'corp_dns_names | tr "\n" " " | sed "s/ $//"')" \
  "TG bot keeps the corp name list when the tunnel is down and server= lines are gone"

assert_success "TG bot reports the corp names as bound while server= lines are there" \
  corp_bot_env 'corp_dns_bound'

assert_failure "TG bot reports no corp DNS binding when server= lines are gone" \
  corp_unbound_env 'corp_dns_bound'

assert_eq "  ✓  готово: status" \
  "$(printf '  \033[0;32m✓\033[0m  готово: status\n' | corp_bot_env 'strip_ansi')" \
  "TG bot strips ANSI colours out of vivpn output"

corp_run_captures_output_and_code() {
  out="$(corp_bot_env 'export VIVPN_FAKE_RC=3; corp_run up; printf "rc=%s out=%s" "$?" "$CORP_OUT"')"
  [ "$out" = "rc=3 out=  ✓  готово: up" ]
}
assert_success "TG bot keeps the vivpn exit code and closes its stdin" corp_run_captures_output_and_code

corp_dns_del_uses_the_name_behind_the_index() {
  corp_bot_env 'corp_dns_del_index 2' >/dev/null 2>&1 || true
  [ "$(cat "$CORP_TMP/args" 2>/dev/null)" = "dns del jira.example.com" ]
}
assert_success "TG bot deletes the corp DNS name that the button index points at" \
  corp_dns_del_uses_the_name_behind_the_index

corp_dns_add_rejects_a_bare_word() {
  corp_bot_env 'corp_dns_add_name wiki'
  [ "$?" -eq 3 ]
}
assert_success "TG bot refuses a corp DNS entry that is not a full name" corp_dns_add_rejects_a_bare_word

corp_available_follows_the_vivpn_binary() {
  corp_bot_env 'corp_available' || return 1
  WARREN_TG_BOT_LIB_ONLY=1 WARREN_TG_BOT_VIVPN="$CORP_TMP/absent" \
    sh -c '. "$1"; corp_available' sh "$TG_BOT_BIN" && return 1
  return 0
}
assert_success "TG bot hides Vivpn when vivpn is not installed" corp_available_follows_the_vivpn_binary

CORP_STATE_VIVPN="$CORP_TMP/state-vivpn"
cat > "$CORP_STATE_VIVPN" <<'EOF'
#!/bin/sh
case "$1" in
  capabilities)
    case "${FAKE_CAPS:-new}" in
      new) printf 'state-v1\n' ;;
      extended) printf 'state-v1\notp-socket-v1\n' ;;
      old) printf 'неизвестная команда: capabilities\n'; exit 1 ;;
      *) exit 1 ;;
    esac ;;
  state) printf '%s\n' "${FAKE_STATE:-down}"; exit "${FAKE_STATE_RC:-0}" ;;
  up) : > "$FAKE_ATTEMPT" ;;
esac
EOF
chmod +x "$CORP_STATE_VIVPN"
mkdir -p "$CORP_TMP/bin"
cat > "$CORP_TMP/bin/ip" <<'EOF'
#!/bin/sh
[ "${FAKE_IP_UP:-0}" = 1 ] && printf '    inet 10.0.0.1/32\n'
EOF
chmod +x "$CORP_TMP/bin/ip"

corp_state_protocol_cases() {
  PATH="$CORP_TMP/bin:$PATH" WARREN_TG_BOT_LIB_ONLY=1 \
  WARREN_TG_BOT_VIVPN="$CORP_STATE_VIVPN" FAKE_ATTEMPT="$CORP_TMP/attempt" \
    sh -c '
      . "$1"
      FAKE_STATE=up; export FAKE_STATE
      corp_is_up || exit 1
      FAKE_CAPS=extended; export FAKE_CAPS
      corp_is_up || exit 1
      FAKE_CAPS=new
      FAKE_STATE=down; corp_is_up; [ "$?" = 1 ] || exit 1
      FAKE_STATE=error; corp_is_up; [ "$?" = 2 ] || exit 1
      FAKE_STATE=up; FAKE_STATE_RC=1; export FAKE_STATE_RC
      corp_is_up; [ "$?" = 2 ] || exit 1
      FAKE_CAPS=old; FAKE_IP_UP=1; export FAKE_CAPS FAKE_IP_UP
      corp_is_up || exit 1
      FAKE_IP_UP=0; corp_is_up; [ "$?" = 1 ] || exit 1
      FAKE_CAPS=broken; corp_is_up; [ "$?" = 2 ] || exit 1
      send_keyboard() { :; }
      corp_menu_keyboard() { :; }
      corp_do_up 1 123456
      [ ! -e "$FAKE_ATTEMPT" ]
    ' sh "$TG_BOT_BIN"
}
assert_success "TG bot reads backend state and refuses login when state is unknown" corp_state_protocol_cases

every_corp_button_has_a_handler() {
  grep -o 'callback_data:"corp[a-z_]*"' "$TG_BOT_BIN" |
    sed 's/.*callback_data:"//; s/"//' | sort -u |
    while IFS= read -r cb; do
      [ -n "$cb" ] || continue
      grep -q "^    ${cb})" "$TG_BOT_BIN" || {
        printf "no handler for callback %s\n" "$cb" >&2
        exit 1
      }
    done
}
assert_success "every Vivpn button has a callback handler in the TG bot" \
  every_corp_button_has_a_handler

# Кнопка «Принять» появляется только на код 10 (сменился и прошёл проверку)
# и не несёт пин: vivpn cert accept проверяет сертификат заново.
corp_cert_offers_accept_only_when_verified() {
  corp_bot_env 'corp_cert_keyboard 10' | grep -q '"callback_data":"corp_cert_accept"' || return 1
  for rc in 0 11 12; do
    corp_bot_env "corp_cert_keyboard $rc" | grep -q 'corp_cert_accept' && return 1
  done
  return 0
}
assert_success "TG bot offers to accept a server certificate only after vivpn verified it" \
  corp_cert_offers_accept_only_when_verified

# Регрессия: пустое поле в середине TSV съедалось IFS=<tab> в ash, и
# callback_data приезжала в message_id — все кнопки отвечали "Неизвестная кнопка".
cat > "$CORP_TMP/updates.json" <<'EOF'
{"result":[
 {"update_id":10,"callback_query":{"id":"CB1","data":"corp_menu","message":{"chat":{"id":4242}}}},
 {"update_id":11,"message":{"message_id":77,"chat":{"id":4242},"text":"wiki.example.com"}}
]}
EOF

parse_update_field() {
  wanted_kind="$1"
  wanted_field="$2"
  corp_bot_env "updates_tsv_filter" > "$CORP_TMP/filter.jq"
  jq -r -f "$CORP_TMP/filter.jq" < "$CORP_TMP/updates.json" |
    while IFS='	' read -r update_id kind chat_id callback_id message_id payload; do
      [ "$kind" = "$wanted_kind" ] || continue
      [ "$callback_id" != "-" ] || callback_id=""
      [ "$message_id" != "-" ] || message_id=""
      case "$wanted_field" in
        callback_id) printf "%s" "$callback_id" ;;
        message_id)  printf "%s" "$message_id" ;;
        payload)     printf "%s" "$payload" ;;
        chat_id)     printf "%s" "$chat_id" ;;
      esac
      return 0
    done
}

if command -v jq >/dev/null 2>&1; then
  assert_eq "corp_menu" "$(parse_update_field callback payload)" \
    "TG bot keeps callback_data in the payload field"
  assert_eq "CB1" "$(parse_update_field callback callback_id)" \
    "TG bot keeps the callback id"
  assert_eq "" "$(parse_update_field callback message_id)" \
    "TG bot leaves message_id empty for a callback"
  assert_eq "wiki.example.com" "$(parse_update_field message payload)" \
    "TG bot keeps message text in the payload field"
  assert_eq "77" "$(parse_update_field message message_id)" \
    "TG bot keeps the message id so an OTP message can be deleted"
  assert_eq "" "$(parse_update_field message callback_id)" \
    "TG bot leaves callback_id empty for a message"
else
  printf "# jq not installed, skipping TG bot update-parsing tests\n"
fi


# ── M19: AmneziaWG obfuscation by default ───────────────────────────────────
AWG_T="$TEST_TMP/awg"
mkdir -p "$AWG_T/bin" "$AWG_T/clients"
cat > "$AWG_T/bin/uci" <<'EOF'
#!/bin/sh
# Fake uci over a "key='value'" file: [-q] get <key> | show <package>
[ "$1" = "-q" ] && shift
case "$1" in
  get) v="$(grep "^$2=" "$FAKE_UCI_DB" 2>/dev/null | head -n1)" || exit 1
       [ -n "$v" ] || exit 1
       printf "%s\n" "${v#*=}" | sed "s/^'//; s/'\$//" ;;
  show) grep "^$2[.=]" "$FAKE_UCI_DB" 2>/dev/null ;;
  *) exit 0 ;;
esac
EOF
cat > "$AWG_T/bin/ip" <<'EOF'
#!/bin/sh
cat "$FAKE_IP_ADDR" 2>/dev/null
EOF
printf '#!/bin/sh\nexit 0\n' > "$AWG_T/bin/netstat"
chmod +x "$AWG_T/bin/uci" "$AWG_T/bin/ip" "$AWG_T/bin/netstat"

# Router with prod-like wg0 on 10.10.10.0/24:51820 and no awg0 yet.
AWG_DB_FRESH="$AWG_T/fresh.db"
cat > "$AWG_DB_FRESH" <<'EOF'
network.wg0=interface
network.wg0.listen_port='51820'
network.wg0.addresses='10.10.10.1/24'
network.@wireguard_wg0[0].allowed_ips='10.10.10.2/32'
EOF
AWG_IP_FRESH="$AWG_T/ip.txt"
printf '5: wg0    inet 10.10.10.1/24 scope global wg0\n' > "$AWG_IP_FRESH"

AWG_DB_SET="$AWG_T/set.db"
cat "$AWG_DB_FRESH" > "$AWG_DB_SET"
cat >> "$AWG_DB_SET" <<'EOF'
network.awg0=interface
network.awg0.proto='amneziawg'
network.awg0.listen_port='41234'
network.awg0.addresses='10.10.20.1/24'
network.awg0.awg_jc='6'
network.awg0.awg_jmin='55'
network.awg0.awg_jmax='700'
network.awg0.awg_s1='33'
network.awg0.awg_s2='121'
network.awg0.awg_h1='123456789'
network.awg0.awg_h2='223456789'
network.awg0.awg_h3='323456789'
network.awg0.awg_h4='423456789'
EOF

awg_env() (
  PATH="$AWG_T/bin:$PATH"
  FAKE_UCI_DB="$1" FAKE_IP_ADDR="$AWG_IP_FRESH"
  export PATH FAKE_UCI_DB FAKE_IP_ADDR
  AWG_SERVER_NET_PREFIX="" AWG_LISTEN_PORT=""
  AWG_JC="" AWG_JMIN="" AWG_JMAX="" AWG_S1="" AWG_S2="" AWG_H1="" AWG_H2="" AWG_H3="" AWG_H4=""
  shift
  "$@"
)

awg_generated_ok() {
  awg_generate_obfuscation
  [ "$GEN_JC" -ge 4 ] && [ "$GEN_JC" -le 8 ] || return 1
  [ "$GEN_JMIN" -ge 40 ] && [ "$GEN_JMIN" -lt "$GEN_JMAX" ] && [ "$GEN_JMAX" -le 1000 ] || return 1
  [ "$GEN_S1" -ge 15 ] && [ "$GEN_S1" -le 150 ] && [ "$GEN_S2" -ge 15 ] && [ "$GEN_S2" -le 150 ] || return 1
  [ $((GEN_S1 + 56)) -ne "$GEN_S2" ] || return 1
  for h in "$GEN_H1" "$GEN_H2" "$GEN_H3" "$GEN_H4"; do
    [ "$h" -ge 5 ] && [ "$h" -le 2147483647 ] || return 1
  done
  [ "$(printf "%s\n%s\n%s\n%s\n" "$GEN_H1" "$GEN_H2" "$GEN_H3" "$GEN_H4" | sort -u | wc -l | tr -d ' ')" = "4" ]
}

awg_generator_holds_constraints() {
  i=0
  while [ "$i" -lt 40 ]; do
    awg_generated_ok || return 1
    i=$((i + 1))
  done
}
assert_success "M19: generated AWG obfuscation keeps H distinct, S1+56!=S2 and ranges (40 runs)" \
  awg_generator_holds_constraints

# Регрессия 2026-11-06: на OpenWrt 25.12 нет od, а awk-фолбэк выдавал константу 2^31-1,
# из-за чего цикл подбора различных H висел вечно.
awg_rand_spreads() {
  vals=""
  i=0
  while [ "$i" -lt 20 ]; do
    vals="$vals
$(awg_rand 5 2147483647)"
    i=$((i + 1))
  done
  [ "$(printf "%s\n" "$vals" | sed '/^$/d' | sort -u | wc -l | tr -d ' ')" -ge 18 ]
}
assert_success "M19: awg_rand gives spread values over the full H range (no constant fallback)" awg_rand_spreads
assert_failure "M19: awg_rand does not depend on od or awk (absent/broken on BusyBox 25.12)" \
  grep -Eq 'od -An|awk -v s=' "$PROJECT_DIR/lib/amneziawg.sh"

awg_legacy_is_wg() (
  AWG_S1=0 AWG_S2=0 AWG_H1=1 AWG_H2=2 AWG_H3=3 AWG_H4=4
  awg_obfuscation_is_wg_compatible
)
assert_success "M19: legacy defaults are detected as WireGuard-compatible" awg_legacy_is_wg

awg_generated_not_wg() (
  awg_generate_obfuscation
  AWG_S1="$GEN_S1" AWG_S2="$GEN_S2" AWG_H1="$GEN_H1" AWG_H2="$GEN_H2" AWG_H3="$GEN_H3" AWG_H4="$GEN_H4"
  ! awg_obfuscation_is_wg_compatible
)
assert_success "M19: generated obfuscation is not WireGuard-compatible" awg_generated_not_wg

awg_params_from_uci() {
  ensure_awg_obfuscation_defaults
  awg_load_server_params
  printf "%s|%s|%s|%s|%s|%s|%s" "$AWG_JC" "$AWG_S1" "$AWG_S2" "$AWG_H4" "$AWG_SERVER_NET_PREFIX" "$AWG_SERVER_IP" "$AWG_LISTEN_PORT"
}
assert_eq "6|33|121|423456789|10.10.20|10.10.20.1|41234" "$(awg_env "$AWG_DB_SET" awg_params_from_uci)" \
  "M19: existing server params (obfuscation, subnet, port) are read from UCI, not regenerated"

awg_fresh_alloc() {
  awg_load_server_params 1
  ensure_awg_obfuscation_defaults
  [ "$AWG_SERVER_NET_PREFIX" = "10.10.20" ] || { echo "prefix=$AWG_SERVER_NET_PREFIX"; return 1; }
  [ "$AWG_LISTEN_PORT" -ge 20000 ] && [ "$AWG_LISTEN_PORT" -le 60000 ] || { echo "port=$AWG_LISTEN_PORT"; return 1; }
  [ "$AWG_S1" != "0" ] && [ "$AWG_H1" != "1" ] || return 1
  echo ok
}
assert_eq "ok" "$(awg_env "$AWG_DB_FRESH" awg_fresh_alloc)" \
  "M19: fresh awg0 next to wg0 gets 10.10.20.0/24, random port 20000-60000 and generated obfuscation"

assert_eq "router.example.com:41234|1.2.3.4:5555" \
  "$(AWG_LISTEN_PORT=41234; printf "%s|%s" "$(awg_endpoint_with_port router.example.com)" "$(awg_endpoint_with_port 1.2.3.4:5555)")" \
  "M19: endpoint without port gets the server port, explicit port is kept"

awg_rotate_rewrites_conf() (
  f="$AWG_T/clients/phone.conf"
  cat > "$f" <<'EOF'
[Interface]
PrivateKey = CLIENTKEY=
Address = 10.10.20.2/32
DNS = 10.10.20.1
Jc = 4
Jmin = 40
Jmax = 70
S1 = 0
S2 = 0
H1 = 1
H2 = 2
H3 = 3
H4 = 4

[Peer]
PublicKey = SERVERKEY=
Endpoint = router.example.com:41234
EOF
  AWG_JC=7 AWG_JMIN=50 AWG_JMAX=600 AWG_S1=20 AWG_S2=90 AWG_H1=11 AWG_H2=22 AWG_H3=33 AWG_H4=44
  awg_rewrite_client_obfuscation "$f" || return 1
  grep -qx "PrivateKey = CLIENTKEY=" "$f" && grep -qx "Jc = 7" "$f" && grep -qx "S2 = 90" "$f" &&
    grep -qx "H4 = 44" "$f" && grep -qx "Endpoint = router.example.com:41234" "$f"
)
assert_success "M19: rotation rewrites obfuscation in client conf and keeps keys/endpoint" awg_rotate_rewrites_conf

# Регрессия 2026-11-06: каждый create/delete клиента делал network restart — WAN дома
# падал на ~35 с, Podkop оставался сломанным, а watchdog выжигал бюджет перезапусков.
assert_failure "AWG client changes never restart the whole network (lib + TG bot)" \
  grep -n '/etc/init.d/network restart' "$PROJECT_DIR/lib/amneziawg.sh" "$PROJECT_DIR/payload/warren-tg-bot"

tg_awg_env() {
  PATH="$AWG_T/bin:$PATH" FAKE_UCI_DB="$1" WARREN_TG_BOT_LIB_ONLY=1 \
    sh -c '. "$1"; eval "$2"' sh "$TG_BOT_BIN" "$2"
}
assert_eq "33|121|423456789|10.10.20.1" \
  "$(tg_awg_env "$AWG_DB_SET" 'amz_load_server_params; amz_obfuscation_defaults && printf "%s|%s|%s|%s" "$AWG_S1" "$AWG_S2" "$AWG_H4" "$AWG_SERVER_IP"')" \
  "M19: TG bot takes obfuscation and server address from UCI, same as shell"
assert_eq "refused" \
  "$(tg_awg_env "$AWG_DB_FRESH" 'amz_obfuscation_defaults 2>/dev/null && echo issued || echo refused')" \
  "M19: TG bot refuses to issue a config when awg0 obfuscation is missing in UCI"

# --- Location id in the Podkop name --------------------------------------
# Podkop shows the VLESS link fragment (getProxyUrlName), so the location tag
# has to ride on CLIENT_COMMENT / vps_client_name.
assert_eq "USA" "$(VPS_LOCATION=' usa ' vps_location_code)" \
  "location id is normalised to upper case without spaces"
assert_eq "GE" "$(VPS_LOCATION='ge/!' vps_location_code)" \
  "location id drops characters that would break the link fragment"
assert_eq "" "$(VPS_LOCATION='' vps_location_code)" \
  "empty location id stays empty"
assert_eq "203.0.113.10-FI" "$(VPS_HOST=203.0.113.10 VPS_LOCATION=fi vps_client_name)" \
  "client name carries the location id for Podkop"
assert_eq "203.0.113.10" "$(VPS_HOST=203.0.113.10 VPS_LOCATION= vps_client_name)" \
  "client name stays unchanged when no location id is set"

vless_link_carries_location() (
  VPS_HOST=203.0.113.10 VPS_LOCATION=kz
  CLIENT_UUID=11111111-2222-4333-8444-555555555555 CLIENT_FLOW=xtls-rprx-vision
  INBOUND_PORT=443 REALITY_PUBLIC_KEY=pbk REALITY_FINGERPRINT=chrome
  REALITY_SERVER_NAME_1=login.vk.com SID_PRIMARY=abcd
  CLIENT_COMMENT="$(vps_client_name)"
  runtime_state_set() { :; }
  build_vless_link || return 1
  case "$VLESS_LINK" in
    *"#203.0.113.10-KZ") return 0 ;;
    *) printf "%s\n" "$VLESS_LINK" >&2; return 1 ;;
  esac
)
assert_success "VLESS link fragment ends with the location id" vless_link_carries_location

# ── Podkop user domain lists: text (user_domains_text) and dynamic ──────────
PK_T="$TEST_TMP/podkop-lists"
mkdir -p "$PK_T/bin" "$PK_T/db"
# Fake uci: each key is a file under $FAKE_UCI_DIR, lists get a .list file.
# Keeps newlines, so a text list survives the round trip like on the router.
cat > "$PK_T/bin/uci" <<'EOF'
#!/bin/sh
[ "$1" = "-q" ] && shift
cmd="$1"
key="${2%%=*}"
val="${2#*=}"
file="$FAKE_UCI_DIR/$key"
case "$cmd" in
  get)
    if [ -f "$file.list" ]; then tr '\n' ' ' < "$file.list" | sed 's/ $//'; printf '\n'; exit 0; fi
    [ -f "$file" ] || exit 1
    cat "$file" ;;
  set) printf '%s' "$val" > "$file" ;;
  add_list) printf '%s\n' "$val" >> "$file.list" ;;
  del) rm -f "$file" "$file.list" ;;
  *) exit 0 ;;
esac
EOF
chmod +x "$PK_T/bin/uci"

pk_env() (
  PATH="$PK_T/bin:$PATH"
  FAKE_UCI_DIR="$1"
  export PATH FAKE_UCI_DIR
  shift
  "$@"
)

pk_db() {
  rm -rf "$PK_T/db"
  mkdir -p "$PK_T/db"
}

pk_get() {
  pk_env "$PK_T/db" uci -q get "$1" 2>/dev/null || true
}

pk_domain_count() {
  pk_get podkop.main.user_domains_text | sed 's|//.*||' | tr ', ' '\n' | sed '/^$/d' | awk 'END { print NR }'
}

# Fresh install: no list type yet -> text, and all defaults land in one field.
pk_db
pk_env "$PK_T/db" podkop_ensure_user_domain_list_type
assert_eq "text" "$(pk_get podkop.main.user_domain_list_type)" \
  "fresh podkop gets the text list type"

pk_env "$PK_T/db" configure_podkop_user_domains >/dev/null
assert_eq "$(podkop_default_user_domains | wc -l | tr -d ' ')" "$(pk_domain_count)" \
  "default domains are written into user_domains_text"
assert_eq "1" "$(pk_get podkop.main.user_domains_text | grep -c '^// Warren: Roborock$')" \
  "the Warren block in the text list is marked with a comment"

pk_env "$PK_T/db" configure_podkop_user_domains >/dev/null
assert_eq "$(podkop_default_user_domains | wc -l | tr -d ' ')" "$(pk_domain_count)" \
  "a second run adds no duplicates to the text list"
assert_eq "1" "$(pk_get podkop.main.user_domains_text | grep -c '^// Warren: Roborock$')" \
  "a second run does not repeat the marker comment"

# Hand-typed text list with comments: kept as is, defaults appended after it.
pk_db
printf 'text' > "$PK_T/db/podkop.main.user_domain_list_type"
printf '%s' 'github.com
// личное
my.example.com files.roborock.com // уже через туннель' \
  > "$PK_T/db/podkop.main.user_domains_text"
pk_env "$PK_T/db" configure_podkop_user_domains >/dev/null
assert_eq "github.com" "$(pk_get podkop.main.user_domains_text | sed -n '1p')" \
  "hand-typed lines keep their place in the text list"
assert_eq "1" "$(pk_get podkop.main.user_domains_text | grep -c 'files.roborock.com')" \
  "a domain already present in the text list is not added twice"
assert_eq "1" "$(pk_get podkop.main.user_domains_text | grep -c '// личное')" \
  "user comments survive the merge"

# Dynamic list stays dynamic: the type is never switched under a filled list.
pk_db
printf 'dynamic' > "$PK_T/db/podkop.main.user_domain_list_type"
printf 'github.com\nmqtt-ru.roborock.com\n' > "$PK_T/db/podkop.main.user_domains.list"
pk_env "$PK_T/db" podkop_ensure_user_domain_list_type
assert_eq "dynamic" "$(pk_get podkop.main.user_domain_list_type)" \
  "an existing list type is never overwritten"
pk_env "$PK_T/db" configure_podkop_user_domains >/dev/null
assert_eq "dynamic" "$(pk_get podkop.main.user_domain_list_type)" \
  "a filled dynamic list is not silently switched to text"
assert_eq "" "$(pk_get podkop.main.user_domains_text)" \
  "nothing is written into the text field while the list is dynamic"
assert_eq "1" "$(pk_get podkop.main.user_domains | tr ' ' '\n' | grep -c '^mqtt-ru.roborock.com$')" \
  "an existing dynamic entry is not duplicated"
assert_eq "$(($(podkop_default_user_domains | wc -l) + 1))" \
  "$(pk_get podkop.main.user_domains | tr ' ' '\n' | sed '/^$/d' | wc -l | tr -d ' ')" \
  "missing defaults are appended to the dynamic list"

# ── Mac-side backup of a text list (podkop user_domains_text) ──────────────
TEXT_DIR="$TEST_TMP/settings-text"
mkdir -p "$TEXT_DIR/snap" "$TEXT_DIR/tmp"
cat > "$TEXT_DIR/router.uci" <<'TEXT_EOF'
config section 'main'
	option connection_type 'proxy'
	option user_domain_list_type 'text'
	option user_domains_text 'github.com
// o'\''reilly
oreilly.com steam.com'
	list fully_routed_ips '192.168.1.137'
TEXT_EOF
cat > "$TEXT_DIR/live.uci" <<'TEXT_EOF'
config section 'main'
	option connection_type 'proxy'
	option user_domains_text 'only-on-router.example'
TEXT_EOF

settings_text_tool() {
  WARREN_SETTINGS_LIB_ONLY=1 sh -c '
    set -eu
    . "$1/tools/warren-settings.sh"
    WS_TMP="$2/tmp"
    mkdir -p "$WS_TMP"
    warren_settings_parse_export < "$2/router.uci" > "$WS_TMP/router.tsv"
    warren_settings_parse_export < "$2/live.uci" > "$WS_TMP/live.tsv"
    warren_settings_write_lists "$WS_TMP/router.tsv" "$2/snap"
    shift 2
    "$@"
  ' _ "$PROJECT_DIR" "$TEXT_DIR" "$@"
}

assert_eq "text	main	section	user_domains_text	3" \
  "$(settings_text_tool true >/dev/null 2>&1; awk -F'\t' '$1 == "main.user_domains_text.txt" { print $2 "\t" $3 "\t" $4 "\t" $5 "\t" $6 }' \
     "$TEXT_DIR/snap/lists/index.tsv")" \
  "a multi-line text list is captured line by line, kind=text"

assert_eq "// o'reilly" "$(sed -n '2p' "$TEXT_DIR/snap/lists/main.user_domains_text.txt")" \
  "comments inside a text list are saved as their own lines"

settings_text_restore() {
  settings_text_tool warren_settings_restore_commands "$TEXT_DIR/snap" "$TEXT_DIR/tmp/live.tsv" "$1"
}

assert_eq "1" "$(settings_text_restore replace | grep -c "^set podkop.main.user_domains_text='github.com$")" \
  "a text list is restored by one multi-line set, not add_list"

assert_eq "0" "$(settings_text_restore replace | grep -c "add_list podkop.main.user_domains_text")" \
  "a text list never turns into add_list commands"

assert_eq "1" "$(settings_text_restore merge | grep -c "^only-on-router.example'$")" \
  "merge keeps a router-only line of the text list"

# --- Xray core pin ---------------------------------------------------------
# Xray едет внутри релиза 3x-ui, и 26.x ломает REALITY для sing-box (Podkop):
# ядро обязано пиниться отдельно и подменяться после установки панели.
assert_eq "amd64|Xray-linux-64" \
  "$(warren_xray_pin_for_machine x86_64 | cut -d'|' -f1,2)" \
  "Xray pin maps x86_64 to the amd64 binary and the linux-64 asset"
assert_eq "arm64|Xray-linux-arm64-v8a" \
  "$(warren_xray_pin_for_machine aarch64 | cut -d'|' -f1,2)" \
  "Xray pin maps aarch64 to the arm64 binary and the v8a asset"
assert_eq "arm32|Xray-linux-arm32-v7a" \
  "$(warren_xray_pin_for_machine armv7l | cut -d'|' -f1,2)" \
  "Xray pin maps armv7l to the arm32 binary 3x-ui expects"
assert_failure "unknown VPS arch has no Xray pin" warren_xray_pin_for_machine riscv64

xray_pin_has_sha() (
  for machine in x86_64 aarch64 armv7l s390x; do
    sha="$(warren_xray_pin_for_machine "$machine" | cut -d'|' -f3)"
    case "$sha" in
      ????????????????????????????????????????????????????????????????) ;;
      *) printf "%s: [%s]\n" "$machine" "$sha" >&2; return 1 ;;
    esac
  done
)
assert_success "every Xray pin carries a 64-hex SHA256" xray_pin_has_sha

assert_eq "25" "$(printf "%s" "${WARREN_XRAY_PINNED_RELEASE_TAG#v}" | cut -d. -f1)" \
  "Xray core stays pinned to 25.x until sing-box can verify 26.x REALITY"

# Регрессия 2026-11-22: без этого вызова VPS получает ядро из релиза 3x-ui (26.x)
# и Podkop падает в reality verification failed, хотя Happ работает.
assert_success "run_vps_flow pins the Xray core after installing 3x-ui" \
  grep -q 'pin_3xui_xray_core' "$PROJECT_DIR/lib/vps.sh"
assert_success "the VPS package step installs unzip for the Xray pin" \
  grep -q 'iproute2 unzip' "$PROJECT_DIR/lib/vps_3xui.sh"

# Регрессия 2026-11-22: на переиспользуемом VPS upgrade_vps_packages не выполнялся,
# unzip отсутствовал, и пин падал с exit 68 вместо того, чтобы доставить пакет.
assert_success "the Xray pin installs unzip itself when the VPS has none" \
  grep -q 'apt-get install -y unzip' "$PROJECT_DIR/lib/vps_3xui.sh"
assert_success "a failed Xray pin prints what the VPS said" \
  grep -q 'say "\$xray_pin_out"' "$PROJECT_DIR/lib/vps_3xui.sh"

# --- Provisioning scratch hygiene -----------------------------------------
# Регрессия 2026-11-22: на боевом роутере нашлись inbound-vless-reality.json с
# приватным ключом Reality и panel-login.json — оба 0644 и оставленные навсегда.
payload_file_is_private() (
  vps_workspace_dir() { printf '%s\n' "$TEST_TMP"; }
  vps_write_remote_file() { return 0; }
  CLIENT_COMMENT=test CLIENT_EMAIL=test CLIENT_UUID=11111111-2222-4333-8444-555555555555
  CLIENT_SUBID=test REALITY_PRIVATE_KEY=secret REALITY_PUBLIC_KEY=pub
  SID_PRIMARY=abcd SID_EXTRA_1=01 SID_EXTRA_2=02 SID_EXTRA_3=03
  SID_EXTRA_4=04 SID_EXTRA_5=05 SID_EXTRA_6=06 SID_EXTRA_7=07
  create_vless_reality_payload || return 1
  perms="$(ls -l "$TEST_TMP/inbound-vless-reality.json" | cut -c1-10)"
  [ "$perms" = "-rw-------" ] || { printf "perms=%s\n" "$perms" >&2; return 1; }
)
assert_success "the inbound payload with the Reality private key is 0600" payload_file_is_private

assert_success "the VPS flow wipes its scratch files after provisioning" \
  grep -q 'vps_cleanup_provisioning_scratch' "$PROJECT_DIR/lib/vps_reality.sh"

scratch_cleanup_covers_secrets() (
  body="$(sed -n '/^vps_cleanup_provisioning_scratch() {/,/^}/p' "$PROJECT_DIR/lib/vps_reality.sh")"
  for n in inbound-vless-reality.json panel-login.json warren-panel.cookie warren-inbound-vless-reality.json; do
    case "$body" in *"$n"*) ;; *) printf "not cleaned: %s\n" "$n" >&2; return 1 ;; esac
  done
)
assert_success "cleanup covers the payload, the login json and the session cookie" \
  scratch_cleanup_covers_secrets

# --- Random material ------------------------------------------------------
# Регрессия 2026-11-22: запасной путь `date +%s` выдавал один и тот же обрезок
# времени, и на боевом VPS все shortId оказались кусками "1793962707".
assert_failure "no predictable date-based fallback for random material" \
  grep -qE 'date \+%s \| tr -dc' "$PROJECT_DIR/lib/vps_reality.sh"

random_material_sane() (
  seen=""
  for i in 1 2 3 4 5; do
    h="$(random_hex 14)"
    case "$h" in
      [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
      *) printf "bad hex: [%s]\n" "$h" >&2; return 1 ;;
    esac
    case " $seen " in *" $h "*) printf "repeat: %s\n" "$h" >&2; return 1 ;; esac
    seen="$seen $h"
  done
)
assert_success "random_hex gives 14 hex chars and does not repeat itself" random_material_sane

random_token_sane() (
  a="$(random_token 18)"; b="$(random_token 18)"
  [ "${#a}" -eq 18 ] && [ "${#b}" -eq 18 ] && [ "$a" != "$b" ]
)
assert_success "random_token gives the asked length and differs between calls" random_token_sane

# --- Reality keypair parsing ----------------------------------------------
# Регрессия 2026-11-22: после пина ядра на 25.12.8 `xray x25519` стал печатать
# публичный ключ как "Password:", и generate_reality_materials падал на
# "Не удалось получить publicKey". Hash32 ключом не является.
parse_keypair() (
  reality_parse_keypair "$1" >/dev/null 2>&1 || { echo "parse failed"; return 0; }
  printf "%s|%s" "$REALITY_PRIVATE_KEY" "$REALITY_PUBLIC_KEY"
)
assert_eq "PRIV|PUB" \
  "$(parse_keypair "PrivateKey: PRIV
Password: PUB
Hash32: NOTAKEY")" \
  "Xray 25.x x25519 output: Password is the public key, Hash32 is not"
assert_eq "PRIV|PUB" \
  "$(parse_keypair "PrivateKey: PRIV
PublicKey: PUB")" \
  "Xray 26.x x25519 output is still parsed"
assert_eq "PRIV|PUB" \
  "$(parse_keypair '{"success":true,"obj":{"privateKey":"PRIV","publicKey":"PUB"}}')" \
  "3x-ui API JSON keypair is still parsed"
assert_eq "parse failed" "$(parse_keypair "Hash32: NOTAKEY")" \
  "a response without a keypair is rejected"

printf "\nPassed: %d  Failed: %d\n" "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
