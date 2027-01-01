#!/usr/bin/env python3
"""Read back one owned Xray instance, or update its verified exit-side peer."""
import base64
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile


def check(ok):
    if not ok:
        raise ValueError()


def run(*args):
    return subprocess.run(args, check=True, timeout=30, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                          env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"}).stdout.strip()


def private(p, limit):
    st = p.lstat()
    check(stat.S_ISREG(st.st_mode) and st.st_uid == 0 and not st.st_mode & 0o022
          and st.st_nlink == 1 and st.st_size <= limit)
    return p.read_bytes()


def replace(root, raw):
    with tempfile.TemporaryDirectory(dir=root.parent) as tmp:
        f = Path(tmp) / "hop.json"
        with f.open("xb") as stream:
            stream.write(raw)
            stream.flush()
            os.fchmod(stream.fileno(), 0o600)
            os.fsync(stream.fileno())
        run(str(root / "xray"), "run", "-test", "-c", str(f))
        f.replace(root / "hop.json")
        d = os.open(root, os.O_DIRECTORY)
        os.fsync(d)
        os.close(d)


def main(q):
    os.umask(0o077)
    check(os.getuid() == 0 and re.fullmatch("[0-9a-f]{32}", q["id"]))
    check(os.environ["SSH_CONNECTION"].split()[2] == q["address"])
    name = "warren-hop-" + q["id"]
    root = Path("/opt") / name
    lock = os.open("/opt", os.O_DIRECTORY | os.O_NOFOLLOW)
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    check(root.resolve() == root and root.stat().st_uid == 0 and not root.stat().st_mode & 0o022)
    check(private(root / "owner", 64) == q["owner"].encode())
    check(hashlib.sha256(private(root / "xray", 64 << 20)).hexdigest() ==
          "fc38e30d5f3810a5bca03c59918c34f87a1370449a14801725c6b702751e1601")
    cfg = private(root / "hop.json", 32768)
    old = base64.b64decode(q["before"], validate=True)
    new = base64.b64decode(q["after"], validate=True)
    check(cfg in (old, new) and len(new) <= 32768)
    unit = name + ".service"
    ctl = "/usr/bin/systemctl"
    check(run(ctl, "show", "-p", "FragmentPath", "--value", unit) ==
          ("/etc/systemd/system/" + unit).encode())
    check(not run(ctl, "show", "-p", "DropInPaths", "--value", unit))
    check(run(ctl, "is-enabled", unit) == b"enabled")
    if q["op"] == "snapshot":
        check(cfg == old == new)
        return {"ok": True, "config": base64.b64encode(cfg).decode(),
                "unit": base64.b64encode(private(Path("/etc/systemd/system") / unit, 8192)).decode()}
    if q["op"] == "rebind":
        if cfg != new:
            check(run(ctl, "is-active", unit) == b"active")
            replace(root, new)
        try:
            # Repeating after lost SSH must also cover a crash following rename.
            run(ctl, "restart", unit)
            check(run(ctl, "is-active", unit) == b"active")
        except Exception:
            if cfg == old:
                replace(root, old)
                run(ctl, "restart", unit)
            raise
    else:
        check(q["op"] == "inspect" and run(ctl, "is-active", unit) == b"active")
    return {"ok": True, "updated": cfg == new or q["op"] == "rebind"}


if __name__ == "__main__":
    try:
        print(json.dumps(main(json.loads(sys.stdin.buffer.readline(131072)))))
    except Exception:
        print('{"ok":false}')
