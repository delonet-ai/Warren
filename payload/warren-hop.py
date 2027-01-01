#!/usr/bin/python3
"""One SSH transaction, scoped to a dedicated Warren Hop instance."""
import base64
import fcntl
import hashlib
import io
import ipaddress
import json
import os
from pathlib import Path
import platform
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import zipfile

ARCHIVE = "97f20fed49750c24fc389c2946549ba2a374907e07e9adb2ce75799dd80088d9"
BINARY = "fc38e30d5f3810a5bca03c59918c34f87a1370449a14801725c6b702751e1601"
UNIT = "55d2eb87663119d48b39def63ad541f3984391240c3992f01ae14dd71ee15171"


class Refused(Exception):
    pass


def require(test, reason="conflict"):
    if not test:
        raise Refused(reason)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def checked(path, size):
    st = path.lstat()
    require(stat.S_ISREG(st.st_mode) and st.st_uid == 0 and st.st_nlink == 1
            and st.st_size <= size and not st.st_mode & 0o022)
    return path.read_bytes()


def run(*argv, optional=False):
    p = subprocess.run(argv, stdout=subprocess.PIPE, stdin=subprocess.DEVNULL,
                       stderr=subprocess.DEVNULL, timeout=25, check=False,
                       env={"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"})
    require(optional or p.returncode == 0, "service")
    return p.stdout.decode().strip()


def write(path, data, mode):
    with path.open("xb") as f:
        f.write(data)
        f.flush()
        os.fchmod(f.fileno(), mode)
        os.fsync(f.fileno())


def systemd(*args, **kwargs):
    return run("/usr/bin/systemctl", *args, **kwargs)


def properties(name):
    data = systemd("show", name, "-p", "MainPID", "-p", "ActiveState", "-p", "LoadState",
                   "-p", "DropInPaths", "-p", "FragmentPath", "-p", "UnitFileState",
                   "-p", "NeedDaemonReload", optional=True)
    return dict(line.split("=", 1) for line in data.splitlines() if "=" in line)


def validate_files(root, config, marker):
    info = root.lstat()
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022)
    require({p.name for p in root.iterdir()} == {"hop.json", "owner", "xray"})
    require(checked(root / "owner", 256) == marker and checked(root / "hop.json", 32768) == config)
    require(sha(checked(root / "xray", 64 << 20)) == BINARY, "artifact")


def prepare(root, config, marker):
    archive = sys.stdin.buffer.read((64 << 20) + 1)
    require(sha(archive) == ARCHIVE, "artifact")
    with zipfile.ZipFile(io.BytesIO(archive)) as z:
        binary = z.read("xray")
    require(sha(binary) == BINARY, "artifact")
    with tempfile.TemporaryDirectory(dir=root.parent) as tmp:
        stage = Path(tmp) / "stage"
        stage.mkdir()
        write(stage / "xray", binary, 0o755)
        write(stage / "hop.json", config, 0o600)
        write(stage / "owner", marker, 0o600)
        run(str(stage / "xray"), "run", "-test", "-c", str(stage / "hop.json"))
        stage.chmod(0o755)
        require(not os.path.lexists(root))
        sync_dir(stage)
        stage.rename(root)
        sync_dir(root.parent)


def sockets(pid, ip, ports, peer):
    found = []
    for line in run("/usr/bin/ss", "-Hntp", "state", "established").splitlines():
        parts = line.split()
        if len(parts) >= 5 and parts[3].rpartition(":")[0] == peer and "pid=" + pid + "," in line:
            for port in ports:
                if parts[2] == ip + ":" + str(port):
                    found.append(port)
    return sorted(set(found))


def reverse_links(pid, local, partner, portal, entry):
    # Correlate both observations of the E -> M TCP session, even while
    # ordinary M -> E connections are also active on this Xray instance.
    links = set()
    for line in run("/usr/bin/ss", "-Hntp", "state", "established").splitlines():
        parts = line.split()
        if len(parts) < 5 or "pid=" + pid + "," not in line:
            continue
        here, _, sport = parts[2].rpartition(":")
        there, _, dport = parts[3].rpartition(":")
        if (here == local and there == partner and
                (sport if entry else dport) == str(portal)):
            links.add(int(dport if entry else sport))
    return sorted(links)


def unit_content(template, persistent):
    require(sha(template) == UNIT, "artifact")
    if persistent:
        return template + b"\n[Install]\nWantedBy=multi-user.target\n"
    # A runtime timeout counts as a failure. Do not restart the trial
    # service when its lease expires.
    return template + b"Restart=no\nRuntimeMaxSec=3600\n"


def boot_link(unit):
    wants = unit.parent / "multi-user.target.wants"
    require(wants.resolve() == wants)
    link = wants / unit.name
    if not os.path.lexists(link):
        return None
    require(link.is_symlink() and link.resolve() == unit)
    return link


def boot_enabled(unit, props):
    present = boot_link(unit) is not None
    require(props.get("UnitFileState") == ("enabled" if present else "disabled"))
    return present


def sync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def stop_service(unit, persistent):
    if persistent:
        link = boot_link(unit)
        if link is not None:
            link.unlink()
            sync_dir(link.parent)
            systemd("daemon-reload")
    current = properties(unit.name)
    require(not current.get("DropInPaths") and current.get("FragmentPath") == str(unit))
    if persistent:
        require(not boot_enabled(unit, current))
    systemd("stop", unit.name)
    require(properties(unit.name).get("ActiveState") in ("inactive", "failed"))


