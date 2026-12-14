import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from tech_news.common import ROOT


class ViewCommand(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        shutil.copytree(ROOT / "tech_news", self.root / "tech_news",
                        ignore=shutil.ignore_patterns("__pycache__"))
        self.reports = self.root / "reports"

    def view(self, *arguments):
        return subprocess.run([sys.executable, str(Path(__file__).with_name("python_cli_fixture.py").resolve()), "view", *arguments],
                              cwd=self.root, capture_output=True, check=False)

    def test_latest_date_and_filename_return_original_markdown(self):
        self.reports.mkdir()
        saved = {
            "2026-12-11_080000.md": "# レポート\r\n\r\n- **元の本文**",
            "2026-12-11_080000_001.md": "# 同時刻の後続レポート\n",
            "2026-12-12_080000.md": "# 最新\n\n[出典](https://example.com)\n<!-- メタデータ -->\n",
        }
        for name, body in saved.items():
            (self.reports / name).write_bytes(body.encode())
        (self.reports / "notes.md").write_text("レポート以外")
        (self.reports / "2026-12-13_080000.md").mkdir()
        (self.root / "narration").mkdir()
        (self.root / "narration/2026-12-14_080000.txt").write_text("別の読み上げ原稿")

        selections = [
            ((), "2026-12-12_080000.md"),
            (("2026-12-11",), "2026-12-11_080000_001.md"),
            (("2026-12-11_080000.md",), "2026-12-11_080000.md"),
            (("reports/2026-12-11_080000.md",), "2026-12-11_080000.md"),
        ]
        for arguments, filename in selections:
            with self.subTest(arguments=arguments):
                result = self.view(*arguments)
                self.assertEqual(result.returncode, 0)
                self.assertEqual(result.stdout, saved[filename].encode())
                self.assertEqual(result.stderr, b"")
        self.assertEqual({path.name for path in self.root.iterdir()}, {"tech_news", "reports", "narration"})

    def test_missing_or_invalid_selection_reports_an_error(self):
        cases = [
            ((), "保存済みレポートがありません"),
            (("2026-12-10",), "2026-12-10 の保存済みレポートがありません"),
            (("2026-02-30",), "実在する生成日"),
            (("2026-12-10_080000.md",), "対象ファイルが見つかりません"),
            (("notes.md",), "ファイル名の形式が無効"),
        ]
        for arguments, message in cases:
            with self.subTest(arguments=arguments):
                result = self.view(*arguments)
                self.assertEqual(result.returncode, 1)
                self.assertEqual(result.stdout, b"")
                self.assertIn(message, result.stderr.decode())
        self.assertFalse(self.reports.exists())

    def test_reports_outside_the_directory_and_symlinks_are_rejected(self):
        self.reports.mkdir()
        filename = "2026-12-12_080000.md"
        outside = self.root / filename
        outside.write_bytes(b"outside reports")
        (self.reports / filename).symlink_to(outside)
        for arguments in [(), ("2026-12-12",), (filename,), (f"../{filename}",), (str(outside),)]:
            with self.subTest(arguments=arguments):
                result = self.view(*arguments)
                self.assertEqual(result.returncode, 1)
                self.assertEqual(result.stdout, b"")
        self.reports.rename(self.root / "saved")
        self.reports.symlink_to(self.root / "saved")
        result = self.view()
        self.assertEqual(result.returncode, 1)
        self.assertIn("reports にシンボリックリンクを使用できません", result.stderr.decode())
