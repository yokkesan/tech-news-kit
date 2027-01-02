"""Persist report operations on the execution branch."""

import os
import re
import subprocess
import sys
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path

from . import batch, common, snapshots
from .common import MAX_INPUT, REPORT_NAME, NewsError

EXECUTION = f"refs/heads/{snapshots.DATA_BRANCH}"
MAIN = "refs/heads/main"
OBJECT_ID = re.compile(r"[0-9a-f]{40}|[0-9a-f]{64}")
BATCH = re.compile(r"<!-- tech-news-batch v1: [0-9a-f]{64} -->")
PUSH_ERROR = "レポートをローカルに保持しました。Gitの状態を確認し、tech-news sync で再試行してください。"


def git(*args, timeout=5):
    env = os.environ | {"GIT_TERMINAL_PROMPT": "0", "GIT_SSH_COMMAND": "ssh -o BatchMode=yes"}
    return subprocess.run(
        ["git", *args], cwd=common.ROOT, env=env, stdin=subprocess.DEVNULL,
        capture_output=True, check=True, timeout=timeout,
    ).stdout


def execution_branch():
    try:
        if (Path.cwd().resolve() == common.ROOT.resolve()
                and git("symbolic-ref", "--quiet", "HEAD").strip().decode() == EXECUTION
                and not git("rev-parse", "--show-prefix").strip()):
            return
    except subprocess.SubprocessError:
        pass
    raise NewsError("実行専用ブランチ report-submissions のルートで実行してください。")


def valid_name(name):
    if not isinstance(name, str) or not REPORT_NAME.fullmatch(name):
        return False
    try:
        datetime.fromisoformat(f"{name[:10]}T{name[11:17]}")
    except ValueError:
        return False
    return True


def markdown(data):
    if len(data) > MAX_INPUT or b"\0" in data:
        raise NewsError("レポートのMarkdown形式またはサイズが無効です。")
    try:
        value = data.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise NewsError("レポートのMarkdownはUTF-8で保存してください。") from exc
    if not value.strip():
        raise NewsError("レポートのMarkdownが空です。")
    return value


def validate_merge(base, tree, reports_only=False):
    if not all(OBJECT_ID.fullmatch(value) for value in (base, tree)):
        raise NewsError("変更前後のGitオブジェクトIDを指定してください。")
    changes = git("diff", "--raw", "--no-abbrev", "--no-renames", "-z", base, tree, "--",
                  *(("reports",) if reports_only else ()), timeout=60)
    fields = changes.split(b"\0")[:-1]
    if len(fields) % 2:
        raise NewsError("レポート差分の形式を確認できません。")
    for metadata, raw_path in zip(fields[::2], fields[1::2]):
        path = os.fsdecode(raw_path)
        meta = metadata.decode("ascii").split()
        if (len(meta) != 5 or meta[1] != "100644" or meta[4] not in {"A", "M"}
                or not path.startswith("reports/") or not valid_name(path[8:])):
            raise NewsError(f"レポートの追加・更新以外の変更を検出しました ({path!r})。")
        size = int(git("cat-file", "-s", meta[3]))
        if size > MAX_INPUT:
            raise NewsError(f"レポートが保存上限を超えています ({path!r})。")
        lines = markdown(git("cat-file", "blob", meta[3])).rstrip().splitlines()
        if len(lines) > 1 and lines[-1].startswith("<!-- tech-news-history v1: ") and BATCH.fullmatch(lines[-2]):
            hits = git("grep", "-l", "-z", "-F", "-e", lines[-2], tree, "--", "reports/")
            if hits.count(b"\0") != 1:
                raise NewsError(f"同じ収集データのレポートが重複しています ({path!r})。")


