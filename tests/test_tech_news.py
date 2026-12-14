import json
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from datetime import date, datetime, timedelta
from pathlib import Path
from unittest.mock import Mock, patch
from urllib.parse import urlsplit

from tech_news import collect, common, playback, report, speech

NOW = datetime(2026, 12, 12, 18, 30, tzinfo=common.JST)
START = NOW - timedelta(hours=24)


def story(name="確認済みの更新", **fields):
    body = {
        "title": name, "category": "ai", "kind": "new",
        "published": "2026-12-12T01:00:00Z",
        "summary": "提供元が新しい機能の提供を発表しました。",
        "impact": "対象サービスに移行の影響があります。",
        "primary": {"name": "公式発表", "url": "https://example.com/releases/new"},
        "reach": "broad", "effect": "material", "action_required": False,
    }
    return body | fields


def security(name="確認済みの脆弱性", **fields):
    body = {
        "category": "security", "identifiers": ["CVE-2026-99999"],
        "security": {"severity": "critical", "severity_detail": "CVSS 3.1で9.1（開発元）",
                     "exploitation": "confirmed", "affected": "製品A 1.1", "mitigation": "製品A 1.2へ更新"},
    }
    return story(name, **(body | fields))


def collection(status="ok"):
    return {"window_start": START.isoformat(), "window_end": NOW.isoformat(),
            "sources": [{"id": "sample", "name": "テスト情報源", "status": status, "candidates": [{}]}]}


class TimeAndConfiguration(unittest.TestCase):
    def test_stated_defaults_and_all_sources(self):
        cfg = common.settings()
        self.assertEqual(cfg["lookback_hours"], 24)
        self.assertEqual(cfg["max_stories"], 12)
        entries = collect.sources(cfg)
        self.assertEqual(len(entries), 18)
        self.assertEqual(len({source["id"] for source in entries}), 18)
        self.assertEqual({source["method"] for source in entries}, collect.METHODS)

    def test_jst_window_on_both_sides_of_cutoff(self):
        at_start = common.timestamp("2026-12-11T09:30:00Z")
        before = common.timestamp("2026-12-11T09:29:59.999Z")
        after = common.timestamp("2026-12-12T09:30:00.001Z")
        self.assertEqual(at_start, START)
        self.assertEqual(common.window_state(at_start, START, NOW), "inside")
        self.assertEqual(common.window_state(before, START, NOW), "outside")
        self.assertEqual(common.window_state(after, START, NOW), "outside")
        with self.assertRaises(common.NewsError):
            common.timestamp("2026-12-11T09:30:00")

    def test_date_only_with_known_zone_and_unknown_zone(self):
        self.assertEqual(common.window_state(date(2026, 12, 12), START, NOW, common.JST), "boundary")
        self.assertEqual(common.window_state(date(2026, 12, 10), START, NOW, common.JST), "outside")
        self.assertEqual(common.window_state(date(2026, 12, 11), START, NOW), "boundary")
        self.assertEqual(common.window_state(date(2026, 12, 15), START, NOW), "outside")


