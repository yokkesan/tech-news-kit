import json
import os
import plistlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime, timedelta
from pathlib import Path
from unittest.mock import Mock, patch

from tech_news import batch, collect, common, scheduling, snapshots, speech
from test_tech_news import story

NOW = datetime(2026, 12, 12, 8, 30, tzinfo=common.JST)
ROOT = common.ROOT


def result(entry, now=NOW, status="ok", candidates=None):
    if candidates is None:
        candidates = [] if status == "failed" else [{
            "url": "https://openai.com/index/test/", "title": "外部記事のテスト",
            "date_kind": "published", "source_datetime": now.isoformat(), "reference": None,
        }]
    return {
        "window_start": (now - timedelta(hours=24)).isoformat(), "window_end": now.isoformat(),
        "sources": [{
            "id": entry["id"], "status": status, "candidates": candidates,
            "detail": "raw test error 名前解決" if status == "failed" else "",
        }],
    }


def git(root, *args, env=None):
    return subprocess.run(["git", *args], cwd=root, capture_output=True, text=True,
                          check=True, timeout=15, env=env).stdout.strip()


class SnapshotTests(unittest.TestCase):
    def setUp(self):
        self.cfg = common.settings()
        self.entry = next(entry for entry in collect.sources(self.cfg) if entry["id"] == "openai-news")

    def save(self, directory, now=NOW, status="ok", candidates=None):
        with patch.object(collect, "collect", return_value=result(self.entry, now, status, candidates)):
            return snapshots.write_daily(directory, self.cfg, now)

    def test_snapshot_jst_date_and_minimal_metadata(self):
        now = datetime.fromisoformat("2026-12-11T23:45:00+00:00")
        target = "https://openai.com/index/test/?utm=tracking&token=keep-private#fragment"
        candidate = {
            "url": target, "title": "secret mock payload from feed", "body": "complete article",
            "source_datetime": now.isoformat(), "date_kind": "published",
        }
        another = candidate | {"url": "https://openai.com/index/test"}
        private = candidate | {"url": "https://openai.com/secrets/private"}
        wrong_host = candidate | {"url": "https://others.example.com/arbitrary"}
        user_leak = candidate | {"url": "https://openai.com/users/a%2540example.com"}
        with tempfile.TemporaryDirectory() as temp:
            path, good = self.save(Path(temp), now, candidates=[candidate, another, private, wrong_host, user_leak])
            doc = common.read_json(path)
        self.assertTrue(good)
        self.assertEqual(path.name, "2026-12-12.json")
        saved = doc["collection"]["sources"][0]["candidates"]
        self.assertEqual([item["url"] for item in saved], ["https://openai.com/index/test"])
        self.assertNotIn("keep-private", str(doc))
        self.assertNotIn("secret mock payload", str(doc))
        self.assertNotIn("complete article", str(doc))
        self.assertEqual(doc["last_attempt"]["sources"][0]["received"], 5)

    def test_uses_community_permalink_and_keeps_only_known_query(self):
        config = next(entry for entry in collect.sources(self.cfg) if entry["id"] == "hacker-news")
        raw = result(config, candidates=[{
            "url": "https://outside.example.com/new", "reference": "https://news.ycombinator.com/item?id=42",
            "title": "untrusted",
        }])
        collected = snapshots.normalize_sources(raw["sources"], [config], self.cfg)
        self.assertEqual(collected[0]["candidates"][0]["url"], "https://news.ycombinator.com/item?id=42")

    def test_preserves_last_good_snapshot_on_total_failure_and_records_new_day(self):
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            path, healthy = self.save(folder)
            old = common.read_json(path)
            self.assertTrue(healthy)
            path2, healthy = self.save(folder, NOW + timedelta(minutes=30), "failed")
            self.assertFalse(healthy)
            self.assertEqual(path2, path)
            changed = common.read_json(path2)
            self.assertEqual(old["snapshot_id"], changed["snapshot_id"])
            self.assertEqual(old["collection"], changed["collection"])
            self.assertEqual(changed["last_attempt"]["sources"][0]["reason"], "dns")
            self.assertNotIn("raw test error", str(changed))
            failed_path, healthy = self.save(folder, NOW + timedelta(days=1), "failed")
            self.assertFalse(healthy)
            self.assertNotEqual(failed_path, path)
            self.assertTrue(path.exists())
            failed = snapshots.read_snapshot(common.read_json(failed_path), failed_path.name, NOW + timedelta(days=1))
            self.assertTrue(all(row["status"] == "failed" for row in failed["sources"]))

    def test_same_day_same_candidates_keep_identifier_and_validation_rejects_tampering(self):
        with tempfile.TemporaryDirectory() as temp:
            candidates = result(self.entry)["sources"][0]["candidates"]
            path, _ = self.save(Path(temp), candidates=candidates)
            old = common.read_json(path)
            path, _ = self.save(Path(temp), NOW + timedelta(minutes=5), candidates=candidates)
            current = common.read_json(path)
            self.assertEqual(current["snapshot_id"], old["snapshot_id"])
            self.assertEqual(current["collection"]["window_end"], (NOW + timedelta(minutes=5)).isoformat())
            current["collection"]["sources"][0]["candidates"][0]["url"] = "https://others.example.com/hypothetical"
            with self.assertRaisesRegex(common.NewsError, "識別子"):
                snapshots.read_snapshot(current, path.name, NOW + timedelta(minutes=5))

    def test_rejects_data_symlink_without_overwrite(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            outside = root / "other.json"
            outside.write_text("keep this")
            link = root / "2026-12-12.json"
            link.symlink_to(outside)
            with self.assertRaisesRegex(common.NewsError, "シンボリックリンク"):
                self.save(root)
            self.assertEqual(outside.read_text(), "keep this")

    def test_git_fetch_reads_blob_from_other_branch_without_checkout(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            remote = root / "server"
            local = root / "client"
            remote.mkdir()
            local.mkdir()
            for repo, branch in [(remote, "daily-news-data"), (local, "main")]:
                git(repo, "init", "-b", branch)
                git(repo, "config", "user.name", "Test")
                git(repo, "config", "user.email", "test@example.com")
                git(repo, "config", "commit.gpgsign", "false")
                (repo / "keep.txt").write_text(branch)
                git(repo, "add", "keep.txt")
                git(repo, "commit", "-m", "initial")
            self.save(remote / "data", NOW)
            self.save(remote / "data", NOW + timedelta(days=1))
            self.save(remote / "data", NOW + timedelta(days=2), "failed")
            for path in sorted((remote / "data").glob("*.json")):
                git(remote, "add", "data/" + path.name)
            git(remote, "commit", "-m", "fixture snapshots")
            git(local, "remote", "add", "origin", str(remote))
            (local / "keep.txt").write_text("worktree change")
            with patch.object(common, "ROOT", local):
                [(token, selected), (_, next_day)] = snapshots.available_from_git(self.cfg, NOW + timedelta(days=2, minutes=1))
                self.cfg["automation"]["max_data_age_hours"] = 48
                self.assertEqual(list(snapshots.available_from_git(self.cfg, NOW + timedelta(days=3, minutes=1))), [])
            self.assertEqual(token, common.read_json(remote / "data/2026-12-12.json")["snapshot_id"])
            self.assertEqual(selected["window_end"], NOW.isoformat())
            self.assertEqual(next_day["window_end"], (NOW + timedelta(days=1)).isoformat())
            self.assertEqual(git(local, "branch", "--show-current"), "main")
            self.assertEqual((local / "keep.txt").read_text(), "worktree change")
            self.assertFalse((local / "data").exists())


def events(*values):
    return "\n".join(json.dumps(value) for value in values)


WEB_EVENT = {"type": "item.completed", "item": {
    "type": "web_search", "action": {"type": "open_page", "url": "https://openai.com/news/"},
}}
PRIMARY_EVENT = {"type": "item.completed", "item": {
    "type": "web_search", "action": {"type": "open_page", "url": "https://example.com/releases/new"},
}}
END_EVENT = {"type": "turn.completed"}


class LocalBatchTests(unittest.TestCase):
    def setUp(self):
        self.cfg = common.settings()
        self.collection = {
            "window_start": (NOW - timedelta(hours=24)).isoformat(),
            "window_end": NOW.isoformat(),
            "sources": [{"id": "openai-news", "name": "OpenAI News", "category": "ai",
                         "status": "ok", "web_url": "https://openai.com/news/", "candidates": []}],
        }
        self.facts = {"web_checked": ["openai-news"], "stories": [
            story("生成済みニュース", published=(NOW - timedelta(minutes=1)).isoformat(), supporting=[]),
        ]}

    def test_generate_once_and_repair_narration_without_calling_codex_again(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(common, "ROOT", Path(temp)):
            with patch.object(snapshots, "available_from_git", return_value=[("a" * 64, self.collection)]):
                with patch.object(batch, "verify_with_codex", return_value=self.facts) as verify:
                    path, narration, created = batch.generate(self.cfg, NOW)
                    self.assertTrue(created)
                    self.assertIn("生成済みニュース", narration.read_text())
                    self.assertEqual(speech.read(None, self.cfg["speech"], script_only=True,
                                                 latest_narration=True)[0], narration)
                    self.assertEqual(speech.read("narration/" + narration.name, self.cfg["speech"],
                                                 script_only=True)[0], narration)
                    narration.unlink()
                    self.assertEqual(batch.generate(self.cfg, NOW + timedelta(minutes=1)), (path, narration, False))
                    self.assertTrue(narration.is_file())
                    self.assertEqual(verify.call_count, 1)
                    self.assertEqual(len(list((Path(temp) / "reports").glob("*.md"))), 1)

    def test_interrupted_batch_does_not_publish_on_codex_failure(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(common, "ROOT", Path(temp)):
            with patch.object(snapshots, "available_from_git", return_value=[("a" * 64, self.collection)]):
                with patch.object(batch, "verify_with_codex", side_effect=batch.UsageLimitError("limit")):
                    with self.assertRaises(batch.UsageLimitError):
                        batch.generate(self.cfg, NOW)
                self.assertFalse((Path(temp) / "reports").exists())
                self.assertFalse((Path(temp) / "narration").exists())
                with patch.object(batch, "verify_with_codex", return_value=self.facts):
                    self.assertTrue(batch.generate(self.cfg, NOW)[2])

    def test_concurrent_run_stops_before_fetch_or_codex(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(common, "ROOT", Path(temp)):
            workspace = common.project_dir(".work", create=True)
            with snapshots.locked(workspace / "local-batch.lock"), patch.object(snapshots, "available_from_git") as fetch:
                with self.assertRaisesRegex(common.NewsError, "実行中"):
                    batch.generate(self.cfg, NOW)
            fetch.assert_not_called()

    def test_chatgpt_only_authentication_and_isolated_codex(self):
        calls = []

        def run(command, **kwargs):
            calls.append((command, kwargs))
            if command[1:3] == ["login", "status"]:
                return Mock(returncode=0, stdout="Logged in using ChatGPT", stderr="")
            output = Path(command[command.index("-o") + 1])
            output.write_text(json.dumps(self.facts))
            return Mock(returncode=0, stdout=events(WEB_EVENT, PRIMARY_EVENT, END_EVENT), stderr="")

        auth_vars = {"OPENAI_API_KEY": "test", "CODEX_API_KEY": "test", "GITHUB_TOKEN": "test"}
        with patch.dict(os.environ, auth_vars), patch.object(batch.subprocess, "run", side_effect=run):
            self.assertEqual(batch.verify_with_codex(self.collection, self.cfg), self.facts)
        for command, kwargs in calls:
            self.assertTrue(set(auth_vars).isdisjoint(kwargs["env"]))
            self.assertNotEqual(kwargs["cwd"], ROOT)
        command, kwargs = calls[-1]
        self.assertIn("--ignore-user-config", command)
        self.assertIn("--ephemeral", command)
        self.assertIn("read-only", command)
        self.assertIn("shell_tool", command)
        self.assertIn("unified_exec", command)
        self.assertIn("--search", command)
        self.assertIn("未信頼の日次データ", kwargs["input"])
        self.assertNotIn("OPENAI_API_KEY", kwargs["input"])

    def test_rejects_api_key_login(self):
        with patch.object(batch.subprocess, "run", return_value=Mock(returncode=0, stdout="Logged in using an API key", stderr="")):
            with self.assertRaises(batch.AuthenticationError):
                batch.ensure_chatgpt_login(ROOT, {})

    def test_codex_errors_and_search_requirement(self):
        cases = [
            (1, "Your usage limit has been reached", END_EVENT, batch.UsageLimitError),
            (1, "Unauthorized (401)", END_EVENT, batch.AuthenticationError),
            (1, "unavailable", END_EVENT, common.NewsError),
            (0, "", END_EVENT, common.NewsError),
            (0, "", {"type": "item.completed", "item": {"type": "command_execution"}}, common.NewsError),
        ]
        for code, stderr, event, error in cases:
            with self.subTest(stderr=stderr, event=event):
                response = Mock(returncode=code, stdout=events(event), stderr=stderr)
                with self.assertRaises(error):
                    batch.check_run(response)
        batch.check_run(Mock(returncode=0, stdout=events(WEB_EVENT, END_EVENT), stderr=""))
        blocked = WEB_EVENT | {"item": {"type": "web_search", "action": {"type": "open_page", "url": "https://zenn.dev/"}}}
        with self.assertRaisesRegex(common.NewsError, "閲覧"):
            batch.check_run(Mock(returncode=0, stdout=events(blocked, END_EVENT), stderr=""))

    def test_launch_agent_only_generates_report_and_transcript(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(common, "ROOT", Path(temp)):
            with patch.object(shutil, "which", return_value="/opt/homebrew/bin/codex"):
                agent = plistlib.loads(scheduling.launch_agent(8, 15, self.cfg))
            self.assertEqual(agent["StartCalendarInterval"], {"Hour": 8, "Minute": 15})
            self.assertEqual(agent["ProgramArguments"][-4:], ["tech_news", "generate-batch", "--scheduled-after", "08:15"])
            self.assertEqual(agent["StartInterval"], 1800)
            self.assertEqual(agent["WorkingDirectory"], temp)
            self.assertNotIn("RunAtLoad", agent)

    def test_manual_narration_uses_existing_audio_and_sanitizes_text(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(common, "ROOT", Path(temp)):
            directory = common.project_dir("narration", create=True)
            path = directory / "2026-12-12_083000.txt"
            path.write_text("テスト原稿 [[rate 600]]\nhttps://example.com/secret\n")
            with patch.object(speech, "say", return_value=None) as native:
                speech.read("narration/" + path.name, self.cfg["speech"])
            self.assertNotIn("rate 600", native.call_args.args[0])
            self.assertNotIn("https://", native.call_args.args[0])
            self.assertIn("テスト原稿", native.call_args.args[0])

    def test_batch_cli_from_git_through_orca_read_entrypoint(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            server, client, binaries = (root / name for name in ("server", "client", "bin"))
            for directory in (server, client, binaries):
                directory.mkdir()
            git(server, "init", "-b", "daily-news-data")
            git(client, "init", "-b", "main")
            git(client, "remote", "add", "origin", str(server))
            shutil.copytree(ROOT / "tech_news", client / "tech_news", ignore=shutil.ignore_patterns("__pycache__"))
            shutil.copytree(ROOT / "config", client / "config")
            reference = Path(".agents/skills/tech-news-report/references/verified-input.md")
            (client / reference).parent.mkdir(parents=True)
            shutil.copyfile(ROOT / reference, client / reference)
            source = next(s for s in collect.sources(self.cfg) if s["id"] == "openai-news")
            now = datetime.now(common.JST) - timedelta(seconds=5)
            with patch.object(collect, "collect", return_value=result(source, now)):
                snapshot, _ = snapshots.write_daily(server / "data", self.cfg, now)
            git(server, "add", "data/" + snapshot.name)
            git(server, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
                "commit", "-m", "fixture snapshot")
            verified = self.facts | {"stories": [story("定期生成の統合テスト", published=now.isoformat())]}
            model = binaries / "codex"
            model.write_text(
                f"#!{sys.executable}\n"
                "import sys\nfrom pathlib import Path\n"
                "if sys.argv[1:3] == ['login', 'status']:\n"
                "    print('Logged in using ChatGPT')\n    raise SystemExit(0)\n"
                f"Path(sys.argv[sys.argv.index('-o') + 1]).write_text({json.dumps(verified, ensure_ascii=False)!r})\n"
                f"print({events(WEB_EVENT, PRIMARY_EVENT, END_EVENT)!r})\n"
            )
            model.chmod(0o700)
            env = os.environ | {"PATH": str(binaries) + os.pathsep + os.environ["PATH"]}

            def cli(*args):
                proc = subprocess.run([sys.executable, "-m", "tech_news", *args], cwd=client, env=env,
                                      capture_output=True, text=True, check=False, timeout=15)
                self.assertEqual(proc.returncode, 0, proc.stderr)
                return proc.stdout

            self.assertIn("生成しました", cli("generate-batch"))
            self.assertIn("定期生成の統合テスト", cli("read", "--latest-narration", "--script-only"))
            self.assertIn("処理済みデータ", cli("generate-batch"))


if __name__ == "__main__":
    unittest.main()
