"""Тесты адаптера Voice. Только фикстуры и временные файлы."""
import datetime as dt
import hashlib
import json
from pathlib import Path
import tempfile
import unittest

import voice_snapshot as voice

NOW = dt.datetime(2026, 12, 20, tzinfo=dt.timezone.utc)
PUBLISHED = "2026-12-19T23:00:00Z"


def fixture(rows, published=PUBLISHED):
    return json.dumps({"creationTime": published, "prefixes": rows}).encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


class VoiceTest(unittest.TestCase):
    def test_verified_import_preserves_original(self):
        raw = fixture([{"ipv4Prefix": "9.9.9.9/32"}, {"ipv4Prefix": "1.1.1.1/32"}])
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "input"
            source.write_bytes(raw)
            out = root / "snapshot"
            report = voice.prepare(source, out, digest(raw), "a" * 64, 24, NOW)
            self.assertEqual(report["age_seconds"], 3600)
            self.assertEqual(report["count"], 2)
            txt = out / "voice.txt"
            self.assertEqual(txt.read_text(), "1.1.1.1/32\n9.9.9.9/32\n")
            self.assertEqual(txt.stat().st_mode & 0o777, 0o600)
            change = json.loads((out / "changes.json").read_bytes())
            self.assertEqual(change["lists"][0]["import"]["sha256"], digest(txt.read_bytes()))
            self.assertEqual(change["lists"][0]["id"], "voice-ip")
            with self.assertRaises(ValueError):
                voice.prepare(source, out, digest(raw), "a" * 64, 24, NOW)
            self.assertEqual(source.read_bytes(), raw)

    def test_reject_untrusted_feed(self):
        host = {"ipv4Prefix": "1.1.1.1/32"}
        for raw in [b"", b"<html>", b"{", fixture([]), fixture([host, host]),
                    fixture([{"ipv4Prefix": "1.1.1.0/24"}]), fixture([{"ipv4Prefix": "127.0.0.1/32"}]),
                    fixture([{"ipv6Prefix": "::1/128"}]), fixture([host], "2027-01-01T00:00:00Z"),
                    fixture([host], "2026-12-17T23:59:59Z"), fixture([host], "2026-12-19T23:00:00"),
                    fixture([host]).replace(b'"prefixes":', b'"prefixes":[],"prefixes":')]:
            with self.subTest(length=len(raw)), self.assertRaises(ValueError):
                voice.parse(raw, digest(raw), 24, NOW)
        with self.assertRaises(ValueError):
            voice.parse(fixture([host]), "f" * 64, 24, NOW)


if __name__ == "__main__":
    unittest.main()
