"""Regression cases for the scheduled-news review findings."""

import io
import shutil
import subprocess
import tempfile
import unittest
from contextlib import redirect_stderr
from datetime import timedelta
from pathlib import Path
from unittest.mock import patch

from tech_news import batch, collect, common, report, snapshots, speech
from test_automation import NOW, ROOT, result
from test_tech_news import story


class ReviewRegressions(unittest.TestCase):
    def setUp(self):
        self.cfg = common.settings()
        self.sources = {source["id"]: source for source in collect.sources(self.cfg)}
        patcher = tempfile.TemporaryDirectory()
        self.addCleanup(patcher.cleanup)
        self.directory = Path(patcher.name)

    def attempt(self, end, first="ok", second="ok", now_seen=None):
        reference = now_seen or end
        rows = result(self.sources["openai-news"], reference, first)["sources"]
        other = [] if second == "failed" else [
            {"url": "https://www.anthropic.com/news/example-news", "source_datetime": end.isoformat()},
        ]
        rows += result(self.sources["anthropic-news"], end, second, other)["sources"]
        snapshot = result(self.sources["openai-news"], end)
        snapshot["sources"] = rows
        with patch.object(collect, "collect", return_value=snapshot):
            return snapshots.collect_attempt(self.cfg, end)

    def publish_attempt(self, attempt):
        return snapshots.store_daily(self.directory, attempt, self.cfg)[0]

    def test_partial_outage_keeps_only_candidates_in_new_window(self):
        self.cfg["lookback_hours"] = 1
        first_end = NOW
        raw = {
            "window_start": (NOW - timedelta(hours=1)).isoformat(), "window_end": NOW.isoformat(),
            "sources": [
                {"id": "openai-news", "status": "ok", "detail": "", "candidates": [
                    {"url": "https://openai.com/index/expired-item", "source_datetime": (NOW - timedelta(minutes=45)).isoformat()},
                    {"url": "https://openai.com/index/recent-item"},
                ]},
                {"id": "anthropic-news", "status": "ok", "detail": "", "candidates": []},
            ],
        }
        with patch.object(collect, "collect", return_value=raw):
            self.publish_attempt(snapshots.collect_attempt(self.cfg, first_end))
        second = self.attempt(NOW + timedelta(minutes=30), first="failed")
        second["collection"]["window_start"] = (NOW - timedelta(minutes=30)).isoformat()
        stored = common.read_json(self.publish_attempt(second))
        retained = next(row for row in stored["collection"]["sources"] if row["id"] == "openai-news")
        self.assertEqual(retained["status"], "partial")
        self.assertEqual([x["url"] for x in retained["candidates"]], ["https://openai.com/index/recent-item"])
        self.assertEqual(retained["candidates"][0]["seen_at"], NOW.isoformat())
        self.assertEqual(stored["last_attempt"]["sources"][0]["status"], "failed")
        third = self.attempt(NOW + timedelta(minutes=65), first="failed")
        third["collection"]["window_start"] = (NOW + timedelta(minutes=5)).isoformat()
        retained = common.read_json(self.publish_attempt(third))["collection"]["sources"][0]
        self.assertEqual(retained["status"], "failed")
        self.assertEqual(retained["candidates"], [])

    def test_priority_uses_severity_exploitation_identifiers_and_recency(self):
        nvd = self.sources["nvd"]
        urls = [f"https://nvd.nist.gov/vuln/detail/CVE-2026-{9900 + i}" for i in range(4)]
        items = [
            {"url": urls[0], "cvss": 4, "source_datetime": NOW.isoformat(), "title": "very important"},
            {"url": urls[1], "cvss": 9, "source_datetime": NOW.isoformat()},
            {"url": urls[2], "cvss": 2, "exploited": True, "reference": "CVE-2026-9902"},
            {"url": urls[3], "cvss": 9, "reference": "CVE-2026-9903", "source_datetime": (NOW - timedelta(hours=2)).isoformat()},
        ]
        raw = result(nvd, candidates=items)
        normalized = snapshots.normalize_sources(raw["sources"], [nvd], self.cfg)
        candidates = batch.candidate_input({"sources": normalized}, 3)["sources"][0]["candidates"]
        self.assertEqual([item["url"] for item in candidates], [urls[2], urls[3], urls[1]])
        self.assertTrue(all("title" not in item for item in candidates))
        items = [{"url": url, "source_datetime": (NOW + timedelta(minutes=offset)).isoformat()}
                 for url, offset in [(urls[0], -15), (urls[1], -5)]]
        normalized = snapshots.normalize_sources(result(nvd, candidates=items)["sources"], [nvd], self.cfg)
        self.assertEqual(batch.candidate_input({"sources": normalized}, 1)["sources"][0]["candidates"][0]["url"], urls[1])

    def test_status_only_changes_do_not_generate_new_ids_and_legacy_snapshots_remain_valid(self):
        first = self.attempt(NOW)
        path = self.publish_attempt(first)
        second = self.attempt(NOW + timedelta(minutes=10), first="failed")
        second["collection"]["sources"][1]["candidates"] = first["collection"]["sources"][1]["candidates"]
        archive = common.read_json(self.publish_attempt(second))
        self.assertEqual(archive["snapshot_id"], first["snapshot_id"])
        self.assertEqual(archive["collection"]["sources"][0]["status"], "partial")
        legacy = first | {"version": 1, "snapshot_id": snapshots.identity(first["date"], first["collection"]["sources"], 1)}
        self.assertEqual(snapshots.read_snapshot(legacy, path.name, NOW), legacy["collection"])

    def test_summary_records_merged_counts_and_suppresses_timestamp_only_updates(self):
        summaries = self.directory / "summaries"
        first = self.attempt(NOW)
        with redirect_stderr(io.StringIO()) as log:
            path, _ = snapshots.store_daily(self.directory, first, self.cfg, summary_dir=summaries)
            summary_path = summaries / path.name
            original = summary_path.read_bytes()
            end = NOW + timedelta(minutes=10)
            repeated = self.attempt(end, now_seen=NOW)
            repeated["collection"]["sources"][1]["candidates"] = first["collection"]["sources"][1]["candidates"]
            snapshots.store_daily(self.directory, repeated, self.cfg, summary_dir=summaries)
            self.assertEqual(summary_path.read_bytes(), original)

            outage = self.attempt(end, first="failed")
            outage["collection"]["sources"][1]["candidates"] = first["collection"]["sources"][1]["candidates"]
            snapshots.store_daily(self.directory, outage, self.cfg, summary_dir=summaries)
        summary = common.read_json(summary_path)
        self.assertEqual(summary["collected_at"], end.isoformat())
        self.assertEqual(summary["candidate_count"], 2)
        self.assertEqual(summary["snapshot_id"], first["snapshot_id"])
        self.assertEqual(summary["sources"][0], {
            "id": "openai-news", "status": "failed", "received": 0, "saved": 1, "reason": "dns",
        })
        self.assertIn("openai-news\tfailed\treceived=0\tsaved=1\treason=dns", log.getvalue())

    def test_total_outage_keeps_previous_data_even_after_its_window_slides(self):
        first = self.attempt(NOW)
        self.publish_attempt(first)
        end = NOW + timedelta(hours=2)
        outage = self.attempt(end, first="failed", second="failed")
        outage["collection"]["window_start"] = (end - timedelta(hours=1)).isoformat()
        path, healthy = snapshots.store_daily(self.directory, outage, self.cfg)
        self.assertFalse(healthy)
        saved = common.read_json(path)
        self.assertEqual(saved["collection"], first["collection"])
        self.assertEqual(saved["last_attempt"]["at"], end.isoformat())

    def test_summary_rejects_symlink(self):
        path = self.publish_attempt(self.attempt(NOW))
        summaries = self.directory / "summaries"
        summaries.mkdir()
        (summaries / path.name).symlink_to(path)
        with self.assertRaisesRegex(common.NewsError, "シンボリックリンク"):
            snapshots.store_summary(summaries, path.name, common.read_json(path))

    def test_public_routes_reject_unapproved_paths_and_private_identifiers_on_same_host(self):
        openai = self.sources["openai-news"]
        invalid = [
            "https://openai.com/private/notes",
            "https://openai.com/index/preview-sample",
            "https://openai.com/index/8e4d15ad-a478-46c7-96b8-dda771661008",
            "https://openai.com/index/file%252Ftoken",
        ]
        for address in invalid:
            with self.subTest(address=address), self.assertRaises(common.NewsError):
                snapshots.public_url(address, self.cfg, openai)
        self.assertEqual(snapshots.public_url("https://openai.com/research/public-report/?token=fixture",
                                             self.cfg, openai), "https://openai.com/research/public-report")
        with self.assertRaises(common.NewsError):
            snapshots.public_url("https://news.ycombinator.com/item?id=1&id=2", self.cfg, self.sources["hacker-news"])
        with self.assertRaises(common.NewsError):
            snapshots.public_url("https://news.ycombinator.com/item?source=fixture", self.cfg, self.sources["hacker-news"])

    def test_all_source_routes_accept_a_public_article(self):
        examples = {
            "hacker-news": "https://news.ycombinator.com/item?id=123",
            "github-trending": "https://github.com/owner/sample-repo",
            "infoq": "https://www.infoq.com/news/2026/12/sample-story/",
            "lobsters": "https://lobste.rs/s/3zrrdg/sample_story",
            "tldr": "https://tldr.tech/ai/2026-12-12",
            "product-hunt": "https://www.producthunt.com/products/sample-product/launches/sample-launch",
            "cisa-kev": "https://www.cisa.gov/known-exploited-vulnerabilities-catalog?search_api_fulltext=CVE-2026-9999",
            "nvd": "https://nvd.nist.gov/vuln/detail/CVE-2026-9999",
            "github-advisory": "https://github.com/advisories/GHSA-cfgh-jmpq-rvwx",
            "jvn": "https://jvn.jp/jp/JVN%2308613919/index.html",
            "ipa": "https://www.ipa.go.jp/security/security-alert/2026/1209-adobereader.html",
            "the-hacker-news": "https://thehackernews.com/2026/12/sample-story.html",
            "github-changelog": "https://github.blog/changelog/2026-12-12-sample-update/",
            "google-cloud": "https://cloud.google.com/blog/products/compute/new-feature",
            "aws-whats-new": "https://aws.amazon.com/about-aws/whats-new/2026/12/sample-release/",
            "openai-news": "https://openai.com/index/sample-story/",
            "anthropic-news": "https://www.anthropic.com/news/sample-story",
            "cloudflare-blog": "https://blog.cloudflare.com/sample-story/",
        }
        self.assertEqual(set(examples), set(self.sources))
        for source, address in examples.items():
            with self.subTest(source=source):
                self.assertTrue(snapshots.public_url(address, self.cfg, self.sources[source]))

    def test_handoff_requires_public_schema_and_rejects_recomputed_hash_with_private_url(self):
        entries = list(self.sources.values())
        raw = result(self.sources["openai-news"])
        raw["sources"] = [
            (result(entry)["sources"][0] if entry["id"] == "openai-news"
             else result(entry, status="failed")["sources"][0])
            for entry in entries
        ]
        with patch.object(collect, "collect", return_value=raw):
            attempt = snapshots.collect_attempt(self.cfg, NOW)
        path = self.directory / (attempt["date"] + ".json")
        path.write_bytes(snapshots.json_bytes(attempt))
        self.assertEqual(snapshots.read_handoff(self.directory, self.cfg, NOW), attempt)
        rows = attempt["collection"]["sources"]
        candidate = next(row for row in rows if row["id"] == "openai-news")["candidates"][0]
        candidate["url"] = "https://openai.com/private/fixture"
        attempt["snapshot_id"] = snapshots.identity(attempt["date"], rows)
        path.write_bytes(snapshots.json_bytes(attempt))
        with self.assertRaisesRegex(common.NewsError, "未許可"):
            snapshots.read_handoff(self.directory, self.cfg, NOW)
        candidate["url"] = "https://openai.com/index/test"
        candidate["title"] = "unexpected model instruction"
        attempt["snapshot_id"] = snapshots.identity(attempt["date"], rows)
        path.write_bytes(snapshots.json_bytes(attempt))
        with self.assertRaisesRegex(common.NewsError, "未許可"):
            snapshots.read_handoff(self.directory, self.cfg, NOW)
        (self.directory / "unexpected.txt").write_text("extra")
        with self.assertRaisesRegex(common.NewsError, "1ファイル"):
            snapshots.read_handoff(self.directory, self.cfg, NOW)

    @unittest.skipUnless(shutil.which("ruby") and shutil.which("bash"), "Ruby YAML / Bash are optional validation tools")
    def test_workflow_separates_permissions_and_passes_immutable_artifact_id(self):
        subprocess.run(["ruby", "-ryaml", "-e", '''
wf=YAML.safe_load_file(ARGV.fetch(0))
abort unless wf.fetch("permissions")=={}
jobs=wf.fetch("jobs")
collect=jobs.fetch("collect")
save=jobs.fetch("save")
abort unless collect.fetch("permissions")=={"contents"=>"read"}
abort unless save.fetch("permissions")=={"contents"=>"write"} && save.fetch("needs")=="collect"
abort unless collect.fetch("outputs").fetch("artifact-id").include?("steps.handoff.outputs.artifact-id")
abort unless save.fetch("steps").any? { |step| step.dig("with","artifact-ids").to_s.include?("needs.collect.outputs.artifact-id") }
abort unless save.fetch("steps").any? { |step| step.fetch("run", "").include?("A single artifact ID is required") }
abort unless save.fetch("steps").any? { |step| step.fetch("run","").include?("save-batch --input-dir") }
abort if collect.fetch("steps").any? { |step| step.fetch("run","").include?("git push") }
jobs.each_value { |job| job.fetch("steps").each { |step| if step["run"]; IO.popen(["bash","-n"],"w"){|p| p.write(step["run"])}; abort unless $?.success?; end } }
''', str(ROOT / ".github/workflows/collect-news.yml")], check=True, capture_output=True, timeout=15)

    def test_latest_target_chooses_newer_manual_report_and_preserves_explicit_paths(self):
        with patch.object(common, "ROOT", self.directory):
            source = {"window_start": (NOW - timedelta(hours=1)).isoformat(),
                      "window_end": NOW.isoformat(), "sources": []}
            old, _ = report.create_report(source, {"stories": [story("旧版の原稿", published=NOW.isoformat())]},
                                          self.cfg, NOW)
            narration = speech.save_narration(old)
            new, _ = report.create_report(source, {"stories": [
                story("新しい手動レポート", published=NOW.isoformat(),
                      primary={"url": "https://example.com/a-new-report", "name": "公式"}),]},
                                          self.cfg, NOW + timedelta(minutes=1))
            path, data = speech.read(None, self.cfg["speech"], script_only=True)
            self.assertEqual(path, new)
            self.assertIn("新しい手動レポート", data)
            self.assertEqual(speech.read(narration.name, self.cfg["speech"], script_only=True)[0], narration)
            self.assertEqual(speech.read(None, self.cfg["speech"], script_only=True, latest_narration=True)[0], narration)
            self.assertEqual(speech.read("reports/" + new.name, self.cfg["speech"], script_only=True)[0], new)


