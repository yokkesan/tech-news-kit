"""Compare the Python backend with the fixture validated before removing the Go backend."""

from datetime import datetime
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch
from urllib.parse import parse_qsl, urlsplit

from tech_news import collect, common, report, snapshots, speech


class MigrationParityTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        path = Path(__file__).with_name("fixtures") / "python-parity.json"
        cls.fixture = common.read_json(path)
        cls.now = datetime.fromisoformat(cls.fixture["now"])
        cls.cfg = common.settings()

    def test_collection_and_snapshot(self):
        def request(_fetcher, target, kind):
            expected = next(requests)
            actual_url = urlsplit(target)
            expected_url = urlsplit(expected["target"])
            self.assertEqual(actual_url[:3], expected_url[:3])
            self.assertEqual(sorted(parse_qsl(actual_url.query)), sorted(parse_qsl(expected_url.query)))
            self.assertEqual(kind, expected["kind"])
            return expected["body"].encode(), expected["final"]

        start, end = snapshots.period(self.fixture["snapshot"]["collection"])
        rows = []
        for source in collect.sources(self.cfg):
            with self.subTest(source=source["id"]):
                fixture = self.fixture["sources"][source["id"]]
                requests = iter(fixture["requests"])
                with patch.object(collect.Fetcher, "get", autospec=True, side_effect=request):
                    row = collect.collect_source(source, self.cfg, start, end)
                self.assertEqual(row, fixture["expected"])
                self.assertIsNone(next(requests, None))
                rows.append(row)
        with patch.object(collect, "collect", return_value={
            "window_start": start.isoformat(), "window_end": end.isoformat(), "sources": rows,
        }):
            self.assertEqual(snapshots.collect_attempt(self.cfg, self.now), self.fixture["snapshot"])
        for version in ("legacy", "snapshot"):
            snapshot = self.fixture[version]
            self.assertEqual(snapshots.read_snapshot(snapshot, snapshot["date"] + ".json", self.now),
                             snapshot["collection"])

    def test_report_narration_and_deduplication(self):
        data = self.fixture["report"]
        with TemporaryDirectory() as directory, patch.object(common, "ROOT", Path(directory)):
            result, count = report.create_report(
                data["collection"], data["verified"], self.cfg, self.now,
                batch_id=self.fixture["snapshot"]["snapshot_id"],
            )
            self.assertEqual(count, data["count"])
            self.assertEqual(common.read_text(result), data["expected"])
            self.assertEqual(common.read_text(speech.save_narration(result)), data["narration"])
            duplicate, count = report.create_report(data["collection"], data["verified"], self.cfg, self.now)
            self.assertEqual(count, 0)
            self.assertEqual(common.read_text(duplicate), data["deduped"])
