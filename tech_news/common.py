"""Project configuration, bounded input, and safe output paths."""

import fcntl
import ipaddress
import json
import os
import re
import tempfile
import unicodedata
from contextlib import contextmanager
from datetime import date, datetime, time, timedelta, timezone
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit
from zoneinfo import ZoneInfo

ROOT = Path(os.environ.get("TECH_NEWS_PROJECT_ROOT", Path(__file__).resolve().parents[1])).resolve()
JST = ZoneInfo("Asia/Tokyo")
UTC = timezone.utc
MAX_INPUT = 8_388_608
REQUIRED_EXCLUSIONS = frozenset({"qiita.com", "zenn.dev"})
LEVELS = {"low": 1, "medium": 2, "high": 3}
CATEGORIES = {"security": "セキュリティ・脆弱性", "ai": "AI", "tech": "IT技術・トレンド"}
HOST = re.compile(r"(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}")
SOURCE_ID = re.compile(r"[a-z][a-z0-9-]{1,49}")
REPORT_NAME = re.compile(r"\d{4}-\d{2}-\d{2}_\d{6}(?:_\d{3})?\.md")


class NewsError(ValueError):
    """An error that can be shown to the caller."""


@contextmanager
def locked(path, *, nonblocking=False):
    fd = os.open(path, os.O_CREAT | os.O_WRONLY | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | (fcntl.LOCK_NB if nonblocking else 0))
        yield fd
    finally:
        os.close(fd)


def read_text(path, limit=MAX_INPUT):
    with path.open("rb") as stream:
        data = stream.read(limit + 1)
    if len(data) > limit:
        raise NewsError("入力ファイルの上限を超えました。")
    return data.decode("utf-8")


def parse_json(text):
    def object_from_pairs(pairs):
        obj = dict(pairs)
        if len(obj) != len(pairs):
            raise NewsError("JSONに重複キーがあります。")
        return obj

    return json.loads(text, object_pairs_hook=object_from_pairs)


def read_json(path):
    return parse_json(read_text(path))


def integer(value, low, high, name):
    if type(value) is not int or not low <= value <= high:
        raise NewsError(f"{name} は {low}～{high} の整数を指定してください。")
    return value


def settings():
    cfg = read_json(ROOT / "config/settings.json")
    try:
        if cfg["timezone"] != JST.key or cfg["minimum_importance"] not in {"medium", "high"}:
            raise NewsError("timezone は Asia/Tokyo、minimum_importance は medium または high を指定してください。")
        integer(cfg["lookback_hours"], 1, 720, "lookback_hours")
        integer(cfg["max_stories"], 1, 50, "max_stories")
        requests = cfg["requests"]
        integer(requests["timeout_seconds"], 1, 30, "timeout_seconds")
        integer(requests["max_bytes"], 1024, 20_971_520, "max_bytes")
        integer(requests["workers"], 1, 12, "workers")
        speech = cfg["speech"]
        integer(speech["rate"], 90, 360, "speech.rate")
        if not isinstance(speech["voice"], str) or not 1 <= len(speech["voice"]) <= 100:
            raise NewsError("speech.voice を確認してください。")
        domains = cfg["excluded_domains"]
        if not isinstance(domains, list) or any(not isinstance(d, str) or not HOST.fullmatch(d) for d in domains):
            raise NewsError("excluded_domains に小文字のドメインを指定してください。")
        cfg["excluded_domains"] = frozenset(domains) | REQUIRED_EXCLUSIONS
    except (KeyError, TypeError) as exc:
        raise NewsError("settings.json の設定項目を確認してください。") from exc
    return cfg


def url(value, excluded=REQUIRED_EXCLUSIONS, allowed=None):
    if not isinstance(value, str) or not 1 <= len(value) <= 2048:
        raise NewsError("URLの形式が無効です。")
    if any(ord(char) < 33 or ord(char) == 127 or char in '\\<>"`' for char in value):
        raise NewsError("URLに無効な文字があります。")
    try:
        parsed = urlsplit(value)
        host = (parsed.hostname or "").lower()
        port = parsed.port
    except ValueError as exc:
        raise NewsError("URLの形式が無効です。") from exc
    if (parsed.scheme != "https" or not HOST.fullmatch(host) or port not in (None, 443)
            or parsed.username is not None or parsed.password is not None):
        raise NewsError("公開HTTPS URLを指定してください。")
    if any(host == domain or host.endswith("." + domain) for domain in excluded):
        raise NewsError("除外ドメインです。")
    if allowed is not None and host not in allowed:
        raise NewsError("取得先ホストは許可リスト外です。")
    return urlunsplit(("https", host, parsed.path or "/", parsed.query, ""))


def public_address(value):
    address = ipaddress.ip_address(value)
    mapped = getattr(address, "ipv4_mapped", None)
    address = mapped or address
    return address.is_global and not address.is_multicast and not address.is_reserved


def clean(value, limit=800):
    if not isinstance(value, str):
        raise NewsError("文字列が必要です。")
    visible = "".join(char for char in value if not unicodedata.category(char).startswith("C")
                      or char in "\r\n\t")
    return " ".join(visible.split())[:limit].strip()


def timestamp(value):
    if not isinstance(value, str):
        raise NewsError("日時をISO 8601形式で指定してください。")
    if re.fullmatch(r"\d{4}-\d{2}-\d{2}", value):
        return date.fromisoformat(value)
    if "T" not in value:
        raise NewsError("時刻付き日時には T とタイムゾーンが必要です。")
    parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    if parsed.tzinfo is None:
        raise NewsError("時刻付き日時にはタイムゾーンが必要です。")
    return parsed.astimezone(JST)


def time_bounds(moment, day_timezone=None):
    if isinstance(moment, datetime):
        return moment, moment
    zones = [day_timezone] if day_timezone else [timezone(timedelta(hours=14)), timezone(timedelta(hours=-12))]
    earliest = datetime.combine(moment, time.min, zones[0])
    latest = datetime.combine(moment + timedelta(days=1), time.min, zones[-1])
    return earliest, latest


def window_state(moment, start, end, day_timezone=None):
    if isinstance(moment, datetime):
        return "inside" if start <= moment <= end else "outside"
    earliest, latest = time_bounds(moment, day_timezone)
    if latest <= start or earliest > end:
        return "outside"
    return "inside" if earliest >= start and latest <= end else "boundary"


def project_dir(name, create=False):
    path = ROOT / name
    if path.is_symlink():
        raise NewsError(f"{name} にシンボリックリンクを使用できません。")
    if create:
        path.mkdir(exist_ok=True)
    return path


def direct_file(directory, name, pattern):
    if not isinstance(name, str) or not pattern.fullmatch(name):
        raise NewsError("ファイル名の形式が無効です。")
    path = directory / name
    if path.is_symlink() or not path.is_file():
        raise NewsError(f"対象ファイルが見つかりません ({name})。")
    return path


def atomic_new(path, data, *, replace=False):
    """Publish a complete file, replacing existing data only on explicit request."""
    with tempfile.NamedTemporaryFile(dir=path.parent, prefix=".pending-", delete=False) as stream:
        temporary = Path(stream.name)
        try:
            stream.write(data)
            stream.close()
            if replace:
                os.replace(temporary, path)
            else:
                os.link(temporary, path)
        finally:
            temporary.unlink(missing_ok=True)