class QueueAndEvidenceRegressions(unittest.TestCase):
    def setUp(self):
        self.cfg = common.settings()
        self.root = tempfile.TemporaryDirectory()
        self.addCleanup(self.root.cleanup)
        patcher = patch.object(common, "ROOT", Path(self.root.name))
        patcher.start()
        self.addCleanup(patcher.stop)
        self.state = Path(self.root.name) / ".work" / "batch-state.json"

    def dataset(self, end):
        return {"window_start": (end - timedelta(hours=24)).isoformat(), "window_end": end.isoformat(),
                "sources": [{"id": "openai-news", "name": "OpenAI News", "category": "ai",
                             "status": "ok", "web_url": "https://openai.com/news/", "candidates": []}]}

    def facts(self, data, _cfg):
        end = snapshots.period(data)[1]
        return {"stories": [story("作成済み", published=end.isoformat(), primary={
            "name": "公式発表", "url": "https://example.com/" + end.date().isoformat(),})]}

    def test_pending_days_are_processed_in_order_with_a_per_run_limit(self):
        self.cfg["automation"]["max_batches_per_run"] = 1
        days = [("a" * 64, self.dataset(NOW - timedelta(days=3))),
                ("b" * 64, self.dataset(NOW - timedelta(days=1))),
                ("c" * 64, self.dataset(NOW))]
        with patch.object(snapshots, "available_from_git", return_value=days), patch.object(batch, "verify_with_codex", side_effect=self.facts) as verify:
            for number in range(1, 4):
                self.assertTrue(batch.generate(self.cfg, NOW)[2])
                self.assertEqual(verify.call_count, number)
            self.assertFalse(batch.generate(self.cfg, NOW)[2])
            self.assertEqual(verify.call_count, 3)
        self.assertEqual([call.args[0] for call in verify.call_args_list], [day[1] for day in days])
        self.assertEqual(common.read_json(self.state)["completed"], [day[0] for day in days])

    def test_delayed_arrival_is_rechecked_without_reprocessing_yesterday(self):
        old = ("a" * 64, self.dataset(NOW - timedelta(days=1)))
        incoming = ("b" * 64, self.dataset(NOW + timedelta(minutes=20)))
        with patch.object(snapshots, "available_from_git", side_effect=[[old], [old, incoming]]) as fetch:
            with patch.object(batch, "verify_with_codex", side_effect=self.facts) as verify:
                batch.generate(self.cfg, NOW, scheduled_after=(0, 0))
                with self.assertRaises(batch.BatchDeferred):
                    batch.generate(self.cfg, NOW + timedelta(minutes=20), scheduled_after=(0, 0))
                self.assertEqual(fetch.call_count, 1)
                batch.generate(self.cfg, NOW + timedelta(minutes=30), scheduled_after=(0, 0))
                self.assertEqual(verify.call_count, 2)
        self.assertIsNone(common.read_json(self.state)["retry_at"])

    def test_login_and_quota_have_distinct_cooldowns_and_leave_input_pending(self):
        candidate = ("a" * 64, self.dataset(NOW))
        for error, minutes in [(batch.AuthenticationError("login"), 60), (batch.UsageLimitError("limit"), 360)]:
            with self.subTest(error=type(error).__name__):
                if self.state.exists():
                    self.state.unlink()
                with patch.object(snapshots, "available_from_git", return_value=[candidate]) as fetch:
                    with patch.object(batch, "verify_with_codex", side_effect=error):
                        with self.assertRaises(type(error)):
                            batch.generate(self.cfg, NOW, scheduled_after=(0, 0))
                    self.assertEqual(common.read_json(self.state)["completed"], [])
                    self.assertEqual(common.read_json(self.state)["retry_at"], (NOW + timedelta(minutes=minutes)).isoformat())
                    with self.assertRaises(batch.BatchDeferred):
                        batch.generate(self.cfg, NOW + timedelta(minutes=minutes - 1), scheduled_after=(0, 0))
                    self.assertEqual(fetch.call_count, 1)

    def test_citations_and_followups_must_match_actual_open_page_urls(self):
        valid = story("確認済み", primary={"url": "https://openai.com/index/source/", "name": "公式"}, supporting=[
            {"url": "https://example.com/not-opened", "name": "未閲覧"},
        ])
        misleading = story("未確認", primary={"url": "https://example.com/unrelated-claim", "name": "架空"})
        update = valid | {"title": "未確認の続報", "kind": "fix",
                          "event_source": {"url": "https://openai.com/index/unchecked-patch", "name": "修正版"}}
        evidence = {"https://openai.com/index/source", "https://openai.com/news"}
        verified = batch.filter_verified({"web_checked": ["false-model-id"], "stories": [valid, misleading, update]},
                                         self.dataset(NOW), evidence, self.cfg["excluded_domains"])
        self.assertEqual(verified["stories"], [valid | {"supporting": []}])
        self.assertEqual(verified["web_checked"], ["openai-news"])
        with self.assertRaisesRegex(common.NewsError, "一次出典"):
            batch.filter_verified({"web_checked": ["openai-news"], "stories": [misleading]},
                                  self.dataset(NOW), {"https://example.org/unrelated"}, self.cfg["excluded_domains"])

    def test_publisher_feed_refines_date_only_after_matching_verified_source(self):
        article = "https://blog.github.com/changelog/2026-12-12-example"
        input_story = story(published="2026-12-12", primary={"name": "公式発表", "url": article + "/"})
        archived = {"url": article, "date_kind": "published", "source_datetime": "2026-12-12T20:14:56Z"}
        data = self.dataset(NOW + timedelta(days=1))
        data["sources"] = [{"id": "github-changelog", "web_url": "https://blog.github.com/changelog/",
                            "candidates": [archived]}]
        kwargs = {"publisher_sources": {"github-changelog"}}
        verified = batch.filter_verified({"stories": [input_story]}, data, {article},
                                         self.cfg["excluded_domains"], **kwargs)
        self.assertEqual(verified["stories"][0]["published"], "2026-12-13T05:14:56+09:00")

        for candidate, options in [(archived | {"date_kind": "updated"}, kwargs), (archived, {})]:
            with self.subTest(candidate=candidate, options=options):
                data["sources"][0]["candidates"] = [candidate]
                verified = batch.filter_verified({"stories": [input_story]}, data, {article},
                                                 self.cfg["excluded_domains"], **options)
                self.assertEqual(verified["stories"][0]["published"], "2026-12-12")


if __name__ == "__main__":
    unittest.main()
