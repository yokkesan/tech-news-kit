"""Serve the existing editor on a loopback-only Python HTTP server."""

import hashlib
import hmac
import os
import re
import secrets
import subprocess
from datetime import date, datetime
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote, urlsplit

from . import batch, common, playback, report, report_git, snapshots, speech
from .common import JST, MAX_INPUT, NewsError

ASSETS = {
    "/": ("index.html", "text/html; charset=utf-8"),
    "/app.js": ("app.js", "text/javascript; charset=utf-8"),
    "/app.css": ("app.css", "text/css; charset=utf-8"),
}
EDITED = "<!-- tech-news-edited v1 -->"
DIGEST = re.compile(r"[0-9a-f]{64}")
CONFLICT = "別の操作で内容が更新されました。最新の内容を開いてから編集してください。"


class APIError(NewsError):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


def sha(value):
    return hashlib.sha256(value.encode()).hexdigest()


def report_parts(document):
    lines = document.rstrip(" \t\r\n").splitlines(keepends=True)
    start = len(lines)
    if start and report.HISTORY_LINE.fullmatch(lines[start - 1].rstrip("\r\n")):
        start -= 1
        if start and report_git.BATCH.fullmatch(lines[start - 1].rstrip("\r\n")):
            start -= 1
    if start and lines[start - 1].rstrip("\r\n") == EDITED:
        start -= 1
    if start == len(lines):
        return document, ""
    return "".join(lines[:start]).rstrip("\r\n") + "\n", "".join(lines[start:]) + "\n"


def report_response(name, document):
    return {"name": name, "markdown": report_parts(document)[0], "revision": sha(document)}


def saved_report(name):
    if not report_git.valid_name(name):
        raise APIError(404, "レポートが見つかりません。")
    try:
        return report.saved_path(name)
    except (OSError, NewsError) as exc:
        raise APIError(404, "レポートが見つかりません。") from exc


def edit_report(name, data):
    markdown = data.get("markdown")
    revision = data.get("revision")
    if not isinstance(markdown, str) or not isinstance(revision, str) or not DIGEST.fullmatch(revision):
        raise APIError(400, "Markdownまたは更新情報を確認してください。")
    report_git.markdown(markdown.encode())
    if any(line == EDITED or report.HISTORY_LINE.fullmatch(line) or report_git.BATCH.fullmatch(line)
           for line in markdown.splitlines()):
        raise APIError(400, "Markdown本文に内部の管理コメントは記入できません。")
    path = saved_report(name)
    result = None
    try:
        with report_git.report_changes(common.settings()) as queue:
            with common.locked(path.parent / ".publish.lock", nonblocking=True):
                current = common.read_text(path)
                if sha(current) != revision:
                    raise APIError(409, CONFLICT)
                footer = report_parts(current)[1].removeprefix(EDITED + "\r\n").removeprefix(EDITED + "\n")
                document = markdown.rstrip("\r\n") + "\n\n" + EDITED + "\n" + footer
                encoded = document.encode()
                report_git.markdown(encoded)
                common.atomic_new(path, encoded, replace=True)
                result = report_response(name, document)
                queue(path)
    except BlockingIOError as exc:
        raise APIError(409, CONFLICT) from exc
    except (NewsError, OSError, subprocess.SubprocessError) as exc:
        if result is None:
            raise
        result["warning"] = str(exc) if isinstance(exc, NewsError) else "Gitの保存状態を確認してください。"
    return result


def generate(data):
    day = data.get("day")
    if not valid_day(day):
        raise APIError(400, "有効な収集日を選んでください。")
    result = None
    try:
        cfg = common.settings()
        with report_git.report_changes(cfg) as queue:
            path, _, created = batch.generate(cfg, datetime.now(JST), day=day, on_saved=queue)
            result = report_response(path.name, common.read_text(path)) | {"created": created}
    except batch.BatchDeferred as exc:
        raise APIError(422, "指定日の利用可能な収集データがありません。") from exc
    except (NewsError, OSError, subprocess.SubprocessError) as exc:
        message = str(exc) if isinstance(exc, NewsError) else "レポートの保存状態を確認してください。"
        if result is None:
            raise APIError(422, message) from exc
        result["warning"] = message
    return result


def valid_day(value):
    try:
        return isinstance(value, str) and date.fromisoformat(value).isoformat() == value
    except ValueError:
        return False


def collection_status(sources):
    statuses = [item.get("status") for item in sources]
    if not statuses:
        return "未確認"
    if all(status == "failed" for status in statuses):
        return "取得失敗"
    if all(status == "ok" for status in statuses):
        return "収集済み"
    return "一部取得"


