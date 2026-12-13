"""Public daily data, validated workflow handoff, and read-only Git retrieval."""

import fcntl
import hashlib
import json
import os
import re
import subprocess
import sys
from contextlib import contextmanager
from datetime import date, datetime, time, timedelta
from urllib.parse import parse_qsl, unquote, urlencode, urlsplit, urlunsplit

from . import collect, common
from .common import JST, MAX_INPUT, NewsError, atomic_new, integer, read_json, timestamp, url, window_state

DAY_FILE = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}\.json")
ARCHIVE_VERSION = 2
DIGEST = re.compile(r"[a-f0-9]{64}")
BRANCH = re.compile(r"(?:[A-Za-z0-9][A-Za-z0-9_-]*/)*[A-Za-z0-9][A-Za-z0-9_-]{0,79}")
REFERENCE = re.compile(r"(?:CVE-\d{4}-\d{4,12}|GHSA-[23456789cfghjmpqrvwx]{4}(?:-[23456789cfghjmpqrvwx]{4}){2})", re.I)
SENSITIVE_PATH = re.compile(
    r"%|@|\?|#|\\|[\x00-\x20\x7f]|(?:^|[/._-])(?:token|tokens|secret|secrets|login|oauth|password|"
    r"private|preview|draft|invite|unlisted|share|shared)(?=[/._-]|$)"
    r"|(?:github_pat_|gh[pousr]_|sk-(?:proj-)?)[a-z0-9_-]{12,}"
    r"|\b[0-9a-f]{24,}\b|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|[a-z0-9_-]{100,}",
    re.I,
)
STATUS = {"ok", "partial", "fallback", "failed"}
DATE_KINDS = {"published", "updated_or_listed", "updated", "kev_added", "nvd_published", "listed"}
SEVERITY_SCORES = {"low": 2, "medium": 5, "moderate": 5, "high": 8, "critical": 9}
RETRY_INTERVALS = {"delay": "delay_retry_minutes", "auth": "auth_retry_minutes", "limit": "limit_retry_minutes"}


class GitDataError(NewsError):
    """The data branch could not be read from Git."""


