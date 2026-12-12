"""Make small, date-indexed snapshots for the repository's data branch."""

import fcntl
import hashlib
import json
import os
import re
import subprocess
from contextlib import contextmanager
from datetime import date, datetime, timedelta
from urllib.parse import parse_qsl, unquote, urlencode, urlsplit, urlunsplit

from . import collect, common
from .common import JST, MAX_INPUT, NewsError, atomic_new, integer, read_json, timestamp, url

DAY_FILE = re.compile(r"\d{4}-\d{2}-\d{2}\.json")
DIGEST = re.compile(r"[a-f0-9]{64}")
BRANCH = re.compile(r"(?:[A-Za-z0-9][A-Za-z0-9_-]*/)*[A-Za-z0-9][A-Za-z0-9_-]{0,79}")
REFERENCE = re.compile(r"(?:CVE-\d{4}-\d{4,}|GHSA-[a-z0-9]{4}(?:-[a-z0-9]{4}){2})", re.I)
SENSITIVE_PATH = re.compile(
    r"@|\?|#|\\|[\x00-\x20\x7f]|(?:^|[/.])(?:token|tokens|secret|secrets|login|reset-password|oauth)(?:[/.]|$)"
    r"|(?:github_pat_|gh[pousr]_|sk-(?:proj-)?)[a-z0-9_-]{12,}|[a-z0-9_-]{100,}",
    re.I,
)
STATUS = {"ok", "partial", "fallback", "failed"}
DATE_KINDS = {"published", "updated_or_listed", "updated", "kev_added", "nvd_published", "listed"}


def automation(cfg):
    value = cfg.get("automation")
    if not isinstance(value, dict):
        raise NewsError("settings.json の automation を確認してください。")
    branch = value.get("data_branch")
    remote = value.get("git_remote")
    if (not isinstance(branch, str) or not BRANCH.fullmatch(branch) or len(branch) > 120
            or not isinstance(remote, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,49}", remote)):
        raise NewsError("automation.data_branch または git_remote の形式が無効です。")
    integer(value.get("max_data_age_hours"), 1, 720, "max_data_age_hours")
    integer(value.get("candidate_limit"), 1, 250, "candidate_limit")
    integer(value.get("git_timeout_seconds"), 5, 300, "git_timeout_seconds")
    integer(value.get("codex_timeout_seconds"), 60, 3600, "codex_timeout_seconds")
    if value.get("codex_auth_store") not in (None, "file", "keyring", "auto"):
        raise NewsError("codex_auth_store は file、keyring、auto のいずれかを指定してください。")
    return value


@contextmanager
def locked(path, *, nonblocking=False):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | (fcntl.LOCK_NB if nonblocking else 0))
        yield
    finally:
        os.close(fd)


def json_bytes(value):
    return (json.dumps(value, sort_keys=True, ensure_ascii=False, indent=2) + "\n").encode()


def public_url(value, cfg, rule=None):
    checked = url(value, cfg["excluded_domains"])
    parsed = urlsplit(checked)
    if SENSITIVE_PATH.search(unquote(unquote(parsed.path))):
        raise NewsError("共有に適さないURLです。")
    base = urlunsplit(("https", parsed.netloc, parsed.path.rstrip("/") or "/", "", ""))
    if rule and base == rule["url"]:
        query = {(key, item) for key, item in parse_qsl(parsed.query, max_num_fields=64)
                 if key == rule["key"] and re.fullmatch(rule["value_pattern"], item)}
        if query:
            return f"{base}?{urlencode(sorted(query))}"
    return base


def moment_text(value):
    return timestamp(value).isoformat() if value is not None else None


