import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from build_engine import build, credentials


class BuildCredentialsTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.file = self.root / ".env.local"
        self.api_hash = "ab" * 16

    def test_optional_pair_and_environment_precedence(self):
        self.assertIsNone(credentials(self.file, {}))
        self.file.write_text("TELEGRAM_API_ID=\nTELEGRAM_API_HASH=\n")
        self.assertIsNone(credentials(self.file, {}))
        self.file.write_text(f'export TELEGRAM_API_ID="42" # app\nTELEGRAM_API_HASH={self.api_hash}\n')
        self.assertEqual(credentials(self.file, {}), ("42", self.api_hash))
        override = {"TELEGRAM_API_ID": "7", "TELEGRAM_API_HASH": "cd" * 16}
        self.assertEqual(credentials(self.file, override), ("7", "cd" * 16))
        with self.assertRaisesRegex(ValueError, "TELEGRAM_API_HASH"):
            credentials(self.file, {"TELEGRAM_API_ID": "7"})

    @patch.dict(os.environ, {}, clear=True)
    @patch("build_engine.subprocess.run")
    def test_credentials_only_linked_into_daemon(self, run):
        run.return_value.returncode = 0
        self.file.write_text(f"TELEGRAM_API_ID=42\nTELEGRAM_API_HASH={self.api_hash}\n")
        build(self.root, self.root)
        daemon, client = (call.args[0] for call in run.call_args_list)
        flags = daemon[daemon.index("-ldflags") + 1]
        self.assertIn("chapp/telegram.buildAPIID=42", flags)
        self.assertIn("chapp/telegram.buildAPIHash=" + self.api_hash, flags)
        self.assertNotIn(self.api_hash, str(client))
        self.assertIn("profile.BuildConfig=", str(client))

    def test_invalid_input_is_not_executed_or_echoed(self):
        for value in ("bad-secret", "00" * 17, "$(touch marker)", "'unterminated"):
            self.file.write_text(f"TELEGRAM_API_ID=42\nTELEGRAM_API_HASH={value}\n")
            with self.assertRaises(ValueError) as raised:
                credentials(self.file, {})
            self.assertNotIn(value, str(raised.exception))


if __name__ == "__main__":
    unittest.main()