def automation(cfg):
    value = cfg.get("automation")
    if not isinstance(value, dict):
        raise NewsError("settings.json の automation を確認してください。")
    branch, remote = value.get("data_branch"), value.get("git_remote")
    if (not isinstance(branch, str) or not BRANCH.fullmatch(branch) or len(branch) > 120
            or not isinstance(remote, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,49}", remote)):
        raise NewsError("automation.data_branch または git_remote の形式が無効です。")
    if value.get("max_data_age_hours") is not None:
        integer(value["max_data_age_hours"], 1, 720, "max_data_age_hours")
    integer(value.get("candidate_limit"), 1, 250, "candidate_limit")
    integer(value.get("git_timeout_seconds"), 5, 300, "git_timeout_seconds")
    integer(value.get("codex_timeout_seconds"), 60, 3600, "codex_timeout_seconds")
    integer(value.get("max_batches_per_run"), 1, 20, "max_batches_per_run")
    for key in RETRY_INTERVALS.values():
        integer(value.get(key), 1, 1440, key)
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
    return (json.dumps(value, sort_keys=True, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode()


def public_url(value, cfg, source):
    parsed = urlsplit(url(value, cfg["excluded_domains"], source.get("archive_hosts", [])))
    path = parsed.path.rstrip("/") or "/"
    # This public advisory namespace also publishes the legacy encoded '#' form.
    if source["id"] == "jvn":
        path = re.sub(r"(?<=JVN)%23|(?<=JVNVU)%23", "", path, flags=re.I)
    if SENSITIVE_PATH.search(unquote(unquote(path))) or not re.fullmatch(source.get("archive_path", "(?!)"), path):
        raise NewsError("既知の公開記事URLに一致しません。")
    base = urlunsplit(("https", parsed.netloc, path, "", ""))
    rule = source.get("archive_query")
    if rule and base == rule["url"]:
        values = {item for key, item in parse_qsl(parsed.query, max_num_fields=64)
                  if key == rule["key"] and re.fullmatch(rule["value_pattern"], item)}
        if len(values) != 1:
            raise NewsError("公開識別子を確認できません。")
        return f"{base}?{urlencode({rule['key']: values.pop()})}"
    return base


def iso_date(value):
    return timestamp(value).isoformat() if value is not None else None


def priority(item):
    """Rank structured evidence without inspecting titles or URL text."""
    observed = item.get("source_datetime")
    moment = timestamp(observed) if observed else None
    if type(moment) is date:
        moment = datetime.combine(moment, time.min, JST)
    score = item.get("cvss", SEVERITY_SCORES.get(item.get("severity"), 0))
    return (item.get("exploited", False), score, bool(item.get("reference")),
            moment.timestamp() if moment else float("-inf"))


def public_candidate(candidate, source, cfg, seen_at):
    reference = candidate.get("reference")
    address = None
    for target in (candidate.get("url"), reference):
        try:
            address = public_url(target, cfg, source)
            break
        except ValueError:
            continue
    if not address:
        return None
    observed = iso_date(candidate.get("source_datetime"))
    if seen_at and observed:
        item_date, fetched_at = timestamp(observed), timestamp(seen_at)
        if isinstance(item_date, datetime) and item_date > fetched_at:
            return None
    date_kind = candidate.get("date_kind")
    if not observed and (pattern := source.get("archive_date_pattern")):
        if match := re.search(pattern, urlsplit(address).path):
            observed, date_kind = iso_date(match[1]), "listed"
    safe = {"url": address, "source_datetime": observed,
            "date_kind": date_kind if isinstance(date_kind, str) and date_kind in DATE_KINDS else None,
            "reference": reference.upper() if isinstance(reference, str) and REFERENCE.fullmatch(reference) else None}
    if at := seen_at or candidate.get("seen_at"):
        safe["seen_at"] = iso_date(at)
    if source["category"] == "security":
        severity = candidate.get("severity")
        if isinstance(severity, str) and severity.lower() in SEVERITY_SCORES:
            safe["severity"] = severity.lower()
        cvss = candidate.get("cvss")
        if type(cvss) in (int, float) and 0 <= cvss <= 10:
            safe["cvss"] = cvss
        if source["method"] in {"kev", "nvd"} and candidate.get("exploited") is True:
            safe["exploited"] = True
    return safe


def normalize_sources(result, entries, cfg, *, seen_at=None):
    by_id = {item["id"]: item for item in result}
    if len(by_id) != len(result):
        raise NewsError("収集結果の情報源IDが重複しています。")
    used_urls = set()
    sources = []
    for entry in entries:
        item = by_id.get(entry["id"])
        if item is None or not entry["enabled"]:
            continue
        status, raw_candidates = item.get("status"), item.get("candidates")
        if status not in STATUS or not isinstance(raw_candidates, list) or len(raw_candidates) > entry["limit"]:
            raise NewsError("収集結果の形式または候補件数が無効です。")
        candidates = []
        for candidate in raw_candidates:
            if not isinstance(candidate, dict) or status == "failed":
                continue
            try:
                safe = public_candidate(candidate, entry, cfg, seen_at)
            except (ValueError, OverflowError):
                continue
            if safe and safe["url"] not in used_urls:
                used_urls.add(safe["url"])
                candidates.append(safe)
        sources.append({
            "id": entry["id"], "name": entry["name"], "category": entry["category"], "web_url": entry["web_url"],
            "status": status, "candidates": candidates,
        })
    return sources


def identity(day, sources, version=ARCHIVE_VERSION):
    key = []
    for source in sorted(sources, key=lambda item: item["id"]):
        items = sorted(source["candidates"], key=lambda item: item["url"])
        if version == 1:
            key.append((source["id"], source["status"], items))
        else:
            evidence = [{k: v for k, v in item.items() if k != "seen_at"} for item in items]
            key.append((source["id"], evidence))
    return hashlib.sha256(json_bytes([day, key])).hexdigest()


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


def collect_attempt(cfg, now):
    entries = collect.sources(cfg)
    if not any(entry["enabled"] for entry in entries):
        raise NewsError("有効な情報源がありません。")
    now = now.astimezone(JST)
    result = collect.collect(entries, cfg, now, cfg["lookback_hours"])
    safe = normalize_sources(result["sources"], entries, cfg, seen_at=now.isoformat())
    day = now.date().isoformat()
    return {
        "version": ARCHIVE_VERSION, "date": day, "snapshot_id": identity(day, safe),
        "collection": {"window_start": result["window_start"], "window_end": result["window_end"], "sources": safe},
        "last_attempt": {
            "at": now.isoformat(),
            "sources": [
                {"id": item["id"], "status": item["status"], "received": len(item["candidates"]),
                 "reason": error_kind(item["detail"], item["status"])}
                for item in result["sources"]
            ],
        },
    }


def period(collection):
    start, end = timestamp(collection["window_start"]), timestamp(collection["window_end"])
    if (not isinstance(start, datetime) or not isinstance(end, datetime)
            or not timedelta(0) < end - start <= timedelta(hours=720)):
        raise NewsError("日次データの対象期間が無効です。")
    return start, end


def merge_day(old, current, entries, cfg):
    start, end = period(current)
    _, old_end = period(old)
    prior = {item["id"]: item for item in normalize_sources(old["sources"], entries, cfg)}
    limits = {entry["id"]: entry["limit"] for entry in entries}
    merged = []
    for source in current["sources"]:
        if source["status"] in {"failed", "partial"} and (previous := prior.get(source["id"])):
            candidates = {item["url"]: item for item in source["candidates"]}
            for item in previous["candidates"]:
                observed = item.get("source_datetime") or item.get("seen_at") or old_end.isoformat()
                if window_state(timestamp(observed), start, end) != "outside":
                    candidates.setdefault(item["url"], item | {"seen_at": item.get("seen_at") or old_end.isoformat()})
            if len(candidates) > len(source["candidates"]):
                selected = sorted(candidates.values(), key=priority, reverse=True)[:limits[source["id"]]]
                source = source | {"status": "partial", "candidates": selected}
        merged.append(source)
    return current | {"sources": normalize_sources(merged, entries, cfg)}


def store_daily(directory, attempt, cfg, *, summary_dir=None):
    if summary_dir is not None and summary_dir.resolve() == directory.resolve():
        raise NewsError("日次データとサマリーには別々の保存先を指定してください。")
    directory.mkdir(parents=True, exist_ok=True)
    if directory.is_symlink():
        raise NewsError("データ保存先にシンボリックリンクを使用できません。")
    target = directory / (attempt["date"] + ".json")
    current = attempt["collection"]
    healthy = any(item["status"] != "failed" for item in current["sources"])
    with locked(directory / ".collect.lock"):
        if target.is_symlink():
            raise NewsError("日次ファイルにシンボリックリンクを使用できません。")
        if target.exists():
            previous = read_json(target)
            try:
                at = timestamp(attempt["last_attempt"]["at"])
                old_at = timestamp(previous["last_attempt"]["at"])
                if not isinstance(old_at, datetime) or old_at > at:
                    raise NewsError("新しい収集結果が既に保存されています。")
                old = read_snapshot(previous, target.name, at)
                if healthy:
                    merged = merge_day(old, current, collect.sources(cfg), cfg)
                    attempt = attempt | {"collection": merged,
                                         "snapshot_id": identity(attempt["date"], merged["sources"])}
                else:
                    # A total outage updates the receipt and keeps the previous window and evidence.
                    attempt = attempt | {"collection": old, "snapshot_id": previous["snapshot_id"],
                                         "version": previous["version"]}
            except (KeyError, TypeError) as exc:
                raise NewsError("既存の日次データの形式が無効です。") from exc
        data = json_bytes(attempt)
        if len(data) > MAX_INPUT:
            raise NewsError("日次データが保存上限を超えました。")
        atomic_new(target, data, replace=True)
        if summary_dir is not None:
            store_summary(summary_dir, target.name, attempt)
    return target, healthy


def store_summary(directory, filename, snapshot):
    directory.mkdir(parents=True, exist_ok=True)
    target = directory / filename
    if directory.is_symlink() or target.is_symlink():
        raise NewsError("サマリー保存先にシンボリックリンクを使用できません。")

    saved = {item["id"]: len(item["candidates"]) for item in snapshot["collection"]["sources"]}
    last_attempt = snapshot["last_attempt"]
    summary = {
        "snapshot_id": snapshot["snapshot_id"],
        "candidate_count": sum(saved.values()),
        "sources": [item | {"saved": saved.get(item["id"], 0)} for item in last_attempt["sources"]],
    }
    for item in summary["sources"]:
        print(f"{item['id']}\t{item['status']}\treceived={item['received']}\tsaved={item['saved']}"
              f"\treason={item['reason'] or '-'}", file=sys.stderr)
    if target.exists():
        previous = read_json(target)
        if not isinstance(previous, dict):
            raise NewsError("既存の収集サマリーの形式が無効です。")
        if {key: value for key, value in previous.items() if key != "collected_at"} == summary:
            return
    atomic_new(target, json_bytes(summary | {"collected_at": last_attempt["at"]}), replace=True)


def write_daily(directory, cfg, now):
    return store_daily(directory, collect_attempt(cfg, now), cfg)


def read_handoff(directory, cfg, now):
    if not directory.is_dir() or directory.is_symlink():
        raise NewsError("受け渡しディレクトリが無効です。")
    paths = list(directory.iterdir())
    if (len(paths) != 1 or not DAY_FILE.fullmatch(paths[0].name)
            or paths[0].is_symlink() or not paths[0].is_file()):
        raise NewsError("日次JSONが1ファイルだけ必要です。")
    path = paths[0]
    attempt = read_json(path)
    try:
        collection = read_snapshot(attempt, path.name, now)
        _, end = period(collection)
        if (attempt["version"] != ARCHIVE_VERSION or now - end > timedelta(hours=24)
                or set(attempt) != {"version", "date", "snapshot_id", "collection", "last_attempt"}):
            raise NewsError("受け渡しデータの形式または鮮度が無効です。")
        entries = [item for item in collect.sources(cfg) if item["enabled"]]
        rows = collection["sources"]
        normalized = normalize_sources(rows, entries, cfg, seen_at=end.isoformat())
        if (json_bytes(rows) != json_bytes(normalized) or [row["id"] for row in rows] != [item["id"] for item in entries]
                or set(collection) != {"window_start", "window_end", "sources"}):
            raise NewsError("受け渡しデータに未許可の候補またはフィールドがあります。")
        last = attempt["last_attempt"]
        if (set(last) != {"at", "sources"} or last["at"] != end.isoformat()
                or len(last["sources"]) != len(entries)):
            raise NewsError("取得結果の形式が無効です。")
        for receipt, row, source in zip(last["sources"], rows, entries):
            if (set(receipt) != {"id", "status", "received", "reason"}
                    or receipt["id"] != row["id"] or receipt["status"] != row["status"]):
                raise NewsError("取得結果と収集データが一致しません。")
            minimum = len(row["candidates"])
            received = integer(receipt["received"], minimum, source["limit"], "received")
            if ((row["status"] == "failed" and received != 0)
                    or not valid_reason(receipt["reason"], row["status"])):
                raise NewsError("取得結果の件数または理由コードが無効です。")
    except (AttributeError, KeyError, TypeError) as exc:
        raise NewsError("受け渡しデータの形式が無効です。") from exc
    return attempt


def valid_reason(reason, status):
    if status == "ok":
        return reason is None
    return isinstance(reason, str) and bool(re.fullmatch(r"dns|timeout|http_[345]\d{2}|fetch_failed|partial|alternate", reason))


def git_call(args, cfg):
    env = os.environ | {"GIT_TERMINAL_PROMPT": "0", "GIT_SSH_COMMAND": "ssh -o BatchMode=yes"}
    try:
        result = subprocess.run(["git", *args], cwd=common.ROOT, env=env, capture_output=True,
                                timeout=automation(cfg)["git_timeout_seconds"], check=False)
    except subprocess.TimeoutExpired as exc:
        raise GitDataError("Gitによる収集データ取得がタイムアウトしました。") from exc
    if result.returncode:
        raise GitDataError("収集データ用ブランチをGitで読み取れません。リモート、ブランチ、SSH認証を確認してください。")
    return result.stdout


def available_from_git(cfg, now):
    """Yield eligible snapshots oldest first, without checking out remote contents."""
    config = automation(cfg)
    branch, remote = config["data_branch"], config["git_remote"]
    ref = f"refs/tech-news-kit/{remote}/{branch}"
    git_call(["fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
              remote, f"refs/heads/{branch}:{ref}"], cfg)
    commit = git_call(["rev-parse", "--verify", f"{ref}^{{commit}}"], cfg).decode().strip()
    if not re.fullmatch(r"[a-f0-9]{40,64}", commit):
        raise NewsError("収集ブランチのコミットを確認できません。")
    names = git_call(["ls-tree", "-z", "--name-only", f"{commit}:data"], cfg).decode(errors="surrogateescape").split("\x00")
    today = now.astimezone(JST).date().isoformat()
    entries = collect.sources(cfg)
    age = config.get("max_data_age_hours")
    for name in sorted(name for name in names if DAY_FILE.fullmatch(name) and name[:10] <= today):
        if age is not None and name[:10] < (now - timedelta(hours=age)).astimezone(JST).date().isoformat():
            continue
        location = f"{commit}:data/{name}"
        if int(git_call(["cat-file", "-s", location], cfg)) > MAX_INPUT:
            print(f"{name} は読み取り上限を超えたため保留します。", file=sys.stderr)
            continue
        try:
            snapshot = common.parse_json(git_call(["cat-file", "blob", location], cfg).decode())
            collection = read_snapshot(snapshot, name, now)
            _, end = period(collection)
            if age is not None and now - end > timedelta(hours=age):
                continue
            safe = normalize_sources(collection["sources"], entries, cfg)
            if any(item["status"] != "failed" for item in safe):
                yield snapshot["snapshot_id"], collection | {"sources": safe}
        except GitDataError:
            raise
        except (AttributeError, KeyError, TypeError, ValueError):
            print(f"{name} はデータ形式または対象期間を確認できないため保留します。", file=sys.stderr)


def read_snapshot(snapshot, name, now):
    if (not isinstance(snapshot, dict) or type(snapshot.get("version")) is not int
            or snapshot["version"] not in {1, ARCHIVE_VERSION} or snapshot.get("date") != name[:10]):
        raise NewsError("日次データの版またはファイル名が無効です。")
    day = date.fromisoformat(snapshot["date"])
    collection = snapshot["collection"]
    _, end = period(collection)
    if end.date() != day or end > now:
        raise NewsError("日次データの対象期間が無効です。")
    raw = collection["sources"]
    token = snapshot["snapshot_id"]
    if (not isinstance(raw, list) or len(raw) > 200 or not isinstance(token, str)
            or not DIGEST.fullmatch(token) or identity(day.isoformat(), raw, snapshot["version"]) != token):
        raise NewsError("日次データの内容と識別子が一致しません。")
    return collection
