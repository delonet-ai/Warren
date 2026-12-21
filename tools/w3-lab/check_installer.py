#!/usr/bin/env python3
"""Проверка оболочки установки в одноразовом BusyBox без сети и каталогов хоста."""
import io
import subprocess
import tarfile
import tempfile
from pathlib import Path

from bundle_home import router_installer
from build_clean import ROOT, SOURCES, UI, INSTALLER, checksums, sha, source_hashes

# The real ARM64 binaries and generation store are tested in TestCleanBundle.
STUB = r"""#!/bin/sh
set -eu
case "$1 $2" in
  'panel overview') echo '{"schema":1,"fresh":true}' ;;
  'split plan') test -d "$4" ;;
  'split install')
    [ ! -e /tmp/refuse ] || exit 4
    if [ -e /tmp/interrupt ]; then
      test "$PPID" -gt 1
      kill -9 "$PPID"
      exit 1
    fi
    mkdir /etc/warren/routing-generations ;;
  *) exit 7 ;;
esac
"""
TEST = r"""
set -eu
mkdir -p /tmp/sysinfo /etc/init.d /etc/rc.d /etc/config /usr/libexec /run/lock /tmp/profile
echo friendlyarm,nanopi-r5s >/tmp/sysinfo/board_name
echo "DISTRIB_RELEASE='25.12.7'" >/etc/openwrt_release
fake() {
  printf '#!/bin/sh\n%s\n' "$2" >"/usr/sbin/$1"
  chmod 755 "/usr/sbin/$1"
}
fake uname 'echo aarch64'
fake cat 'if [ "$1" = /sys/class/net/br-lan/address ]; then echo 02:00:00:00:00:02; else exec /bin/busybox cat "$@"; fi'
fake nft 'test "$*" = "list tables" && echo "table inet fw4"'
fake ip 'test "$*" = "-j -4 rule show"'
fake apk 'test "$*" = "info -e kmod-nft-tproxy"'
fake df 'echo "root 500000 10000 $AVAILABLE 2% /"'
fake sync 'exit 0'
cd /tmp/kit
export AVAILABLE=490000
run_install() { sh ./install.sh install /tmp/profile; }
refuse() {
  if run_install >/tmp/out 2>&1; then echo "Пропущена ошибка: $1"; exit 1; fi
  grep -Fq "$1" /tmp/out || { /bin/busybox cat /tmp/out; exit 1; }
  test ! -e /etc/warren
  test ! -e /usr/libexec/warren-core
}
sh ./install.sh check
refuse "LAN MAC"
export WARREN_TEST_LAN_MAC=02:00:00:00:00:02
AVAILABLE=64 refuse "128 МиБ"
touch /etc/config/podkop
refuse "старые файлы"
rm /etc/config/podkop
cp payload/warren-routing-core.init /tmp/saved
echo drift >>payload/warren-routing-core.init
refuse "Контрольные суммы"
cp /tmp/saved payload/warren-routing-core.init
touch /tmp/refuse
rc=0
run_install || rc=$?
test "$rc" = 4
test ! -e /etc/warren
test ! -e /usr/libexec/warren-core
test ! -e /usr/libexec/warren-routing-firewall-stop
test -z "$(ls /etc/init.d/)"
rm /tmp/refuse
touch /tmp/interrupt
if run_install; then exit 1; fi
rm /tmp/interrupt
test -f /etc/warren/.install-pending/kit
test -x /usr/libexec/warren-core
mv /etc/init.d/warren-routing-engine /tmp/save-link
echo foreign >/etc/init.d/warren-routing-engine
if run_install; then exit 1; fi
grep -qx foreign /etc/init.d/warren-routing-engine
mv /tmp/save-link /etc/init.d/warren-routing-engine
run_install
test -d /etc/.warren-interrupted.*/partial
test -d /etc/warren/routing-generations
for svc in core guard engine; do test -x "/etc/init.d/warren-routing-$svc"; done
test -x /usr/libexec/warren-routing-firewall-stop
test -x /usr/libexec/warren-core
test -z "$(ls /etc/rc.d/)"
if run_install; then exit 1; fi
test -d /etc/warren/routing-generations
mkdir -p /www/luci-static/resources/view /usr/share/luci/menu.d /usr/share/rpcd/acl.d
touch /www/luci-static/resources/luci.js
printf '#!/bin/sh\nexit 0\n' >/etc/init.d/rpcd
chmod 755 /etc/init.d/rpcd
fake ubus 'if [ "$1" = list ]; then echo warren2; else echo 1; fi'
fake jsonfilter 'cat'
export WARREN_TEST_LAN_MAC=02:00:00:00:00:02
if WARREN_TEST_LAN_MAC= sh /tmp/kit/luci-app-warren2/install-ui.sh; then exit 1; fi
test ! -e /usr/libexec/rpcd/warren2
printf 'foreign' >/usr/share/rpcd/acl.d/luci-app-warren2.json
if sh /tmp/kit/luci-app-warren2/install-ui.sh; then exit 1; fi
test ! -e /www/luci-static/resources/view/warren2.js
test "$(cat /usr/share/rpcd/acl.d/luci-app-warren2.json)" = foreign
rm /usr/share/rpcd/acl.d/luci-app-warren2.json
sh /tmp/kit/luci-app-warren2/install-ui.sh
sh /tmp/kit/luci-app-warren2/install-ui.sh
test -x /usr/libexec/rpcd/warren2
test -s /www/luci-static/resources/view/warren2.js
# Reset only the synthetic filesystem and exercise the no-profile path.
rm -rf /etc/warren /etc/init.d/warren-* /usr/libexec/warren-* /usr/libexec/rpcd/warren2
rm -f /www/luci-static/resources/view/warren2.* /usr/share/luci/menu.d/luci-app-warren2.json
echo foreign >/usr/share/rpcd/acl.d/luci-app-warren2.json
if sh install.sh bootstrap; then exit 1; fi
test ! -e /etc/warren
test ! -e /usr/libexec/warren-core
rm /usr/share/rpcd/acl.d/luci-app-warren2.json
sh install.sh bootstrap
test -x /usr/libexec/rpcd/warren2
test -x /etc/warren/setup/mihomo
test ! -e /etc/warren/.install-pending
test ! -e /etc/warren/routing-generations
test -z "$(ls /etc/rc.d/)"
if sh install.sh bootstrap; then exit 1; fi
test -x /usr/libexec/warren-core
# First command must only publish the UI. No native packages or changes to disk layout.
rm -rf /etc/warren /etc/init.d/warren-* /usr/libexec/warren-* /usr/libexec/rpcd/warren2
rm -f /www/luci-static/resources/view/warren2.* /usr/share/luci/menu.d/luci-app-warren2.json /usr/share/rpcd/acl.d/luci-app-warren2.json
fake cat 'case "$1" in
  /sys/class/net/br-lan/address) echo 02:00:00:00:00:02 ;;
  /sys/block/mmcblk1/device/type) echo MMC ;;
  /sys/block/mmcblk1/mmcblk1p2/dev) echo 179:2 ;;
  /sys/block/mmcblk1/mmcblk1p2/size) echo 212992 ;;
  *) exec /bin/busybox cat "$@" ;;
esac'
fake apk 'echo "$*" >>/tmp/packages; test ! -f /tmp/apk-fail'
fake jsonfilter 'case "$2" in
  @.confirm) /bin/busybox cat | sed -n "s/.*confirm.:.\(warren-[a-z]*\).}/\1/p" ;;
  @.fresh) /bin/busybox cat | grep -q true && echo true ;;
  @.schema) /bin/busybox cat | grep -q 1 && echo 1 ;;
esac'
fake awk 'case "$*" in *"/proc/self/mountinfo") echo 179:2 ;; *) exec /usr/bin/awk "$@" ;; esac'
fake grep 'case "$*" in *"/proc/mounts") exit 0 ;; *) exec /bin/grep "$@" ;; esac'
fake reboot 'echo requested >>/tmp/reboot-count'
mkdir -p /etc/uci-defaults
export AVAILABLE=84000
if sh /tmp/warren.run 02:00:00:00:00:03; then exit 1; fi
test ! -e /etc/warren-first
sh /tmp/warren.run "$WARREN_TEST_LAN_MAC"
sh /tmp/warren.run "$WARREN_TEST_LAN_MAC"
rpc=/usr/libexec/rpcd/warren2
test -x "$rpc"
test -s /etc/warren-first/kit.tgz
test ! -e /etc/warren
test ! -e /usr/libexec/warren-core
test ! -e /tmp/packages
"$rpc" call overview | grep -q '"next":"expand"'
echo '{"confirm":"warren-install"}' | "$rpc" call install | grep -q refused
echo '{}' | "$rpc" call expand | grep -q refused
test ! -e /tmp/packages
# Simulate the stock eMMC geometry. Never run the actual partition utilities.
echo '{"confirm":"warren-expand"}' | "$rpc" call expand | grep -q accepted
tries=0
while [ ! -f /tmp/reboot-count ]; do
  tries=$((tries+1))
  [ "$tries" -lt 8 ] || exit 1
  sleep 1
done
test -x /etc/uci-defaults/70-rootpt-resize
test -x /etc/uci-defaults/80-rootfs-resize
test ! -e /usr/libexec/warren-core
test -s /etc/warren-first/kit.tgz
grep -q 'add parted' /tmp/packages
rm /tmp/packages
touch /etc/rootpt-resize
"$rpc" call overview | grep -q '"status":"reboot"'
echo '{"confirm":"warren-expand"}' | "$rpc" call expand | grep -q refused
test "$(wc -l </tmp/reboot-count)" -eq 1
touch /etc/rootfs-resize
export AVAILABLE=490000
"$rpc" call overview | grep -q '"next":"install"'
wait_first() {
  tries=0
  while ! "$rpc" call overview | grep -q "$1"; do
    tries=$((tries+1))
    [ "$tries" -lt 10 ] || { "$rpc" call overview; exit 1; }
    sleep 1
  done
}
# Corruption must be caught before invoking the package manager.
cp /etc/warren-first/kit.tgz /tmp/good
echo drift >>/etc/warren-first/kit.tgz
echo '{"confirm":"warren-install"}' | "$rpc" call install | grep -q accepted
wait_first '"status":"failed"'
test ! -e /tmp/packages
cp /tmp/good /etc/warren-first/kit.tgz
touch /tmp/apk-fail
echo '{"confirm":"warren-install"}' | "$rpc" call install | grep -q accepted
wait_first '"status":"failed"'
test ! -e /etc/warren
test -s /tmp/packages
rm /tmp/apk-fail
echo '{"confirm":"warren-install"}' | "$rpc" call install | grep -q accepted
wait_first '"fresh":true'
test ! -e /etc/warren-first/kit.tgz
test -x /etc/warren/setup/mihomo
test ! -e /etc/warren/routing-generations
test -z "$(ls /etc/rc.d/)"
if "$rpc" call expand; then exit 1; fi
echo 'PASS: запуск LuCI до пакетов, подтверждения, сбой apk и передача управления ядру'
echo 'PASS: BusyBox, отказы, очистка, установка без включения, защита от перезаписи'
"""