def normalize_sources(result, entries, cfg):
    """Drop article titles, arbitrary fields, raw errors, and duplicate URLs before publishing."""
    by_id = {item["id"]: item for item in result}
    if len(by_id) != len(result):
        raise NewsError("収集結果の情報源IDが重複しています。")
    used_urls = set()
    sources = []
    for entry in entries:
        item = by_id.get(entry["id"])
        if item is None or not entry["enabled"]:
            continue
        status = item.get("status")
        raw_candidates = item.get("candidates")
        if status not in STATUS or not isinstance(raw_candidates, list):
            raise NewsError("収集結果の形式が無効です。")
        hosts = set(entry["allowed_hosts"]) | {urlsplit(entry["web_url"]).hostname}
        query_rule = entry.get("archive_query")
        candidates = []
        for candidate in raw_candidates[:entry["limit"]]:
            if not isinstance(candidate, dict) or status == "failed":
                continue
            reference = candidate.get("reference")
            try:
                address = public_url(candidate.get("url"), cfg, query_rule)
                if urlsplit(address).hostname not in hosts:
                    address = public_url(reference, cfg, query_rule)
                if urlsplit(address).hostname not in hosts:
                    continue
                observed = moment_text(candidate.get("source_datetime"))
            except (ValueError, OverflowError):
                continue
            if address in used_urls:
                continue
            used_urls.add(address)
            date_kind = candidate.get("date_kind")
            candidates.append({
                "url": address, "source_datetime": observed,
                "date_kind": date_kind if isinstance(date_kind, str) and date_kind in DATE_KINDS else None,
                "reference": reference.upper() if isinstance(reference, str) and REFERENCE.fullmatch(reference) else None,
            })
        sources.append({
            "id": entry["id"], "name": entry["name"], "category": entry["category"],
            "web_url": entry["web_url"], "status": status, "candidates": candidates,
        })
    return sources


def identity(day, sources):
    # Same-day reruns with the same candidate metadata get the same identity regardless of attempt time.
    key = [
        (source["id"], source["status"], sorted(source["candidates"], key=lambda item: item["url"]))
        for source in sorted(sources, key=lambda item: item["id"])
    ]
    return hashlib.sha256(json_bytes([day, key])).hexdigest()


def attempt_summary(raw, at):
    return {
        "at": at.isoformat(),
        "sources": [
            {"id": item["id"], "status": item["status"], "received": len(item["candidates"]),
             "reason": error_kind(item["detail"], item["status"])}
            for item in raw
        ],
    }


def error_kind(message, status):
    if status == "ok":
        return None
    if "名前解決" in message:
        return "dns"
    if (match := re.search(r"HTTP ([345]\d\d)", message)) is not None:
        return "http_" + match[1]
    if "タイムアウト" in message:
        return "timeout"
    return {"failed": "fetch_failed", "partial": "partial", "fallback": "alternate"}[status]


def write_daily(directory, cfg, now):
    directory.mkdir(parents=True, exist_ok=True)
    if directory.is_symlink():
        raise NewsError("データ保存先にシンボリックリンクを使用できません。")
    entries = collect.sources(cfg)
    if not any(entry["enabled"] for entry in entries):
        raise NewsError("有効な情報源がありません。")
    now = now.astimezone(JST)
    result = collect.collect(entries, cfg, now, cfg["lookback_hours"])
    safe = normalize_sources(result["sources"], entries, cfg)
    day = now.date().isoformat()
    snapshot_id = identity(day, safe)
    healthy = any(item["status"] != "failed" for item in safe)
    snapshot = {
        "version": 1, "date": day, "snapshot_id": snapshot_id,
        "collection": {"window_start": result["window_start"], "window_end": result["window_end"], "sources": safe},
        "last_attempt": attempt_summary(result["sources"], now),
    }
    target = directory / (day + ".json")
    with locked(directory / ".collect.lock"):
        if target.is_symlink():
            raise NewsError("日次ファイルにシンボリックリンクを使用できません。")
        if target.exists():
            previous = read_json(target)
            try:
                old_at = timestamp(previous["last_attempt"]["at"])
                old_snapshot = previous["collection"]
                old_id = previous["snapshot_id"]
                old_healthy = any(item["status"] != "failed" for item in old_snapshot["sources"])
            except (KeyError, TypeError, ValueError) as exc:
                raise NewsError("既存の日次データの形式が無効です。ファイルを確認してください。") from exc
            if isinstance(old_at, datetime) and old_at > now:
                raise NewsError("新しい収集結果が既に保存されています。")
            if old_id == snapshot_id or (not healthy and old_healthy):
                snapshot.update(collection=old_snapshot, snapshot_id=old_id)
        data = json_bytes(snapshot)
        if len(data) > MAX_INPUT:
            raise NewsError("日次データが保存上限を超えました。")
        atomic_new(target, data, replace=True)
    return target, healthy


