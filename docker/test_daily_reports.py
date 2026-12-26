from datetime import date
from pathlib import Path
import sqlite3
import subprocess
import unittest
from unittest.mock import patch

from daily_reports import process_due


class DailyReportsTest(unittest.TestCase):
    def test_failed_push_is_retried_and_completed_day_is_not_repeated(self):
        day = date(2026, 12, 26)
        with sqlite3.connect(":memory:") as state:
            state.execute("CREATE TABLE completed (day TEXT PRIMARY KEY)")
            with patch("daily_reports.subprocess.run") as command:
                generated = []

                def execute(args, **kwargs):
                    if args[:2] in (("git", "ls-tree"), ["git", "ls-tree"]):
                        return subprocess.CompletedProcess(args, 0, "2026-12-26.json\n")
                    if args[0] == "tech-news":
                        generated.append(args)
                        if len(generated) == 1:
                            raise subprocess.CalledProcessError(1, args)
                        return subprocess.CompletedProcess(
                            args, 0, '{"saved": true, "created": false, "report": "report.md"}',
                        )
                    return subprocess.CompletedProcess(args, 0, "")

                command.side_effect = execute
                with self.assertRaises(subprocess.CalledProcessError):
                    process_due(Path("."), state, day, day)
                self.assertEqual(state.execute("SELECT day FROM completed").fetchall(), [])
                process_due(Path("."), state, day, day)
                process_due(Path("."), state, day, day)
                self.assertEqual(len(generated), 2)
                self.assertEqual(state.execute("SELECT day FROM completed").fetchall(), [(day.isoformat(),)])


if __name__ == "__main__":
    unittest.main()
