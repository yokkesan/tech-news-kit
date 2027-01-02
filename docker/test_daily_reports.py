from datetime import date
from pathlib import Path
import sqlite3
import subprocess
import sys
import unittest
from unittest.mock import patch

from daily_reports import process_due


class DailyReportsTest(unittest.TestCase):
    def test_failed_day_is_retried_without_blocking_the_next_day(self):
        day = date(2026, 12, 26)
        next_day = date(2026, 12, 27)
        with sqlite3.connect(":memory:") as state:
            state.execute("CREATE TABLE completed (day TEXT PRIMARY KEY)")
            with patch("daily_reports.subprocess.run") as command:
                generated = []

                def execute(args, **kwargs):
                    if args[:2] in (("git", "ls-tree"), ["git", "ls-tree"]):
                        return subprocess.CompletedProcess(args, 0, "2026-12-26.json\n2026-12-27.json\n")
                    if args[0] == sys.executable:
                        generated.append(args[args.index("--date") + 1])
                        if len(generated) == 1:
                            raise subprocess.CalledProcessError(1, args)
                        return subprocess.CompletedProcess(
                            args, 0, '{"saved": true, "created": false, "report": "report.md"}',
                        )
                    return subprocess.CompletedProcess(args, 0, "")

                command.side_effect = execute
                self.assertFalse(process_due(Path("."), state, day, next_day))
                self.assertEqual(state.execute("SELECT day FROM completed").fetchall(), [(next_day.isoformat(),)])
                self.assertTrue(process_due(Path("."), state, day, next_day))
                self.assertTrue(process_due(Path("."), state, day, next_day))
                self.assertEqual(generated, [day.isoformat(), next_day.isoformat(), day.isoformat()])
                self.assertEqual(state.execute("SELECT day FROM completed ORDER BY day").fetchall(),
                                 [(day.isoformat(),), (next_day.isoformat(),)])



if __name__ == "__main__":
    unittest.main()