def main():
    os.umask(0o077)
    q = json.loads(sys.stdin.buffer.readline(65536))
    op = q["op"]
    require(os.getuid() == 0 and op in ("inspect", "start", "verify", "stop", "health", "pause", "recover"))
    require(re.fullmatch("[0-9a-f]{32}", q["id"]) and re.fullmatch("[0-9a-f]{32}", q["owner"]))
    require(platform.machine() == "x86_64" and platform.freedesktop_os_release()["ID"] == "ubuntu"
            and platform.freedesktop_os_release()["VERSION_ID"] in ("22.04", "24.04", "26.04"), "version")
    caller, _, local, _ = os.environ["SSH_CONNECTION"].split()
    require(local == q["address"] and ipaddress.IPv4Address(caller).is_global)
    name = "warren-hop-" + q["id"]
    root = Path("/opt") / name
    persistent = q["persistent"]
    require(type(persistent) is bool and (persistent or op not in ("health", "pause", "recover")))
    unit = Path("/etc/systemd/system" if persistent else "/run/systemd/system") / (name + ".service")
    require(root.parent.resolve() == root.parent and unit.parent.resolve() == unit.parent)
    lock = os.open(root.parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    ports = [q["port"], q["port"] + 1]
    hot = q.get("reverse", False)
    require(1024 <= ports[0] <= (65531 if hot else 65533))
    if hot:
        partner = str(ipaddress.IPv4Address(q["partner"]))
        require(partner != local and ipaddress.IPv4Address(partner).is_global)
        if q["entry"]:
            ports.extend([ports[0]+3, ports[0]+4])
    props = properties(unit.name)
    require(not props.get("DropInPaths") and props.get("FragmentPath", "") in ("", str(unit)))
    present = os.path.lexists(root)
    installed = os.path.lexists(unit)
    result = {"caller": caller, "state": "absent", "ports": []}
    if persistent:
        require(boot_link(unit) is None or installed)
    if op in ("health", "pause", "recover"):
        require(installed and present)
    if not present:
        require(not installed and props.get("LoadState") == "not-found")
        if op == "stop":
            return result
        require(op in ("inspect", "start"))
        require(shutil.disk_usage(root.parent).free >> 20 >= 192 and
                int(Path("/proc/meminfo").read_text().split("MemAvailable:")[1].split()[0]) >= 160*1024,
                "resources")
        require(not any(int(row.split()[3].rpartition(":")[2]) in ports + [ports[0]+2]
                        for row in run("/usr/bin/ss", "-Hlnt").splitlines()), "port")
        if op == "inspect":
            return result
    config = base64.b64decode(q["config"], validate=True)
    marker = q["owner"].encode()
    template = base64.b64decode(q["unit"], validate=True)
    content = unit_content(template, persistent)
    if present:
        validate_files(root, config, marker)
    if installed:
        existing = checked(unit, 4096)
        # Allow cleanup of an exact pre-Reverse trial unit after an upgrade.
        legacy_stop = (op == "stop" and not persistent and not hot and
                       existing == template + b"RuntimeMaxSec=3600\n")
        require(existing == content or legacy_stop)
    if op == "stop":
        if installed:
            stop_service(unit, persistent)
            unit.unlink()
            sync_dir(unit.parent)
            systemd("daemon-reload")
            systemd("reset-failed", unit.name, optional=True)
        validate_files(root, config, marker)
        for filename in ("xray", "hop.json", "owner"):
            (root / filename).unlink()
        root.rmdir()
        sync_dir(root.parent)
        return result
    require(q["peer"] and (not q["entry"] or q["peer"] == caller))
    if op in ("health", "pause", "recover"):
        require(props.get("FragmentPath") == str(unit) and props.get("NeedDaemonReload") == "no")
        enabled = boot_enabled(unit, props)
        if op == "pause":
            stop_service(unit, True)
            result.update(state="stopped", enabled=False)
            return result
        if op == "health" and props.get("ActiveState") in ("inactive", "failed"):
            result.update(state="stopped", enabled=enabled)
            return result
    if op == "start":
        if present:
            require(sha(sys.stdin.buffer.read((64 << 20) + 1)) == ARCHIVE, "artifact")
        else:
            prepare(root, config, marker)
        if not installed:
            write(unit, content, 0o644)
            sync_dir(unit.parent)
        systemd("daemon-reload")
    if op in ("start", "recover"):
        props = properties(unit.name)
        require(not props.get("DropInPaths") and props.get("FragmentPath") == str(unit)
                and props.get("NeedDaemonReload") == "no")
        if persistent and not boot_enabled(unit, props):
            systemd("enable", unit.name)
            link = boot_link(unit)
            require(link is not None)
            sync_dir(link.parent)
        if props.get("ActiveState") != "active":
            if props.get("ActiveState") == "failed":
                systemd("reset-failed", unit.name)
            systemd("start", unit.name)
    for _ in range(15):
        props = properties(unit.name)
        pid = props.get("MainPID", "0")
        if pid != "0" and props.get("ActiveState") == "active" and props.get("FragmentPath") == str(unit):
            listen = run("/usr/bin/ss", "-Hlntp").splitlines()
            owned = [line.split()[3] for line in listen if "pid=" + pid + "," in line]
            if sorted(owned) == sorted([local + ":" + str(port) for port in ports] + ["127.0.0.1:" + str(ports[0]+2)]):
                require(not props.get("DropInPaths") and props.get("NeedDaemonReload") == "no")
                if persistent:
                    result["enabled"] = boot_enabled(unit, props)
                    require(result["enabled"] or op == "health", "service")
                result.update(state="running", ports=sockets(pid, local, ports, q["peer"]))
                if hot:
                    result["reverse_links"] = reverse_links(pid, local, partner, ports[0]+4, q["entry"])
                return result
        time.sleep(.2)
    raise Refused("service")


if __name__ == "__main__":
    try:
        print(json.dumps(main()))
    except Refused as e:
        print(json.dumps({"error": str(e)}))
    except Exception:
        print('{"error":"host_error"}')
