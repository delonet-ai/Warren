"""Один автоматический аварийный сброс выделенного тестового R5S."""
import argparse
import fcntl
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import time

LAB = "/etc/warren-w3-fault-lab"
STORE = "/etc/warren/routing-generations"
ROOT = Path(__file__).resolve().parents[2] / ".warren-dev" / "reset-matrix"
PHASES = "prepared guarded switching verifying committed rolling_back rolled_back recovering recovered".split()
STEPS = "created written file-synced closed renamed directory-synced".split()


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def save(path, data):
    with path.open("xb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def check_witness(raw):
    rows = json.loads(raw)
    expected = {(p, s) for p in PHASES for s in STEPS}
    require(len(rows) == len(expected) and {(r["Phase"], r["Step"]) for r in rows} == expected,
            "Неполный набор границ записи")
    require(len({r["Dir"] for r in rows}) == len(rows), "Повтор каталога")
    for row in rows:
        require(re.fullmatch(r"TestJournalResetMatrix[0-9]+/[0-9]+", row["Dir"]) and
                all(re.fullmatch("[0-9a-f]{64}", row[k]) for k in ("Before", "After")) and
                row["Before"] != row["After"], "Неполные данные на границе записи")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", type=Path, required=True)
    parser.add_argument("--sysrq-once", action="store_true", help="Аварийно перезагрузить тестовую плату один раз")
    args = parser.parse_args()
    require(args.sysrq_once, "Нужен явный выбор --sysrq-once")
    os.umask(0o077)
    cfg = json.loads(args.profile.read_text())
    host = ipaddress.IPv4Address(cfg["lan"])
    iface, pin, sha = cfg["interface"], cfg["identity_sha256"], cfg["test_sha256"]
    require(host.is_private and not host.is_loopback and re.fullmatch(r"en[0-9]+", iface)
            and all(re.fullmatch("[0-9a-f]{64}", v) for v in (pin, sha)), "Проверьте профиль стенда")
    ROOT.mkdir(parents=True, exist_ok=True)
    lock = (ROOT.parent / "w3-network" / "physical-runner.lock")
    lock.parent.mkdir(exist_ok=True)
    lock_file = lock.open("a+")
    fcntl.flock(lock_file, fcntl.LOCK_EX | fcntl.LOCK_NB)
    tag = secrets.token_hex(8)
    out = ROOT / tag
    out.mkdir()
    tmp = f"{LAB}/run-{tag}/w3-reset-matrix"
    binary = f"{LAB}/reset-matrix.test"
    guard = f"""set -e
umask 077
test "$(cat /tmp/sysinfo/board_name)" = friendlyarm,nanopi-r5s
mac=$(cat /sys/class/net/br-lan/address)
install=$(jsonfilter -i {STORE}/state.json -e @.installation)
test "$(printf '%s %s' "$mac" "$install" | sha256sum | cut -d' ' -f1)" = {pin}
"""
    stock = f"""test "$(nft list tables)" = 'table inet fw4'
test ! -L /etc/rc.d/S99warren-routing-core
test ! -L /etc/rc.d/S18warren-routing-guard
test "$(sha256sum {binary} | cut -d' ' -f1)" = {sha}
test "$(sha256sum {STORE}/state.json | cut -d' ' -f1)" = """

    def command(script):
        route = subprocess.check_output(["route", "-n", "get", str(host)], timeout=4).decode()
        if not re.search(rf"(?m)^\s*interface:\s+{iface}$", route) or "GATEWAY" in route:
            raise ConnectionError("Нет прямого LAN")
        return ["ssh", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oConnectTimeout=3",
                "-oServerAliveInterval=4", "-oServerAliveCountMax=2", f"root@{host}", guard + script]

    def run(script, data=b"", timeout=15):
        return subprocess.run(command(script), input=data, timeout=timeout,
                              capture_output=True, check=True).stdout

    boot = "cat /proc/sys/kernel/random/boot_id"
    old = run(boot).decode().strip()
    require(re.fullmatch("[0-9a-f-]{36}", old), "Нет boot ID")
    status = f"/usr/libexec/warren-core runtime status --root {STORE}"
    before = json.loads(run(status))["data"]
    record = before["recorded_state"]
    require(before["device_identity_mode"] == "hardware-pinned" and not record["enabled"]
            and not record.get("pending") and not any(before[k] for k in (
                "boot_protection_armed", "capture_present", "guard_present", "engine_ready", "core_disable_pending")),
            "Стенд занят")
    state = run(f"cat {STORE}/state.json")
    require(json.loads(state) == record, "Журнал изменился")
    stock += hashlib.sha256(state).hexdigest() + "\n"
    carrier = run("cat /sys/class/net/eth0/carrier").strip()
    require(carrier in (b"0", b"1"), "Неизвестное состояние WAN")
    same_boot = stock + f'test "$({boot})" = {old}\ntest "$(cat /sys/class/net/eth0/carrier)" = {carrier.decode()}\n'
    run(same_boot + f"test -w /proc/sysrq-trigger; umask 077; mkdir {LAB}/run-{tag}; mkdir {tmp}; sync")
    setup = f"cd {LAB}/core/state\nexport TMPDIR={tmp}\n"
    test = f"exec {binary} -test.run='^TestJournalResetMatrix$' -test.timeout=180s -test.v"
    arm = same_boot + setup + 'echo "PID $$"\nexport WARREN_W3_RESET_MATRIX=arm\n' + test
    with subprocess.Popen(command(arm), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE) as p:
        try:
            match = re.fullmatch(rb"PID ([1-9][0-9]*)\n", p.stdout.readline())
            require(match, "Не удалось определить тестовый процесс")
            pid = int(match[1])
            raw = next((line.split(b" ", 1)[1] for line in p.stdout if line.startswith(b"W3_RESET_READY ")), b"")
            require(raw and p.poll() is None, "Пауза записи не подтверждена")
            check_witness(raw)
            save(out / "witness.json", raw)
            print("Подтверждены 54 границы. Запрашиваю один сброс тестового R5S.", flush=True)
            reset = same_boot + f'test "$(readlink /proc/{pid}/exe)" = {binary}\necho b > /proc/sysrq-trigger'
            try:
                run(reset, timeout=6)
            except subprocess.TimeoutExpired:
                pass  # Never retry a reset whose result is unknown.
            except subprocess.CalledProcessError as err:
                if err.returncode != 255:
                    raise
        finally:
            if p.poll() is None:
                p.terminate()
    deadline = time.monotonic() + 150
    while time.monotonic() < deadline:
        time.sleep(1)
        try:
            new = run(boot, timeout=5).decode().strip()
            if new != old and re.fullmatch("[0-9a-f-]{36}", new):
                break
        except (ConnectionError, subprocess.SubprocessError):
            continue
    else:
        raise SystemExit("Новый boot ID не подтверждён. Повторного сброса не будет.")
    try:
        result = run(stock + setup + "export WARREN_W3_RESET_MATRIX=verify\n" + test, raw, timeout=210)
    except subprocess.CalledProcessError as err:
        save(out / "verify-error.log", err.stdout + err.stderr)
        raise SystemExit(f"Ошибка проверки после сброса. Протокол в {out}") from None
    save(out / "verify.log", result)
    require(result.count(b"--- PASS: TestJournalResetMatrix/") == 54, "Неполная проверка журнала")
    after = json.loads(run(stock + status))["data"]
    require(after["recorded_state"] == record and not any(after[k] for k in (
        "boot_protection_armed", "capture_present", "guard_present", "engine_ready", "core_disable_pending")),
        "Изменилось состояние стенда")
    print(f"54/54. Штатное состояние сохранено. Протокол в {out}")


if __name__ == "__main__":
    try:
        main()
    except (ConnectionError, subprocess.SubprocessError, OSError, ValueError, KeyError) as err:
        raise SystemExit(f"Прогон прерван ({type(err).__name__}). Сверьте профиль и состояние стенда.") from None