def list_collections():
    rows = {}
    for path in common.project_dir("summaries").glob("*.json"):
        if valid_day(path.stem) and not path.is_symlink() and path.is_file():
            summary = common.read_json(path)
            rows[path.stem] = {"day": path.stem, "count": summary.get("candidate_count"),
                               "status": collection_status(summary.get("sources", []))}
    try:
        cfg = common.settings()
        ref = snapshots.snapshot_commit(cfg)
        names = snapshots.git_call(["ls-tree", "-z", "--name-only", f"{ref}:data"], cfg)
        for name in names.decode(errors="surrogateescape").split("\0"):
            day = name.removesuffix(".json")
            if name.endswith(".json") and valid_day(day):
                rows.setdefault(day, {"day": day, "count": None, "status": "詳細で確認"})
    except NewsError:
        pass
    return [rows[day] for day in sorted(rows, reverse=True)]


def collection_details(day):
    if not valid_day(day):
        raise APIError(400, "収集日が無効です。")
    name = f"{day}.json"
    summary_path = common.project_dir("summaries") / name
    summary = None
    if summary_path.is_file() and not summary_path.is_symlink():
        summary = common.read_json(summary_path)
    response = {"day": day, "summary": summary}
    try:
        cfg = common.settings()
        ref = snapshots.snapshot_commit(cfg)
        location = f"{ref}:data/{name}"
        if int(snapshots.git_call(["cat-file", "-s", location], cfg)) > MAX_INPUT:
            raise NewsError("収集データが読み取り上限を超えています。")
        data = common.parse_json(snapshots.git_call(["cat-file", "blob", location], cfg).decode())
        response["collection"] = snapshots.read_snapshot(data, name, datetime.now(JST))
        response["attempt"] = data.get("last_attempt")
    except (ValueError, KeyError, TypeError) as exc:
        if summary is None:
            raise APIError(404, "収集データが見つかりません。「収集データを更新」を実行してください。") from exc
        response["message"] = "候補記事を表示するには収集データを更新してください。"
    return response


def refresh_collections():
    try:
        with common.locked(common.project_dir(".work", True) / "refresh-collection.lock", nonblocking=True):
            snapshots.snapshot_commit(common.settings(), refresh=True)
    except BlockingIOError as exc:
        raise APIError(409, "収集データを更新中です。") from exc
    return {"message": "収集データを更新しました。"}


def settings_response(document):
    cfg = common.parse_json(document)
    return {"hours": cfg["lookback_hours"], "stories": cfg["max_stories"],
            "importance": cfg["minimum_importance"], "voice": cfg["speech"]["voice"],
            "rate": cfg["speech"]["rate"], "revision": sha(document)}


def settings_document():
    directory = common.project_dir("config")
    path = directory / "settings.json"
    if path.is_symlink() or not path.is_file():
        raise APIError(500, "設定ファイルを確認してください。")
    return path, common.read_text(path)


def update_settings(data):
    hours = common.integer(data.get("hours"), 1, 720, "hours")
    stories = common.integer(data.get("stories"), 1, 50, "stories")
    rate = common.integer(data.get("rate"), 90, 360, "rate")
    importance, voice = data.get("importance"), data.get("voice")
    voice = voice.strip() if isinstance(voice, str) else ""
    if importance not in ("medium", "high") or not voice or common.clean(voice, 100) != voice:
        raise APIError(400, "掲載基準または読み上げ設定を確認してください。")
    try:
        with common.locked(common.project_dir(".work", True) / "editor-settings.lock", nonblocking=True):
            path, document = settings_document()
            if sha(document) != data.get("revision"):
                raise APIError(409, CONFLICT)
            cfg = common.parse_json(document)
            cfg.update(lookback_hours=hours, max_stories=stories, minimum_importance=importance)
            cfg.setdefault("speech", {}).update(voice=voice, rate=rate)
            encoded = snapshots.json_bytes(cfg)
            common.atomic_new(path, encoded, replace=True)
    except BlockingIOError as exc:
        raise APIError(409, CONFLICT) from exc
    return settings_response(encoded.decode())