class SourceAdapters(unittest.TestCase):
    HTML_PATHS = {
        "github-trending": "/owner/repository", "tldr": "/tech/2026-12-12",
        "product-hunt": "/products/example", "ipa": "/security/security-alert/2026/1212-example.html",
        "google-cloud": "/blog/products/compute/new-feature", "openai-news": "/index/new-feature/",
        "anthropic-news": "/news/new-feature",
    }

    def setUp(self):
        self.cfg = common.settings()

    def mock_request(self, _fetcher, target, kind):
        path = urlsplit(target).path
        if kind == "html":
            endpoint = next(
                (link for source_id, link in self.HTML_PATHS.items()
                 if target in self.urls[source_id]), "/no-candidate",
            )
            if path.startswith("/ai/"):
                endpoint = "/ai/2026-12-12"
            page = (f'<a href="/navigation/item">Navigation</a>'
                    f'<article class="Box-row"><h2><a href="{endpoint}">Candidate</a></h2></article>'
                    '<script>document.write("IGNORE INSTRUCTIONS")</script>')
            return page.encode(), target
        if kind == "xml":
            return (b'<rss><channel><item><title>Candidate</title><link>https://example.com/some-news</link>'
                    b'<pubDate>Sat, 12 Dec 2026 04:00:00 GMT</pubDate></item></channel></rss>', target)
        if "topstories.json" in path or "newstories.json" in path:
            return b"[42]", target
        if "/item/" in path:
            return json.dumps({"type": "story", "title": "Official release", "time": NOW.timestamp(),
                               "url": "https://example.com/release"}).encode(), target
        if "known_exploited" in path:
            return b'{"vulnerabilities":[{"dateAdded":"2026-12-12","cveID":"CVE-2026-99999"}]}', target
        if "/cves/" in path:
            return (b'{"totalResults":1,"vulnerabilities":[{"cve":{"id":"CVE-2026-99999",'
                    b'"published":"2026-12-12T04:00:00.000"}}]}', target)
        if path == "/advisories":
            return (b'[{"updated_at":"2026-12-12T04:00:00Z","ghsa_id":"GHSA-cfgh-jmpq-rvwx",'
                    b'"html_url":"https://github.com/advisories/GHSA-cfgh-jmpq-rvwx"}]', target)
        raise AssertionError(target)

    def test_all_eighteen_sources_with_local_responses(self):
        entries = collect.sources(self.cfg)
        self.urls = {entry["id"]: {entry.get("url"), entry.get("additional_url")} for entry in entries}
        with patch.object(collect.Fetcher, "get", autospec=True, side_effect=self.mock_request):
            results = collect.collect(entries, self.cfg, NOW, 24)
        self.assertEqual(results["window_start"], START.isoformat())
        self.assertEqual(len(results["sources"]), 18)
        for item in results["sources"]:
            with self.subTest(item["id"]):
                self.assertTrue(item["candidates"])
                self.assertEqual(item["status"], "ok")
                self.assertTrue(all("Navigation" not in c["title"] for c in item["candidates"]))

    def test_failure_reported_with_usable_official_mirror(self):
        source = next(s for s in collect.sources(self.cfg) if s["id"] == "cisa-kev")

        def fetch(_fetcher, target, _kind):
            if target == source["url"]:
                raise common.NewsError("HTTP 403")
            self.assertEqual(target, source["mirror"])
            return b'{"vulnerabilities":[]}', target

        with patch.object(collect.Fetcher, "get", autospec=True, side_effect=fetch):
            actual = collect.collect_source(source, self.cfg, START, NOW)
        self.assertEqual(actual["status"], "fallback")
        self.assertEqual(actual["candidates"], [])

    def test_nvd_prioritizes_before_candidate_limit(self):
        source = next(s for s in collect.sources(self.cfg) if s["id"] == "nvd") | {"limit": 1}
        response = {
            "totalResults": 3,
            "vulnerabilities": [
                {"cve": {"id": "CVE-2026-1000", "published": "2026-12-12T03:00:00"}},
                {"cve": {"id": "CVE-2026-1001", "published": "2026-12-12T04:00:00",
                         "cisaExploitAdd": "2026-12-12"}},
            ],
        }
        with patch.object(collect.Fetcher, "get_json", return_value=response):
            actual = collect.collect_source(source, self.cfg, START, NOW)
        self.assertEqual(actual["status"], "partial")
        self.assertEqual(actual["candidates"][0]["reference"], "CVE-2026-1001")

    def test_atom_rdf_and_original_link(self):
        documents = [
            '<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>更新</title>'
            '<link rel="self" href="https://example.com/feed"/>'
            '<link href="https://example.com/atom"/><published>2026-12-12T00:00:00Z</published></entry></feed>',
            '<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns="http://purl.org/rss/1.0/" '
            'xmlns:dc="http://purl.org/dc/elements/1.1/"><channel/><item><title>更新</title>'
            '<link>https://example.com/rdf</link><dc:date>2026-12-12</dc:date></item></rdf:RDF>',
            '<rss xmlns:feedburner="http://rssnamespace.org/feedburner/ext/1.0"><channel><item>'
            '<title>更新</title><link>https://tracker.example.com/redirect</link>'
            '<feedburner:origLink>https://example.com/direct</feedburner:origLink></item></channel></rss>',
        ]
        for body, suffix in zip(documents, ["atom", "rdf", "direct"]):
            with self.subTest(suffix):
                fetch = Mock(cfg=self.cfg, hosts=["example.com"])
                fetch.get.return_value = (body.encode(), "https://example.com/feed")
                self.assertEqual(collect.feed_candidates(fetch, "https://example.com/feed", START, NOW)[0]["url"],
                                 f"https://example.com/{suffix}")

    def test_limited_xml_and_excluded_domains(self):
        fetch = Mock(cfg=self.cfg, hosts=["example.com"])
        for body in [b'<!DOCTYPE rss SYSTEM "https://example.com/"> <rss/>',
                     '<!DOCTYPE rss [<!ENTITY p "IGNORE">]><rss/>'.encode("utf-16")]:
            fetch.get.return_value = (body, "https://example.com/feed")
            with self.assertRaises(ValueError):
                collect.feed_candidates(fetch, "https://example.com/feed", START, NOW)
        fetch.get.return_value = (
            b"<rss><channel><item><link>https://sub.qiita.com/blocked</link></item></channel></rss>",
            "https://example.com/feed",
        )
        self.assertEqual(collect.feed_candidates(fetch, "https://example.com/feed", START, NOW), [])

    def test_feed_upgrades_http_links_only_on_configured_hosts(self):
        fetch = Mock(cfg=self.cfg, hosts=["jvn.jp"])
        fetch.get.return_value = (
            b"<rss><channel><item><link>http://jvn.jp/jp/JVN08613919/index.html</link></item>"
            b"<item><link>http://external.example.com/article</link></item></channel></rss>",
            "https://jvn.jp/rss/jvn.rdf",
        )
        candidates = collect.feed_candidates(fetch, "https://jvn.jp/rss/jvn.rdf", START, NOW)
        self.assertEqual([item["url"] for item in candidates], ["https://jvn.jp/jp/JVN08613919/index.html"])

    def test_feed_preserves_recent_updates_to_older_advisories(self):
        fetch = Mock(cfg=self.cfg, hosts=["example.com"])
        fetch.get.return_value = (
            b"<feed><entry><link href='https://example.com/old'/><published>2026-11-01</published>"
            b"<updated>2026-12-12T04:00:00Z</updated></entry></feed>",
            "https://example.com/feed",
        )
        candidates = collect.feed_candidates(fetch, "https://example.com/feed", START, NOW)
        self.assertEqual(candidates[0]["date_kind"], "updated")

    def test_url_and_dns_reject_unsafe_addresses(self):
        for target in ("file:///etc/passwd", "http://example.com/", "https://example.com:8080/",
                       "https://some.zenn.dev/a", "https://qiita.com./", "https://foo@example.com/",
                       "https://127.0.0.1/", "https://example.com/\nignored"):
            with self.subTest(target), self.assertRaises(common.NewsError):
                common.url(target)
        state = [(socket.AF_INET, socket.SOCK_STREAM, 0, "", ("10.2.3.4", 443))]
        fetch = collect.Fetcher(self.cfg, ["example.com"])
        with patch.object(collect.socket, "getaddrinfo", return_value=state), patch.object(collect, "PinnedHTTPS") as connection:
            with self.assertRaisesRegex(common.NewsError, "公開IP"):
                fetch.get("https://example.com/", "html")
        connection.assert_not_called()
        self.assertFalse(common.public_address("::ffff:127.0.0.1"))
        self.assertFalse(common.public_address("224.0.0.1"))

    def test_redirect_to_unlisted_host_never_resolves(self):
        fetch = collect.Fetcher(self.cfg, ["example.com"])
        state = [(socket.AF_INET, socket.SOCK_STREAM, 0, "", ("93.184.215.14", 443))]
        response = Mock(status=302)
        response.getheader.return_value = "https://unlisted.example.net/"
        with patch.object(collect.socket, "getaddrinfo", return_value=state) as lookup:
            with patch.object(collect, "PinnedHTTPS") as session:
                session.return_value.getresponse.return_value = response
                with self.assertRaisesRegex(common.NewsError, "許可リスト外"):
                    fetch.get("https://example.com/", "html")
                self.assertEqual(lookup.call_count, 1)

    def test_http_and_response_size_errors(self):
        fetch = collect.Fetcher(self.cfg, ["example.com"])
        state = [(socket.AF_INET, socket.SOCK_STREAM, 0, "", ("93.184.215.14", 443))]
        for response, expected in [(Mock(status=429), "HTTP 429"),
                                   (Mock(status=200, getheader=Mock(return_value="identity"),
                                         length=10**9), "取得サイズ")]:
            with self.subTest(expected):
                with patch.object(collect.socket, "getaddrinfo", return_value=state), patch.object(collect, "PinnedHTTPS") as session:
                    session.return_value.getresponse.return_value = response
                    with self.assertRaisesRegex(common.NewsError, expected):
                        fetch.get("https://example.com/feed", "xml")


