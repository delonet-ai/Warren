"""Offline fixtures for the pinned Linux helper. No SSH or systemd required."""
import base64
import importlib.util
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    "vps", Path(__file__).resolve().parents[1] / "payload" / "warren-vps.py")
vps = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vps)


spec = importlib.util.spec_from_file_location(
    "hop", Path(__file__).resolve().parents[1] / "payload" / "warren-hop.py")
hop = importlib.util.module_from_spec(spec)
spec.loader.exec_module(hop)


spec = importlib.util.spec_from_file_location(
    "recovery", Path(hop.__file__).parent / "warren-recovery.py")
recovery = importlib.util.module_from_spec(spec)
spec.loader.exec_module(recovery)


class MigrationTest(unittest.TestCase):
    def test_atomic_rebind_and_failed_restart(self):
        import os
        from types import SimpleNamespace
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp).resolve()
            ident = "a" * 32
            unit = "warren-hop-" + ident + ".service"
            root = path / ("warren-hop-" + ident)
            root.mkdir(mode=0o700)
            config = root / "hop.json"
            config.write_bytes(b"old")
            request = dict(id=ident, owner="owner", address="192.0.2.1", op="rebind",
                           before=base64.b64encode(b"old"), after=base64.b64encode(b"new"))
            def fixture_file(name, limit):
                if name == config:
                    return config.read_bytes()
                return {"owner": b"owner", "xray": b"binary", unit: b"unit"}[name.name]

            failures = [True]
            def fake_run(command, *args):
                if command == str(root / "xray"):
                    self.assertIn("-test", args)
                    return b""
                self.assertEqual(command, "/usr/bin/systemctl")
                if args[0] == "show":
                    return ("/etc/systemd/system/" + unit).encode() if "FragmentPath" in args else b""
                if args[0] == "restart" and failures:
                    failures.pop()
                    raise RuntimeError("interrupted")
                return b"enabled" if args[0] == "is-enabled" else b"active"

            # Resolve only the protected /opt directory into this private fixture.
            real_open = os.open
            def local_open(name, flags, *args, **kwargs):
                return real_open(path if name == "/opt" else name, flags, *args, **kwargs)
            original = Path.stat
            def local_stat(name, *args, **kwargs):
                st = original(name, *args, **kwargs)
                if name == root:
                    return SimpleNamespace(st_uid=0, st_mode=st.st_mode)
                return st
            def fixture_path(name):
                return path if name == "/opt" else Path(name)

            h = SimpleNamespace(hexdigest=lambda: "fc38e30d5f3810a5bca03c59918c34f87a1370449a14801725c6b702751e1601")
            with patch.object(recovery, "Path", fixture_path), patch.object(recovery, "run", fake_run), \
                    patch.object(recovery, "private", fixture_file), patch.object(recovery.hashlib, "sha256", return_value=h), \
                    patch.object(Path, "stat", local_stat), patch.object(os, "open", local_open), \
                    patch.object(os, "getuid", return_value=0), patch.object(os, "umask"), \
                    patch.dict(os.environ, SSH_CONNECTION="192.0.2.5 22 192.0.2.1 22"), \
                    patch.object(recovery.fcntl, "flock", side_effect=lambda fd, _: os.close(fd)):
                with self.assertRaises(RuntimeError):
                    recovery.main(request)
                self.assertEqual(config.read_bytes(), b"old")
                for _ in range(2):
                    self.assertTrue(recovery.main(request)["ok"])
                    self.assertEqual(config.read_bytes(), b"new")
                self.assertEqual(recovery.main(dict(request, op="snapshot", before=request["after"]))["config"], "bmV3")
                with self.assertRaises(ValueError):
                    recovery.main(dict(request, owner="different"))
                self.assertEqual(config.read_bytes(), b"new")


