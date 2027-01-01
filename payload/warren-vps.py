#!/usr/bin/python3
"""Single SSH request. No daemon, shell input, caller paths or remote downloads."""
import base64
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
import zipfile

ROOT = Path("/opt/warren-xray")
NAME = "warren-xray.service"
UNIT = Path("/etc/systemd/system") / NAME
WANTS = UNIT.parent / "multi-user.target.wants" / NAME
MAX_FILE = 12 << 20
PINS = {
    "x86_64": "97f20fed49750c24fc389c2946549ba2a374907e07e9adb2ce75799dd80088d9",
    "aarch64": "fdffb733313d784afea143e6bd3fd6ad7d521fb337e966a0e042bb823172309e",
}


class Refused(Exception):
    pass


def check(ok, reason="conflict"):
    if not ok:
        raise Refused(reason)


def run(*args, optional=False):
    p = subprocess.run(args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                       stderr=subprocess.DEVNULL, timeout=20, check=False,
                       env={"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"})
    check(optional or p.returncode == 0, "command_failed")
    return p.stdout.decode(errors="replace").strip()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def regular(path, limit=MAX_FILE):
    s = path.lstat()
    check(stat.S_ISREG(s.st_mode) and s.st_size <= limit and s.st_nlink == 1, "unsafe_file")
    with os.fdopen(os.open(path, os.O_NOFOLLOW | os.O_RDONLY), "rb") as f:
        data = f.read(limit + 1)
    check(len(data) <= limit, "too_large")
    return data


def cfg(port):
    check(type(port) is int and 1024 <= port <= 65535, "port")
    return json.dumps({"log": {"loglevel": "none"},
                       "inbounds": [{"tag": "local-check", "listen": "127.0.0.1",
                                     "port": port, "protocol": "dokodemo-door",
                                     "settings": {"address": "127.0.0.1", "port": 1, "network": "tcp"}}],
                       "outbounds": [{"protocol": "blackhole", "tag": "deny"}]},
                      sort_keys=True, separators=(",", ":")).encode()


def state(name):
    value = run("/usr/bin/systemctl", "is-active", name, optional=True)
    return value if value in ("active", "inactive", "failed", "activating", "deactivating") else "unknown"


def properties():
    lines = run("/usr/bin/systemctl", "show", NAME, "-p", "FragmentPath", "-p",
                "DropInPaths", "-p", "MainPID", "-p", "LoadState", optional=True).splitlines()
    return dict(line.split("=", 1) for line in lines if "=" in line)


def listeners():
    return run("/usr/bin/ss", "-H", "-lntp").splitlines()


def listening(rows, port, pid):
    hits = [line for line in rows if line.split()[3].endswith(":" + str(port))]
    return len(hits) == 1 and hits[0].split()[3] == "127.0.0.1:" + str(port) and (
        "pid=" + str(pid) + ",") in hits[0]


def managed(req, unit):
    # Inspect foreign objects without claiming or executing them.
    props = properties()
    exists = os.path.lexists
    if ROOT.parent.resolve() != ROOT.parent or UNIT.parent.resolve() != UNIT.parent:
        return "foreign", 0
    if props.get("DropInPaths") or props.get("FragmentPath", "") not in ("", str(UNIT)):
        return "foreign", 0
    if not exists(ROOT):
        if exists(UNIT) or exists(WANTS) or props.get("LoadState") != "not-found":
            return "foreign", 0
        return "absent", 0
    try:
        check(ROOT.is_dir() and not ROOT.is_symlink() and ROOT.stat().st_uid == 0)
        check(ROOT.stat().st_mode & 0o022 == 0)
        check({p.name for p in ROOT.iterdir()} == {"owner.json", "config.json", "xray"})
        for name in ("owner.json", "config.json", "xray"):
            s = (ROOT / name).lstat()
            check(s.st_uid == 0 and not s.st_mode & 0o022)
        meta = json.loads(regular(ROOT / "owner.json"))
        check(req["owner"] and meta["owner"] == req["owner"] and meta["node"] == req["node"])
        check(sha(regular(ROOT / "xray", 80 << 20)) == meta["binary"])
        check(meta["pin"] == PINS[platform.machine()])
        data = regular(ROOT / "config.json")
        port = json.loads(data)["inbounds"][0]["port"]
        check(cfg(port) == data)
        if exists(UNIT):
            check(regular(UNIT) == unit and UNIT.stat().st_uid == 0 and not UNIT.stat().st_mode & 0o022)
        if exists(WANTS):
            check(WANTS.is_symlink() and WANTS.resolve() == UNIT)
        if (not exists(UNIT) or not exists(WANTS) or props.get("FragmentPath") != str(UNIT)
                or state(NAME) != "active" or not listening(listeners(), port, props["MainPID"])):
            return "partial", port
        return "owned", port
    except (OSError, Refused, TypeError, ValueError, KeyError, IndexError):
        return "foreign", 0