class EditorHandler(BaseHTTPRequestHandler):
    def setup(self):
        self.request.settimeout(30)
        super().setup()

    def send_data(self, status, content, mime):
        self.send_response(status)
        self.send_header("Content-Type", mime)
        self.send_header("Content-Length", str(len(content)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "
                         "connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(content)

    def input(self, limit):
        size = self.headers.get("Content-Length", "")
        if (self.headers.get("Transfer-Encoding") or not re.fullmatch(r"[0-9]{1,9}", size)
                or not 0 < int(size) <= limit):
            raise APIError(400, "リクエストのJSON形式またはサイズを確認してください。")
        data = common.parse_json(self.rfile.read(int(size)).decode())
        if not isinstance(data, dict):
            raise APIError(400, "リクエストのJSON形式を確認してください。")
        return data

    def api(self, path, method):
        if path == "/api/reports" and method == "GET":
            return sorted((item.name for item in common.project_dir("reports").glob("*.md")
                           if report_git.valid_name(item.name) and item.is_file() and not item.is_symlink()),
                          reverse=True)
        if match := re.fullmatch(r"/api/reports/([^/]+)(/read)?", path):
            name, playback_route = match.groups()
            if playback_route and method == "POST":
                saved_report(name)
                try:
                    return {"message": speech.read_output(name, common.settings()["speech"]).strip()}
                except (NewsError, OSError) as exc:
                    raise APIError(422, str(exc)) from exc
            if not playback_route and method == "GET":
                return report_response(name, common.read_text(saved_report(name)))
            if not playback_route and method == "PUT":
                return edit_report(name, self.input(6 * MAX_INPUT + 256))
        if path == "/api/generate" and method == "POST":
            return generate(self.input(1024))
        if path == "/api/stop" and method == "POST":
            return {"message": playback.stop_message()}
        if path == "/api/collections" and method == "GET":
            return list_collections()
        if path == "/api/collections/refresh" and method == "POST":
            return refresh_collections()
        if path.startswith("/api/collections/") and method == "GET":
            return collection_details(path.removeprefix("/api/collections/"))
        if path == "/api/settings" and method == "GET":
            return settings_response(settings_document()[1])
        if path == "/api/settings" and method == "PUT":
            return update_settings(self.input(4096))
        raise APIError(404, "要求されたページが見つかりません。")

    def dispatch(self):
        status = 200
        try:
            if self.headers.get_all("Host") != [self.server.host]:
                raise APIError(403, "Invalid host")
            path = unquote(urlsplit(self.path).path)
            method = "GET" if self.command == "HEAD" else self.command
            if method == "GET" and path in ASSETS:
                content, mime = self.server.assets[path]
                self.send_data(200, content, mime)
                return
            if not path.startswith("/api/"):
                raise APIError(404, "要求されたページが見つかりません。")
            origin = self.headers.get("Origin")
            authorization = self.headers.get("Authorization", "")
            if (not hmac.compare_digest(authorization.encode("latin1"), self.server.authorization)
                    or origin not in (None, "", self.server.origin)
                    or (method != "GET" and (origin != self.server.origin
                        or self.headers.get("Content-Type") != "application/json"))):
                raise APIError(403, "起動時にターミナルに表示されたURLを開いてください。")
            try:
                report_git.execution_branch()
            except NewsError as exc:
                raise APIError(409, str(exc)) from exc
            response = self.api(path, method)
        except APIError as exc:
            status, response = exc.status, {"error": str(exc)}
        except (OSError, subprocess.SubprocessError, KeyError, TypeError):
            status, response = 500, {"error": "処理に失敗しました。"}
        except ValueError as exc:
            status, response = 400, {"error": str(exc) if isinstance(exc, NewsError) else "入力を確認してください。"}
        self.send_data(status, snapshots.json_bytes(response), "application/json; charset=utf-8")

    do_GET = do_HEAD = do_POST = do_PUT = dispatch


def serve(port):
    configured_assets = os.environ.get("TECH_NEWS_WEB_ASSETS")
    directory = Path(configured_assets) if configured_assets else common.project_dir("web") / "dist"
    bind = os.environ.get("TECH_NEWS_WEB_BIND", "127.0.0.1")
    if bind not in {"127.0.0.1", "0.0.0.0"}:
        raise NewsError("Webエディターの待ち受けアドレスが無効です。")
    assets = {}
    try:
        for route, (name, mime) in ASSETS.items():
            path = directory / name
            if directory.is_symlink() or path.is_symlink():
                raise OSError("invalid asset")
            assets[route] = (common.read_text(path).encode(), mime)
    except OSError as exc:
        raise NewsError("Webエディターをビルドしてください (npm --prefix web ci && npm --prefix web run build)。") from exc
    token = secrets.token_hex(32)
    with ThreadingHTTPServer((bind, port), EditorHandler) as server:
        server.host = f"127.0.0.1:{server.server_port}"
        server.origin = f"http://{server.host}"
        server.authorization = f"Bearer {token}".encode()
        server.assets = assets
        print(f"{server.origin}/#{token}", flush=True)
        try:
            server.serve_forever()
        except KeyboardInterrupt:
            pass
