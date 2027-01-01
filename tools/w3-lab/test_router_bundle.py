"""Offline tests for the router-only distribution. No SSH or device access."""
from pathlib import Path
import tempfile
import unittest

from build_clean import ROUTER_FILES, check_arm64, target_script
from bundle_home import router_installer, verify_release


class RouterRelease(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.kit = Path(tmp.name) / "input"
        self.output = Path(tmp.name) / "release"
        self.output.mkdir()
        for name in ROUTER_FILES:
            path = self.kit / name
            path.parent.mkdir(exist_ok=True, parents=True)
            path.write_text("fixture " + name)

    def test_openwrt_only(self):
        router_installer(self.kit, self.output)
        verify_release(self.output, self.kit)
        self.assertFalse(any(n.endswith((".py", ".pyz", ".html")) for n in ROUTER_FILES))
        self.assertEqual({p.name for p in self.output.iterdir()}, {"warren.run", "warren.run.sha256"})

    def test_unexpected_files(self):
        for name in ("profile.json", "warren-setup.pyz", "extra.py"):
            extra = self.kit / name
            extra.touch()
            with self.assertRaises(ValueError):
                router_installer(self.kit, self.output)
            extra.unlink()

    def test_board_specific(self):
        router_installer(self.kit, self.output, "r5c")
        verify_release(self.output, self.kit)
        header = (self.output / "warren.run").read_bytes().split(b"exit 0\n", 1)[0]
        self.assertIn(b"friendlyarm,nanopi-r5c", header)
        self.assertNotIn(b"friendlyarm,nanopi-r5s", header)
        for body, name in (("", "r5c"), ("friendlyarm,nanopi-r5s", "r4s"),
                           ("friendlyarm,nanopi-r5s " * 2, "r5c")):
            with self.assertRaises(ValueError):
                target_script(body, name)

    def test_incomplete_or_linked(self):
        file = self.kit / "install.sh"
        file.unlink()
        with self.assertRaises(ValueError):
            router_installer(self.kit, self.output)
        file.symlink_to(self.kit / "manifest.json")
        with self.assertRaises(ValueError):
            router_installer(self.kit, self.output)

    def test_wrong_executable(self):
        with self.assertRaises(ValueError):
            check_arm64(self.kit / "bin/warren-core")

    def test_tamper(self):
        router_installer(self.kit, self.output)
        (self.kit / "install.sh").write_text("changed")
        with self.assertRaises(ValueError):
            verify_release(self.output, self.kit)
        (self.output / "warren.run.sha256").write_text("")
        with self.assertRaises(ValueError):
            verify_release(self.output, self.kit)


if __name__ == "__main__":
    unittest.main()