def inspect(req, unit):
    kind, port = managed(req, unit)
    rows = listeners()
    target = req["port"]
    busy = any(line.split()[3].endswith(":" + str(target)) for line in rows)
    if kind == "partial" and target == port and listening(rows, port, properties().get("MainPID")):
        busy = False
    osinfo = platform.freedesktop_os_release()
    ui = Path("/etc/x-ui/x-ui.db")
    bridge = Path("/etc/warren-bridge/config.json")
    standalone = Path("/usr/local/etc/xray/config.json")
    # Never execute existing panel binaries.
    known = (Path("/usr/local/x-ui/bin/xray-linux-amd64"),
             Path("/usr/local/x-ui/bin/xray-linux-arm64"), Path("/usr/local/bin/xray"))
    binary = next((p for p in known if p.is_file()), None)
    return {"os": osinfo.get("ID", "unknown"), "release": osinfo.get("VERSION_ID", ""),
            "arch": platform.machine(), "free_mib": shutil.disk_usage("/opt").free >> 20,
            "ram_mib": int(Path("/proc/meminfo").read_text().split("MemAvailable:")[1].split()[0]) // 1024,
            "xui": state("x-ui"), "bridge": state("warren-bridge"), "xray": state("xray"),
            "panel_db": ui.is_file(), "bridge_config": bridge.is_file(),
            "standalone_config": standalone.is_file(), "existing_xray": binary is not None,
            "owned_state": kind, "owned_port": port, "port_busy": busy and not (port == target and kind == "owned"),
            "owned_version": "25.12.8" if kind in ("owned", "partial") else ""}


def backup():
    out = {}
    paths = {"xray": Path("/usr/local/etc/xray/config.json"),
             "bridge": Path("/etc/warren-bridge/config.json"),
             "managed": ROOT / "config.json", "unit": UNIT}
    for label, path in paths.items():
        if path.is_file():
            check(path.resolve() == path, "unsafe_file")
            out[label] = regular(path)
    db = Path("/etc/x-ui/x-ui.db")
    if db.is_file():
        check(db.resolve() == db and db.stat().st_size <= MAX_FILE, "unsafe_file")
        with tempfile.TemporaryDirectory(dir="/run") as tmp:
            dest = Path(tmp) / "panel.db"
            src = sqlite3.connect(db.as_uri() + "?mode=ro", uri=True, timeout=2)
            copy = sqlite3.connect(dest)
            try:
                src.backup(copy)
                check(copy.execute("PRAGMA quick_check").fetchone() == ("ok",), "bad_backup")
            finally:
                copy.close()
                src.close()
            out["panel"] = regular(dest)
    check(sum(map(len, out.values())) <= MAX_FILE, "too_large")
    return {key: base64.b64encode(data).decode() for key, data in out.items()}


def write(path, data, mode):
    with path.open("xb") as f:
        f.write(data)
        f.flush()
        os.fchmod(f.fileno(), mode)
        os.fsync(f.fileno())