class ServerTest(unittest.TestCase):
    def test_hop_lifetime(self):
        unit = (Path(hop.__file__).parent / "warren-hop.service").read_bytes()
        trial = hop.unit_content(unit, False)
        self.assertTrue(trial.endswith(b"\nRestart=no\nRuntimeMaxSec=3600\n"))
        self.assertNotIn(b"WantedBy=", trial)
        persistent = hop.unit_content(unit, True)
        self.assertNotIn(b"RuntimeMaxSec=", persistent)
        self.assertIn(b"Restart=on-failure", persistent)
        self.assertIn(b"WantedBy=multi-user.target", persistent)
        with self.assertRaises(hop.Refused):
            hop.unit_content(unit + b" ", False)

    def test_persistent_autostart_proof(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            unit = root / "warren-hop-fixture.service"
            unit.touch()
            wants = root / "multi-user.target.wants"
            wants.mkdir()
            link = wants / unit.name
            self.assertFalse(hop.boot_enabled(unit, {"UnitFileState": "disabled"}))
            with self.assertRaises(hop.Refused):
                hop.boot_enabled(unit, {"UnitFileState": "enabled"})
            link.symlink_to(unit)
            self.assertTrue(hop.boot_enabled(unit, {"UnitFileState": "enabled"}))
            with self.assertRaises(hop.Refused):
                hop.boot_enabled(unit, {"UnitFileState": "disabled"})
            link.unlink()
            link.symlink_to(root / "unrelated.service")
            with patch.object(hop, "systemd") as run, self.assertRaises(hop.Refused):
                hop.stop_service(unit, True)
            run.assert_not_called()
            self.assertTrue(link.is_symlink())

    def test_pause_keeps_owned_unit(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            unit = root / "warren-hop-fixture.service"
            unit.touch()
            wants = root / "multi-user.target.wants"
            wants.mkdir()
            link = wants / unit.name
            link.symlink_to(unit)
            unrelated = wants / "other.service"
            unrelated.touch()
            props = {"UnitFileState": "disabled", "ActiveState": "inactive",
                     "FragmentPath": str(unit)}
            with patch.object(hop, "systemd") as run, patch.object(hop, "properties", return_value=props):
                hop.stop_service(unit, True)
                hop.stop_service(unit, True)
                run.assert_any_call("stop", unit.name)
            self.assertFalse(link.is_symlink())
            self.assertTrue(unrelated.exists() and unit.exists())

    def test_registration_direction(self):
        m, e = "192.0.2.1", "192.0.2.2"
        rows = [
            f'0 0 {m}:38544 {e}:50001 users:(("xray",pid=19,fd=4))',
            f'0 0 {e}:50001 {m}:38544 users:(("xray",pid=23,fd=4))',
            f'0 0 {m}:38544 {e}:50002 users:(("xray",pid=190,fd=5))',
            f'0 0 {m}:38544 192.0.2.3:50003 users:(("xray",pid=19,fd=6))',
            f'0 0 {m}:50004 {e}:38544 users:(("xray",pid=19,fd=7))',
        ]
        with patch.object(hop, "run", return_value="\n".join(rows)):
            self.assertEqual(hop.reverse_links("19", m, e, 38544, True), [50001])
            self.assertEqual(hop.reverse_links("23", e, m, 38544, False), [50001])
            self.assertFalse(hop.reverse_links("23", e, m, 38544, True))

    def test_panel_backup_with_wal(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            db = root / "etc/x-ui/x-ui.db"
            db.parent.mkdir(parents=True)
            src = sqlite3.connect(db)
            try:
                src.execute("PRAGMA journal_mode=WAL")
                src.execute("CREATE TABLE demo(value TEXT)")
                src.execute("INSERT INTO demo VALUES ('fixture')")
                src.commit()
                temporary = tempfile.TemporaryDirectory
                with patch.object(vps, "Path", lambda p: Path(p) if Path(p).is_relative_to(root) else root / p.lstrip("/")), \
                        patch.object(vps, "ROOT", root / "test"), \
                        patch.object(vps, "UNIT", root / "unit"), \
                        patch.object(vps.tempfile, "TemporaryDirectory",
                                     lambda dir: temporary(dir=root)):
                    result = vps.backup()
                    self.assertEqual(list(result), ["panel"])
                    copy = root / "copy.db"
                    copy.write_bytes(base64.b64decode(result["panel"], validate=True))
                    restored = sqlite3.connect(copy)
                    try:
                        self.assertEqual(restored.execute("SELECT * FROM demo").fetchall(),
                                         [("fixture",)])
                    finally:
                        restored.close()
                    vps.UNIT.symlink_to(copy)
                    with self.assertRaisesRegex(vps.Refused, "unsafe_file"):
                        vps.backup()
            finally:
                src.close()

    def test_binding_and_ownership(self):
        conf = json.loads(vps.cfg(3300))
        self.assertEqual(conf["inbounds"][0]["listen"], "127.0.0.1")
        self.assertEqual(conf["outbounds"][0]["protocol"], "blackhole")
        for invalid in (True, 22, 65536, "443"):
            with self.assertRaises(vps.Refused):
                vps.cfg(invalid)
        rows = ['LISTEN 0 10 127.0.0.1:3300 0.0.0.0:* users:(("xray",pid=19,fd=4))']
        self.assertTrue(vps.listening(rows, 3300, "19"))
        self.assertFalse(vps.listening(rows, 3300, "1"))
        self.assertFalse(vps.listening(rows * 2, 3300, "19"))
        self.assertFalse(vps.listening([rows[0].replace("127.0.0.1", "0.0.0.0")], 3300, "19"))

    def test_changed_ownership_never_mutates(self):
        with patch.object(vps, "inspect", return_value={"owned_state": "foreign", "owned_port": 0}), \
                patch.object(vps, "run") as run, patch.object(vps, "create") as create:
            for old, port in ((0, 3300), (3300, 0)):
                with self.assertRaises(vps.Refused):
                    vps.manage({"owner": "a" * 32, "old": old, "port": port, "resume": True}, b"")
            run.assert_not_called()
            create.assert_not_called()


if __name__ == "__main__":
    unittest.main()