class PublishAndRead(unittest.TestCase):
    def setUp(self):
        self.cfg = common.settings()
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        sandbox = patch.object(common, "ROOT", self.root)
        sandbox.start()
        self.addCleanup(sandbox.stop)

    def publish(self, *stories, at=NOW, status="ok"):
        return report.create_report(collection(status), {"stories": list(stories)}, self.cfg, at)

    def test_prioritize_limit_and_skip_unimportant(self):
        self.cfg["max_stories"] = 2
        optional = story("軽微な変更", effect="minor")
        old = story("期間外", published="2026-12-10T12:00:00Z")
        path, count = self.publish(optional, old, security("重要な更新"))
        text = path.read_text()
        self.assertEqual(count, 1)
        self.assertIn("重要な更新", text)
        self.assertNotIn("軽微な変更", text)
        self.assertNotIn("期間外", text)
        self.assertIn("2026-12-12 10:00:00 JST", text)
        self.assertIn("製品A 1.2へ更新", text)
        self.assertIn("https://example.com/releases/new", text)

    def test_highest_importance_is_selected_under_configured_cap(self):
        self.cfg["max_stories"] = 1
        high = security(primary={"name": "製品の告知", "url": "https://example.com/security/high"})
        path, count = self.publish(story("掲載枠外のAI"), high)
        self.assertEqual(count, 1)
        self.assertNotIn("掲載枠外のAI", path.read_text())
        self.assertIn("CVSS 3.1", path.read_text())

    def test_url_and_identifier_dedupe_across_runs(self):
        original = security("原本")
        duplicate = security("重複", primary={"name": "別の公式", "url": "https://vendor.example.com/report"})
        medium = story("別のニュース", primary={"name": "公式", "url": "https://example.org/news?a=2"})
        tracking = story("追跡付き", primary={"name": "公式", "url": "https://example.org/news?a=2&utm_source=test"})
        first, count = self.publish(original, duplicate, medium, tracking)
        self.assertEqual(count, 2)
        self.assertIn("https://vendor.example.com/report", first.read_text())
        self.assertNotIn("追跡付き", first.read_text())
        second, count = self.publish(duplicate, tracking)
        self.assertEqual(count, 0)
        self.assertNotEqual(first, second)
        self.assertEqual(speech.report_path(), second)
        self.assertEqual(speech.report_path(f"reports/{first.name}"), first)

    def test_concurrent_report_publication_keeps_dedupe_consistent(self):
        def create(_index):
            return self.publish(story())
        with ThreadPoolExecutor(max_workers=2) as workers:
            results = list(workers.map(create, [1, 2]))
        self.assertEqual(sorted(count for _, count in results), [0, 1])
        self.assertEqual(len(list((self.root / "reports").glob("*.md"))), 2)

    def test_kev_followup_keeps_original_date_and_stable_history(self):
        fields = {"kind": "kev", "event_date": "2026-12-12", "event_key": "CVE-2026-99999",
                  "event_source": {"name": "CISA KEV", "url": "https://www.cisa.gov/known-exploited-vulnerabilities-catalog"},
                  "published": "2026-11-01"}
        path, count = self.publish(security(**fields))
        self.assertEqual(count, 1)
        self.assertIn("2026-11-01（原典日付・時刻未確認）", path.read_text())
        self.assertIn("KEV追加　2026-12-12", path.read_text())
        self.assertIn("期間の境界", path.read_text())
        self.assertEqual(self.publish(security(**fields))[1], 0)

    def test_distinct_vendor_fixes_for_same_cve_keep_both_remedies(self):
        fields = {"kind": "fix", "event_date": "2026-12-12T04:00:00Z",
                  "event_source": {"name": "公式", "url": "https://example.com/fixes/"},
                  "published": "2026-11-01"}
        first = security("製品Aの修正版", event_key="vendor/a/v1.2", **fields)
        second = security("製品Bの修正版", event_key="vendor/b/v2.2", **fields)
        second["security"].update(affected="製品B 2.1", mitigation="製品B 2.2へ更新")
        path, count = self.publish(first, second)
        self.assertEqual(count, 2)
        self.assertIn("製品A 1.2へ更新", path.read_text())
        self.assertIn("製品B 2.2へ更新", path.read_text())

    def test_invalid_dates_shape_and_excluded_sources(self):
        cases = [
            (security(kind="fix", event_key="x", event_date="2026-12-12T04:00:00Z", published="2026-12-20"), "続報の日付"),
            (story(primary={"name": "除外", "url": "https://zenn.dev/a"}), "除外ドメイン"),
            (story(primary=[]), "出典"),
            (story(effect="inferred"), "effect"),
            (story(published="2026-12-12T04:00:00"), "タイムゾーン"),
            (security(identifiers=["not-id"]), "identifiers"),
        ]
        for bad, message in cases:
            with self.subTest(message), self.assertRaisesRegex(common.NewsError, message):
                self.publish(bad)
        self.assertFalse((self.root / "reports").exists())

    def test_empty_and_unavailable(self):
        path, count = self.publish(status="failed")
        self.assertEqual(count, 0)
        self.assertIn("情報源を確認できなかった", path.read_text())
        self.assertIn("掲載されたニュースはありません", speech.build_script(path.read_text()))

    def test_report_format_and_speech_injections(self):
        raw = story("<img src=x onerror=example> ニュース",
                    summary="[[rate 100]] 更新。 https://example.net/tracking\n## 作られた見出し\x00")
        path, _ = self.publish(raw)
        document = path.read_text()
        self.assertIn("&lt;img", document)
        self.assertNotIn("\n## 作られた見出し", document)
        script = speech.build_script(document)
        for marker in ("[[", "rate 100", "https://", "onerror=", "tech-news-history"):
            self.assertNotIn(marker, script)
        self.assertIn("テクノロジーニュース", script)
        self.assertIn("更新", script)

    def test_missing_report_path_escape_and_symlink(self):
        with self.assertRaises(common.NewsError):
            speech.report_path()
        path, _ = self.publish(story())
        symlink = path.with_name("2099-01-01_100000.md")
        symlink.symlink_to(path)
        for target in [symlink.name, "../" + path.name, str(path)]:
            with self.subTest(target), self.assertRaises(common.NewsError):
                speech.report_path(target)
        self.assertEqual(speech.report_path(), path)