def git_call(args, cfg):
    env = os.environ | {"GIT_TERMINAL_PROMPT": "0", "GIT_SSH_COMMAND": "ssh -o BatchMode=yes"}
    try:
        result = subprocess.run(
            ["git", *args], cwd=common.ROOT, env=env, capture_output=True,
            timeout=automation(cfg)["git_timeout_seconds"], check=False,
        )
    except subprocess.TimeoutExpired as exc:
        raise NewsError("Gitによる収集データ取得がタイムアウトしました。") from exc
    if result.returncode:
        raise NewsError("収集データ用ブランチをGitで読み取れません。リモート、ブランチ、SSH認証を確認してください。")
    return result.stdout


def newest_from_git(cfg, now):
    """Fetch the dedicated data ref and read a blob without checking out remote files."""
    config = automation(cfg)
    branch, remote = config["data_branch"], config["git_remote"]
    ref = f"refs/tech-news-kit/{remote}/{branch}"
    git_call(["fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
              remote, f"refs/heads/{branch}:{ref}"], cfg)
    commit = git_call(["rev-parse", "--verify", f"{ref}^{{commit}}"], cfg).decode().strip()
    if not re.fullmatch(r"[a-f0-9]{40,64}", commit):
        raise NewsError("収集ブランチのコミットを確認できません。")
    names = git_call(["ls-tree", "--name-only", f"{commit}:data"], cfg).decode().splitlines()
    today = now.astimezone(JST).date().isoformat()
    for name in sorted((name for name in names if DAY_FILE.fullmatch(name) and name[:10] <= today), reverse=True):
        location = f"{commit}:data/{name}"
        size = git_call(["cat-file", "-s", location], cfg)
        if int(size) > MAX_INPUT:
            raise NewsError("日次データが読み取り上限を超えました。")
        snapshot = common.parse_json(git_call(["cat-file", "blob", location], cfg).decode())
        valid = validate_snapshot(snapshot, name, cfg, now)
        if valid:
            return valid
    raise NewsError("対象期間に取得成功を含む収集データがありません。")


def validate_snapshot(snapshot, name, cfg, now):
    if not isinstance(snapshot, dict) or snapshot.get("version") != 1 or snapshot.get("date") != name[:10]:
        raise NewsError("日次データの版またはファイル名が無効です。")
    day = date.fromisoformat(snapshot["date"])
    try:
        collection = snapshot["collection"]
        start = timestamp(collection["window_start"])
        end = timestamp(collection["window_end"])
        if (not isinstance(start, datetime) or not isinstance(end, datetime) or end.date() != day
                or end > now or not timedelta(0) < end - start <= timedelta(hours=720)):
            raise NewsError("日次データの対象期間が無効です。")
        if now - end > timedelta(hours=automation(cfg)["max_data_age_hours"]):
            return None
        raw = collection["sources"]
        if not isinstance(raw, list) or len(raw) > 200:
            raise NewsError("日次データの情報源の形式が無効です。")
        token = snapshot["snapshot_id"]
        if not isinstance(token, str) or not DIGEST.fullmatch(token) or identity(day.isoformat(), raw) != token:
            raise NewsError("日次データの内容と識別子が一致しません。")
        safe = normalize_sources(raw, collect.sources(cfg), cfg)
        if not any(item["status"] != "failed" for item in safe):
            return None
        return token, {"window_start": start.isoformat(), "window_end": end.isoformat(), "sources": safe}
    except (AttributeError, KeyError, TypeError, OverflowError) as exc:
        raise NewsError("日次データの形式が無効です。") from exc
