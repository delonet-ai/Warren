"""Offline checks for the test client's QUIC report. No aioquic or network required."""
import unittest
from unittest.mock import patch

from check_quic import diagnosis, https


class QuicReport(unittest.TestCase):
    @patch("check_quic.subprocess.run")
    def test_https_failure_retains_only_exit_code(self, run):
        run.return_value.returncode = 28
        run.return_value.stdout = "Set-Cookie: private"
        run.return_value.stderr = "private"
        self.assertEqual(https("en9", "192.0.2.1", "example.org", "198.18.0.2"),
                         {"error": "curl", "exit_code": 28})

    def test_last_confirmed_event(self):
        for probe, stage in [
            ({"status": 421}, "http_response"),
            ({"error": "OSError"}, "probe_error"),
            ({"received": 0, "close_code": 1}, "no_udp_response"),
            ({"received": 4, "handshake": True, "timeout": True}, "no_http_response"),
            ({"received": 1, "handshake": False, "timeout": True}, "incomplete_handshake"),
            ({"received": 1, "handshake": False, "close_code": 0x200}, "incomplete_handshake"),
        ]:
            with self.subTest(probe=probe):
                self.assertEqual(diagnosis(probe), {"stage": stage})

    def test_handshake_failure(self):
        result = diagnosis({"received": 2, "handshake": False, "close_code": 296})
        self.assertEqual(result, {"stage": "tls_alert", "alert": 40})


if __name__ == "__main__":
    unittest.main()