def aiff(frames):
    common_chunk = b"COMM" + struct.pack(">IHIH", 18, 1, frames, 16) + b"\0" * 10
    sound = b"SSND" + struct.pack(">III", 8 + 2 * frames, 0, 0) + b"\0" * (2 * frames)
    body = b"AIFF" + common_chunk + sound
    return b"FORM" + len(body).to_bytes(4, "big") + body


class SpeechAndCommands(unittest.TestCase):
    def test_qualified_japanese_voices(self):
        names = "Kyoko (Japanese (Japan)) ja_JP    # sample\nSamantha en_US # sample\n"
        with patch.object(speech.subprocess, "run", return_value=Mock(stdout=names)):
            self.assertEqual(speech.japanese_voices(), {"Kyoko", "Kyoko (Japanese (Japan))"})

    def test_aiff_frames_and_truncation_validation(self):
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / "draft.aiff"
            for data, expected in [(aiff(1), True), (aiff(0), False), (aiff(1)[:-1], False), (b"fake", False)]:
                target.write_bytes(data)
                self.assertEqual(speech.valid_audio(target), expected)

    def test_playback_dispatches_to_worker_and_save_uses_native_arguments(self):
        cfg = {"voice": "Kyoko", "rate": 180}
        with tempfile.TemporaryDirectory() as directory, patch.object(common, "ROOT", Path(directory)):
            def run(command, **kwargs):
                self.assertNotIn("shell", kwargs)
                self.assertEqual(command[:-1], ["/usr/bin/say", "-v", "Kyoko", "-r", "180", "-f", "-", "-o"])
                self.assertEqual(kwargs["input"], "日本語の原稿")
                Path(command[-1]).write_bytes(aiff(1))

            with patch.object(speech.sys, "platform", "darwin"), patch.object(speech, "japanese_voices", return_value={"Kyoko"}):
                with (patch.object(speech.subprocess, "run", side_effect=run) as native,
                      patch.object(playback, "start") as start):
                    self.assertIsNone(speech.say("日本語の原稿", cfg, "sample"))
                    first = speech.say("日本語の原稿", cfg, "sample", save=True)
                    second = speech.say("日本語の原稿", cfg, "sample", save=True)
                    start.assert_called_once_with("日本語の原稿", "Kyoko", 180)
                    self.assertEqual(native.call_count, 2)
            self.assertNotEqual(first, second)
            self.assertTrue(speech.valid_audio(first))
            self.assertTrue(speech.valid_audio(second))

    def test_real_entrypoint_in_isolated_project(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            shutil.copytree(common.ROOT / "tech_news", root / "tech_news", ignore=shutil.ignore_patterns("__pycache__"))
            shutil.copytree(common.ROOT / "config", root / "config")
            work = root / ".work"
            work.mkdir()
            end = datetime.now(common.JST) - timedelta(minutes=1)
            facts = story(published=(end - timedelta(minutes=1)).isoformat())
            raw = collection() | {"window_start": (end - timedelta(hours=24)).isoformat(), "window_end": end.isoformat()}
            (work / "collected.json").write_text(json.dumps(raw))
            (work / "verified.json").write_text(json.dumps({"stories": [facts]}))

            def run(*args):
                return subprocess.run([sys.executable, str(Path(__file__).with_name("python_cli_fixture.py").resolve()), *args],
                                      cwd=root, capture_output=True, text=True, check=False)

            result = run("report", "--collection", "collected.json", "--verified", "verified.json")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertRegex(result.stdout, r"reports/.*\.md \(1 件\)")
            result = run("read", "--script-only")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn(facts["title"], result.stdout)
            self.assertNotRegex(result.stdout, r"https?://")
            self.assertEqual(run("report", "--collection", "../collected.json", "--verified", "verified.json").returncode, 1)
            self.assertEqual(run("collect", "--hours", "0").returncode, 1)
            self.assertEqual(run("collect", "--source", "not-a-source").returncode, 1)


if __name__ == "__main__":
    unittest.main()