def syncdir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def create(req, port):
    archive = sys.stdin.buffer.read((64 << 20) + 1)
    arch = platform.machine()
    check(arch in PINS and sha(archive) == PINS[arch], "artifact")
    with zipfile.ZipFile(io.BytesIO(archive)) as z:
        check(z.getinfo("xray").file_size <= 80 << 20, "artifact")
        binary = z.read("xray")
    tmp = Path(tempfile.mkdtemp(prefix=".warren-vps-", dir=ROOT.parent))
    try:
        write(tmp / "xray", binary, 0o755)
        write(tmp / "config.json", cfg(port), 0o644)
        meta = {"owner": req["owner"], "node": req["node"], "binary": sha(binary), "pin": PINS[arch]}
        write(tmp / "owner.json", json.dumps(meta).encode(), 0o600)
        run(str(tmp / "xray"), "run", "-test", "-c", str(tmp / "config.json"))
        os.chmod(tmp, 0o755)
        syncdir(tmp)
        check(not os.path.lexists(ROOT))
        tmp.rename(ROOT)
        syncdir(ROOT.parent)
    finally:
        if tmp.exists():
            shutil.rmtree(tmp)


def manage(req, unit):
    old = req["old"]
    port = req["port"]
    check(re.fullmatch("[a-f0-9]{32}", req["owner"]))
    check(old != port)
    prior = inspect(req, unit)
    kind, found = prior["owned_state"], prior["owned_port"]
    check(kind != "foreign" and found in (old, port))
    if port:
        check(not any(prior[k] for k in ("existing_xray", "panel_db", "bridge_config", "standalone_config")))
        check(all(prior[k] == "inactive" for k in ("xray", "bridge", "xui")))
    if req.get("restore"):
        check(port and base64.b64decode(req["restore"], validate=True) == cfg(port), "bad_backup")
    check(req["resume"] or (found == old and kind in ("absent", "owned")))
    check(prior["arch"] == req["arch"] and prior["os"] == req["os"] and prior["release"] == req["release"])
    if (found == port and kind in ("absent", "owned")):
        return prior
    if port == 0:
        check(found == old and kind in ("partial", "owned"))
        if UNIT.exists():
            run("/usr/bin/systemctl", "disable", "--now", NAME)
            check(state(NAME) not in ("active", "activating"))
            UNIT.unlink()
            run("/usr/bin/systemctl", "daemon-reload")
            run("/usr/bin/systemctl", "reset-failed", NAME, optional=True)
        # Only delete the exact directory whose three files were authenticated.
        check(set(p.name for p in ROOT.iterdir()) == {"config.json", "xray", "owner.json"})
        for name in ("config.json", "xray", "owner.json"):
            (ROOT / name).unlink()
        ROOT.rmdir()
        syncdir(ROOT.parent)
    else:
        cfg(port)
        check(not prior["port_busy"] and prior["free_mib"] >= 192 and prior["ram_mib"] >= 160, "resources")
        if kind == "absent":
            create(req, port)
        elif found != port:
            with tempfile.TemporaryDirectory(dir=ROOT.parent) as folder:
                f = Path(folder) / "config.json"
                data = base64.b64decode(req["restore"]) if req.get("restore") else cfg(port)
                write(f, data, 0o644)
                run(str(ROOT / "xray"), "run", "-test", "-c", str(f))
                f.replace(ROOT / "config.json")
                syncdir(ROOT)
        if not UNIT.exists():
            write(UNIT, unit, 0o644)
            syncdir(UNIT.parent)
        run("/usr/bin/systemctl", "daemon-reload")
        run("/usr/bin/systemctl", "enable", NAME)
        run("/usr/bin/systemctl", "restart", NAME)
        for _ in range(16):
            if managed(req, unit) == ("owned", port):
                break
            time.sleep(.25)
    result = inspect(req, unit)
    check(result["owned_port"] == port and result["owned_state"] == ("owned" if port else "absent"), "postcheck")
    return result


def main():
    os.umask(0o077)
    req = json.loads(sys.stdin.buffer.readline(8192))
    unit = base64.b64decode(req["unit"], validate=True)
    check(os.getuid() == 0)
    check(req["op"] in ("inspect", "backup", "change"))
    lock = os.open("/opt", os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    if req["op"] == "change":
        facts = manage(req, unit)
    else:
        facts = inspect(req, unit)
    return {"facts": facts, "files": backup() if req["op"] == "backup" else {}}


if __name__ == "__main__":
    try:
        print(json.dumps(main(), separators=(",", ":")))
    except Refused as exc:
        print(json.dumps({"error": str(exc)}))
    except Exception:
        print('{"error":"host_error"}')