def main():
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp) / "kit"
        folder.mkdir()
        hashes = source_hashes()
        for name in SOURCES + UI:
            dst = folder / name
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes((ROOT / name).read_bytes())
        (folder / "bin").mkdir()
        for name, content in [("install.sh", INSTALLER.read_text()), ("bin/mihomo", "fixture"),
                              ("bin/warren-core", STUB)]:
            dst = folder / name
            dst.write_text(content)
            dst.chmod(0o700)
            hashes[name] = sha(dst)
        (folder / "manifest.json").write_text("{}")
        (folder / "SHA256SUMS").write_text(checksums(folder, hashes))
        router_installer(folder, Path(tmp))
        stream = io.BytesIO()
        with tarfile.open(mode="w", fileobj=stream) as tf:
            tf.add(folder, arcname="kit", filter=root_owned)
            tf.add(Path(tmp) / "warren.run", arcname="warren.run", filter=root_owned)
        subprocess.run(["docker", "run", "--rm", "-i", "--pull=never", "--network=none",
                        "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=64",
                        "alpine:latest", "sh", "-c", "tar -C /tmp -xf - || exit 1\n" + TEST],
                       input=stream.getvalue(), check=True, timeout=45, stderr=subprocess.STDOUT)


def root_owned(info):
    info.uid = info.gid = 0
    info.uname = info.gname = ""
    return info


if __name__ == "__main__":
    main()