class ReportGit:
    def __init__(self, cfg):
        config = snapshots.automation(cfg)
        self.remote = config["git_remote"]
        self.timeout = config["git_timeout_seconds"]

    def run(self, *args):
        return git(*args, timeout=self.timeout)

    def unfinished(self):
        for ref in ("MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD"):
            try:
                self.run("rev-parse", "--quiet", "--verify", ref)
            except subprocess.CalledProcessError as exc:
                if exc.returncode != 1:
                    raise
            else:
                raise NewsError("進行中のGit操作を完了してから再実行してください。")
        if self.run("ls-files", "-u"):
            raise NewsError("Gitの競合を解消してから再実行してください。")

    def commit(self, names):
        execution_branch()
        paths = []
        for name in names:
            if not valid_name(name):
                raise NewsError("レポート名が無効です。")
            path = common.direct_file(common.project_dir("reports"), name, REPORT_NAME)
            markdown(common.read_text(path).encode())
            paths.append(f"reports/{name}")
        try:
            self.run("add", "--", *paths)
            if self.run("diff", "--cached", "--name-only", "HEAD", "--", *paths):
                self.run("-c", "core.hooksPath=/dev/null", "commit", "--only", "-m",
                         "Save tech news report", "--", *paths)
        except subprocess.SubprocessError as exc:
            raise NewsError("レポートを保存しました。Gitの状態を確認し、tech-news sync で再試行してください。") from exc

    def fetch(self, *refs):
        self.run("fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", self.remote, *refs)

    def merge(self, ref):
        execution_branch()
        self.run("-c", "core.hooksPath=/dev/null", "merge", "--no-edit", ref)

    def sync(self):
        data = self.run("ls-remote", "--heads", self.remote, MAIN, EXECUTION).decode()
        refs = {ref: oid for oid, ref in (line.split("\t", 1) for line in data.splitlines())
                if OBJECT_ID.fullmatch(oid)}
        if MAIN not in refs:
            raise NewsError("リモートの main が見つかりません。")
        self.fetch(*dict.fromkeys(refs.values()))
        for ref in (EXECUTION, MAIN):
            if ref in refs:
                self.merge(refs[ref])
        validate_merge(refs[MAIN], self.run("rev-parse", "HEAD").strip().decode(), reports_only=True)

    def push(self):
        execution_branch()
        self.run("push", self.remote, f"{EXECUTION}:{EXECUTION}")

    def push_reports(self):
        try:
            self.push()
            return
        except subprocess.SubprocessError:
            pass
        ref = f"refs/tech-news-kit/{self.remote}/{snapshots.DATA_BRANCH}"
        self.fetch(f"{EXECUTION}:{ref}")
        tip = self.run("rev-parse", "--verify", f"{ref}^{{commit}}").strip().decode()
        start = self.run("merge-base", "HEAD", tip).strip().decode()
        incoming = self.run("diff", "--name-only", "--no-renames", "-z", start, tip, "--").split(b"\0")[:-1]
        if (not incoming or any(not path.startswith(b"data/") for path in incoming)
                or self.run("diff", "--name-only", start, "HEAD", "--", "data")):
            raise NewsError(PUSH_ERROR)
        self.merge(tip)
        self.push()


def push_reports(operations):
    try:
        operations.push_reports()
    except subprocess.SubprocessError as exc:
        raise NewsError(PUSH_ERROR) from exc


@contextmanager
def report_changes(cfg, *, sync=False):
    execution_branch()
    operations = ReportGit(cfg)
    directory = common.project_dir(".work", create=True)
    with common.locked(directory / "report-changes.lock", nonblocking=True):
        operations.unfinished()
        journal = directory / "pending-reports.json"
        try:
            names = common.read_json(journal)
        except FileNotFoundError:
            names = []
        if not isinstance(names, list) or not all(valid_name(name) for name in names):
            raise NewsError("保留中のレポート名を確認してください。")

        def queue(path):
            name = path.name
            if not valid_name(name):
                raise NewsError("レポート名が無効です。")
            if name not in names:
                names.append(name)
                common.atomic_new(journal, snapshots.json_bytes(names), replace=True)

        deferred = None
        try:
            yield queue
        except batch.BatchDeferred as exc:
            deferred = exc
        finally:
            if names:
                operations.commit(names)
                journal.unlink(missing_ok=True)
            if not sync and (names or sys.exc_info()[0] is None):
                push_reports(operations)
        if deferred is not None:
            raise deferred
        if sync:
            operations.sync()
            try:
                operations.push()
            except subprocess.SubprocessError as exc:
                raise NewsError(PUSH_ERROR) from exc
