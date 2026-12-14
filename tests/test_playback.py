"""Exercise real worker detachment and stop requests with controlled audio commands."""

import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from time import monotonic, sleep

from tech_news import common, playback
from test_tech_news import aiff

STOPPED = "ニュースの読み上げを停止しました\n"
IDLE = "再生中のニュースはありません\n"


class PlaybackTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.state = self.root / ".work/playback"
        package = self.root / "tech_news"
        shutil.copytree(common.ROOT / "tech_news", package, ignore=shutil.ignore_patterns("__pycache__"))
        shutil.copytree(common.ROOT / "config", self.root / "config")
        self.narration = self.root / "narration/2026-12-13_050000.txt"
        self.narration.parent.mkdir()
        self.narration.write_text("読み上げをテストします。\n", encoding="utf-8")
        say = self.executable("say", f"""
import sys
from pathlib import Path
from time import sleep
if sys.argv[1:] == ['-v', '?']:
    print('Kyoko ja_JP # fixture')
    sys.exit(0)
text = sys.stdin.read().strip()
if text == 'fail':
    sys.exit(7)
if text == 'slow':
    Path('synth-started').touch()
    sleep(20)
Path(sys.argv[-1]).write_bytes({aiff(1)!r})
""")
        self.player = self.executable("afplay", """
from pathlib import Path
from time import monotonic, sleep
with Path('played').open('a') as log:
    log.write('started\\n')
deadline = monotonic() + 20
while not Path('finish-playback').exists() and monotonic() < deadline:
    sleep(0.04)
""")
        speech_file = package / "speech.py"
        speech_file.write_text(speech_file.read_text().replace('SAY = "/usr/bin/say"', f"SAY = {str(say)!r}")
                               .replace('if sys.platform != "darwin":', 'if False:'))
        player_file = package / "playback.py"
        player_file.write_text(player_file.read_text().replace('PLAYER = "/usr/bin/afplay"',
                                                              f"PLAYER = {str(self.player)!r}"))

    def executable(self, name, code):
        path = self.root / name
        path.write_text(f"#!{sys.executable}\n{code}")
        path.chmod(0o700)
        return path

    def cli(self, *args, expected=0):
        result = subprocess.run([sys.executable, str(Path(__file__).with_name("python_cli_fixture.py").resolve()), *args], cwd=self.root,
                                env=os.environ | {"PYTHONIOENCODING": "utf-8"},
                                text=True, encoding="utf-8", capture_output=True, timeout=8)
        self.assertEqual(result.returncode, expected, result.stderr)
        return result

    def wait_for(self, check):
        deadline = monotonic() + 5
        while not check() and monotonic() < deadline:
            sleep(0.05)
        self.assertTrue(check(), "worker did not reach expected state")

    def test_read_returns_while_playing_and_stop_allows_restart(self):
        self.addCleanup(self.cli, "stop")
        command = [sys.executable, str(Path(__file__).with_name("python_cli_fixture.py").resolve()), "read"]
        with (subprocess.Popen(command, cwd=self.root, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as first,
              subprocess.Popen(command, cwd=self.root, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as second):
            outputs = [process.communicate(timeout=8) for process in (first, second)]
        self.assertEqual(sorted([first.returncode, second.returncode]), [0, 1])
        self.assertIn("読み上げを開始しました", b"".join(pair[0] for pair in outputs).decode())
        self.assertIn("すでにニュースを読み上げています", b"".join(pair[1] for pair in outputs).decode())
        played = self.root / "played"
        self.wait_for(played.exists)
        self.assertTrue(playback.active(self.state))
        self.assertEqual(self.cli("read", "--script-only").stdout, "読み上げをテストします。\n")
        self.assertEqual(played.read_text().splitlines(), ["started"])

        other = self.root / "other-app"
        other.mkdir()
        with subprocess.Popen([str(self.player), "other.aiff"], cwd=other) as unrelated:
            try:
                self.wait_for((other / "played").exists)
                self.assertEqual(self.cli("stop").stdout, STOPPED)
                self.assertIsNone(unrelated.poll())
            finally:
                unrelated.terminate()
        self.assertFalse((self.state / "speech.aiff").exists())
        self.assertEqual(self.cli("stop").stdout, IDLE)

        self.cli("read")
        self.wait_for(lambda: played.read_text().splitlines() == ["started", "started"])
        (self.root / "finish-playback").touch()
        self.wait_for(lambda: not playback.active(self.state))
        self.assertFalse((self.state / "speech.aiff").exists())
        self.assertFalse((self.state / "stop").exists())
        self.assertEqual(self.cli("stop").stdout, IDLE)

    def test_stop_cancels_synthesis_and_clears_stale_requests(self):
        self.addCleanup(self.cli, "stop")
        self.assertEqual(self.cli("stop").stdout, IDLE)
        (self.state / "stop").touch()
        self.narration.write_text("slow\n")
        self.cli("read")
        self.wait_for((self.root / "synth-started").exists)
        self.assertEqual(self.cli("stop").stdout, STOPPED)
        self.assertFalse((self.root / "played").exists())
        self.assertFalse((self.state / "stop").exists())

    def test_synthesis_failure_logs_error_and_does_not_leave_active_playback(self):
        self.addCleanup(self.cli, "stop")
        self.narration.write_text("fail\n")
        self.cli("read")
        self.wait_for(lambda: not playback.active(self.state))
        self.assertIn("終了コード 7", (self.state / "error.log").read_text())
        self.assertFalse((self.state / "speech.aiff").exists())
        self.assertEqual(self.cli("stop").stdout, IDLE)

    def test_stop_rejects_a_symlinked_state_directory(self):
        outside = self.root / "other-app"
        outside.mkdir()
        marker = outside / "stop"
        marker.write_text("keep")
        self.state.parent.mkdir()
        self.state.symlink_to(outside)
        self.cli("stop", expected=1)
        self.assertEqual(marker.read_text(), "keep")
