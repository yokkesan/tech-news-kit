"""Bounded read-only collection for public API, XML and HTML sources."""

import http.client
import json
import re
import socket
import ssl
from concurrent.futures import ThreadPoolExecutor
from datetime import date, datetime, timedelta
from email.utils import parsedate_to_datetime
from html.parser import HTMLParser
from itertools import zip_longest
from time import monotonic
from urllib.parse import urlencode, urljoin, urlsplit, urlunsplit
from xml.etree import ElementTree

from .common import (
    CATEGORIES, HOST, ROOT, SOURCE_ID, UTC, NewsError, clean, integer,
    public_address, read_json, timestamp, url, window_state,
)

METHODS = frozenset({"feed", "html", "hn", "kev", "nvd", "ghsa"})
REDIRECTS = frozenset({301, 302, 303, 307, 308})
ACCEPT = {
    "json": "application/json",
    "xml": "application/rss+xml, application/atom+xml, application/xml, text/xml",
    "html": "text/html, application/xhtml+xml",
}


class PinnedHTTPS(http.client.HTTPSConnection):
    def __init__(self, host, address, timeout):
        super().__init__(host, timeout=timeout, context=ssl.create_default_context())
        self.address = address

    def connect(self):
        raw = socket.create_connection((self.address, self.port), self.timeout)
        try:
            self.sock = self._context.wrap_socket(raw, server_hostname=self.host)
        except OSError:
            raw.close()
            raise


class Fetcher:
    def __init__(self, cfg, hosts):
        self.cfg = cfg
        self.hosts = hosts

    def get(self, target, kind):
        timeout = self.cfg["requests"]["timeout_seconds"]
        byte_limit = self.cfg["requests"]["max_bytes"]
        for _ in range(4):
            target = url(target, self.cfg["excluded_domains"], self.hosts)
            parsed = urlsplit(target)
            host = parsed.hostname
            try:
                answers = socket.getaddrinfo(host, 443, type=socket.SOCK_STREAM)
            except socket.gaierror as exc:
                raise NewsError(f"{host} の名前解決に失敗しました。") from exc
            addresses = list(dict.fromkeys(answer[4][0] for answer in answers))
            if not addresses or any(not public_address(address) for address in addresses):
                raise NewsError("公開IPアドレスに限定しています。")
            # Prefer IPv4 as some desktop networks lack IPv6 routing.
            addresses.sort(key=lambda address: ":" in address)
            for attempt, address in enumerate(addresses[:2]):
                connection = PinnedHTTPS(host, address, timeout)
                resource = urlunsplit(("", "", parsed.path, parsed.query, ""))
                try:
                    connection.request("GET", resource, headers={
                        "User-Agent": "tech-news-kit/0.1",
                        "Accept": ACCEPT[kind],
                        "Accept-Encoding": "identity",
                    })
                    response = connection.getresponse()
                    if response.status in REDIRECTS:
                        location = response.getheader("Location")
                        if not location:
                            raise NewsError("リダイレクト先がありません。")
                        target = urljoin(target, location)
                        break
                    if response.status != 200:
                        raise NewsError(f"HTTP {response.status}")
                    if response.getheader("Content-Encoding", "identity").lower() != "identity":
                        raise NewsError("未対応のHTTPコンテンツ圧縮です。")
                    if response.length is not None and response.length > byte_limit:
                        raise NewsError("取得サイズの上限を超えました。")
                    deadline = monotonic() + timeout
                    chunks = bytearray()
                    while len(chunks) <= byte_limit:
                        if monotonic() > deadline:
                            raise NewsError("応答本文の取得がタイムアウトしました。")
                        chunk = response.read1(min(65536, byte_limit + 1 - len(chunks)))
                        if not chunk:
                            return bytes(chunks), target
                        chunks.extend(chunk)
                    raise NewsError("取得サイズの上限を超えました。")
                except (OSError, http.client.HTTPException) as exc:
                    if attempt + 1 == min(len(addresses), 2):
                        raise NewsError(f"{host} のHTTPS取得に失敗しました ({type(exc).__name__})。") from exc
                finally:
                    connection.close()
        raise NewsError("リダイレクト回数の上限を超えました。")

    def get_json(self, target):
        return json.loads(self.get(target, "json")[0])


def sources(cfg):
    entries = read_json(ROOT / "config/sources.json")
    if not isinstance(entries, list) or not entries:
        raise NewsError("sources.json は情報源の配列を指定してください。")
    seen = set()
    for source in entries:
        try:
            source_id = source["id"]
            if not SOURCE_ID.fullmatch(source_id) or source_id in seen:
                raise NewsError("情報源IDが無効、または重複しています。")
            seen.add(source_id)
            if (not clean(source["name"], 100) or type(source["enabled"]) is not bool
                    or source["category"] not in CATEGORIES or source["method"] not in METHODS):
                raise NewsError(f"{source_id} の設定項目を確認してください。")
            integer(source["limit"], 1, 100, "limit")
            hosts = source["allowed_hosts"]
            if not isinstance(hosts, list) or not hosts or any(not HOST.fullmatch(h) for h in hosts):
                raise NewsError(f"{source_id} の allowed_hosts を確認してください。")
            for key in ("url", "mirror", "additional_url"):
                if key in source or key == "url":
                    url(source[key], cfg["excluded_domains"], hosts)
            url(source["web_url"], cfg["excluded_domains"])
            if "publisher_timestamps" in source and (type(source["publisher_timestamps"]) is not bool
                                                        or source["method"] != "feed"):
                raise NewsError("publisher_timestamps はフィードの真偽値で指定してください。")
            archive_hosts = source.get("archive_hosts", [])
            if "archive_hosts" in source or "archive_path" in source:
                if (not isinstance(archive_hosts, list) or not archive_hosts
                        or any(not HOST.fullmatch(host) for host in archive_hosts)):
                    raise NewsError("archive_hosts の形式が無効です。")
                re.compile(source["archive_path"])
            if "archive_date_pattern" in source:
                re.compile(source["archive_date_pattern"])
            if "archive_query" in source:
                rule = source["archive_query"]
                url(rule["url"], cfg["excluded_domains"], archive_hosts)
                if not re.fullmatch(r"[A-Za-z0-9_]{1,40}", rule["key"]):
                    raise NewsError("archive_query.key の形式が無効です。")
                re.compile(rule["value_pattern"])
            if source["method"] == "html" or "link_pattern" in source:
                source["pattern"] = re.compile(source["link_pattern"])
            if "link_context" in source and source["link_context"] != "trending_row":
                raise NewsError("link_context が未対応です。")
        except (KeyError, TypeError, re.error) as exc:
            raise NewsError("sources.json の設定項目を確認してください。") from exc
    return entries


class Links(HTMLParser):
    def __init__(self, trending=False):
        super().__init__(convert_charrefs=True)
        self.links = []
        self.anchor = None
        self.hidden = 0
        self.trending = trending
        self.in_row = False
        self.in_heading = False

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag in {"script", "style", "template"}:
            self.hidden += 1
        if self.trending and tag == "article":
            self.in_row = "Box-row" in (attrs.get("class") or "").split()
        if self.trending and tag in {"h2", "h3"}:
            self.in_heading = self.in_row
        if self.hidden or tag != "a":
            return
        if self.trending and not self.in_heading:
            return
        href = attrs.get("href")
        if href and "hidden" not in attrs and attrs.get("aria-hidden") != "true":
            self.anchor = (href, [])

    def handle_endtag(self, tag):
        if tag in {"script", "style", "template"}:
            self.hidden = max(0, self.hidden - 1)
        if tag == "a" and self.anchor:
            self.links.append(self.anchor)
            self.anchor = None
        if tag == "article":
            self.in_row = False
        if tag in {"h2", "h3"}:
            self.in_heading = False

    def handle_data(self, data):
        if self.anchor and not self.hidden:
            self.anchor[1].append(data)


def candidate(target, title="", moment=None, reference=None, date_kind="listed", *,
              severity=None, cvss=None, exploited=False):
    result = {
        "url": url(target), "title": clean(title or "", 140),
        "source_datetime": moment.isoformat() if moment else None,
        "date_kind": date_kind if moment else None, "reference": clean(reference, 250) if reference else None,
    }
    if severity:
        result["severity"] = severity
    if cvss is not None:
        result["cvss"] = cvss
    if exploited:
        result["exploited"] = True
    return result


def html_candidates(fetch, target, source):
    data, final_url = fetch.get(target, "html")
    parser = Links(trending=source.get("link_context") == "trending_row")
    parser.feed(data.decode("utf-8", errors="replace"))
    seen = set()
    result = []
    for href, parts in parser.links:
        try:
            link = url(urljoin(final_url, href), fetch.cfg["excluded_domains"], fetch.hosts)
        except NewsError:
            continue
        if link in seen or not source["pattern"].search(urlsplit(link).path):
            continue
        title = clean(" ".join(parts), 140)
        if title:
            seen.add(link)
            result.append(candidate(link, title))
    return result[:source["limit"]]


def feed_candidates(fetch, target, start, end):
    data, final_url = fetch.get(target, "xml")
    # Require UTF-8 so a differently encoded declaration cannot bypass the DTD check.
    xml = data.decode("utf-8-sig")
    if "\x00" in xml or re.search(r"<!\s*(?:DOCTYPE|ENTITY)\b", xml, re.IGNORECASE):
        raise NewsError("DTD・エンティティ宣言を含むXMLを拒否しました。")
    root = ElementTree.fromstring(xml)
    if root.tag.rsplit("}", 1)[-1] not in {"rss", "feed", "RDF"}:
        raise NewsError("RSSまたはAtomとして認識できません。")
    result = []
    entries = 0
    for item in root.iter():
        if item.tag.rsplit("}", 1)[-1] not in {"item", "entry"}:
            continue
        entries += 1
        fields = {}
        for child in item:
            key = child.tag.rsplit("}", 1)[-1]
            if key == "link" and child.get("rel", "alternate") != "alternate":
                continue
            value = child.get("href") if key == "link" and "href" in child.attrib else child.text
            if value:
                fields.setdefault(key, value.strip())
        target = fields.get("origLink") or fields.get("link")
        if not target:
            continue
        try:
            target = urljoin(final_url, target)
            parsed = urlsplit(target)
            # Some official feeds still label their own article links with HTTP.
            if parsed.scheme == "http" and parsed.netloc in fetch.hosts:
                target = urlunsplit(parsed._replace(scheme="https"))
            target = url(target, fetch.cfg["excluded_domains"])
        except NewsError:
            continue
        published = fields.get("published") or fields.get("pubDate") or fields.get("issued")
        modified = fields.get("updated") or fields.get("modified") or fields.get("date")
        moment = feed_time(published)
        update = feed_time(modified)
        date_kind = "published" if moment else "updated_or_listed"
        if moment and window_state(moment, start, end) == "outside":
            if not update or window_state(update, start, end) == "outside":
                continue
            moment, date_kind = update, "updated"
        reference = fields.get("comments") or fields.get("guid")
        result.append(candidate(target, fields.get("title", ""), moment or update,
                                reference=reference, date_kind=date_kind))
    if entries == 0 and not any(node.tag.rsplit("}", 1)[-1] == "channel" for node in root):
        if root.tag.rsplit("}", 1)[-1] != "feed":
            raise NewsError("フィードのチャンネルが見つかりません。")
    return result


def feed_time(value):
    if not value:
        return None
    try:
        return timestamp(value)
    except ValueError:
        try:
            parsed = parsedate_to_datetime(value)
            return parsed if parsed.tzinfo else None
        except (ValueError, TypeError, OverflowError):
            return None


def api_candidates(fetch, source, start, end):
    target = source["url"]
    method = source["method"]
    if method == "hn":
        # Preserve both recent and high-interest posts within a small request budget.
        latest_url = urljoin(target, "newstories.json")
        top = fetch.get_json(target)
        latest = fetch.get_json(latest_url)
        if not isinstance(top, list) or not isinstance(latest, list):
            raise NewsError("Hacker News の一覧形式が想定と異なります。")
        per_list = (source["limit"] + 1) // 2
        ids = list(dict.fromkeys(latest[:per_list] + top[:per_list]))
        result = []
        errors = 0
        for story_id in ids[:source["limit"]]:
            if type(story_id) is not int or story_id <= 0:
                continue
            try:
                item = fetch.get_json(urljoin(target, f"item/{story_id}.json"))
                if not item or item.get("type") != "story" or item.get("dead") or item.get("deleted"):
                    continue
                discussion = f"https://news.ycombinator.com/item?id={story_id}"
                link = url(item.get("url") or discussion, fetch.cfg["excluded_domains"])
                moment = datetime.fromtimestamp(item["time"], UTC)
                if moment <= end and (moment >= start or link != discussion):
                    result.append(candidate(link, item.get("title"), moment, discussion))
            except (KeyError, ValueError, TypeError, OverflowError, OSError):
                errors += 1
        return result, bool(errors)

    if method == "kev":
        body = fetch.get_json(target)["vulnerabilities"]
        result = []
        for item in reversed(body):
            moment = date.fromisoformat(item["dateAdded"])
            if window_state(moment, start, end) != "outside":
                identifier = item["cveID"]
                result.append(candidate(
                    f"https://www.cisa.gov/known-exploited-vulnerabilities-catalog?search_api_fulltext={identifier}",
                    item.get("vulnerabilityName"), moment, identifier, "kev_added", exploited=True,
                ))
        result.sort(key=lambda item: item["source_datetime"], reverse=True)
        return result[:source["limit"]], len(result) > source["limit"]

    if method == "nvd":
        query = urlencode({
            "pubStartDate": start.astimezone(UTC).isoformat(timespec="milliseconds"),
            "pubEndDate": end.astimezone(UTC).isoformat(timespec="milliseconds"),
            "noRejected": "", "resultsPerPage": 200,
        }).replace("noRejected=", "noRejected")
        body = fetch.get_json(f"{target}?{query}")
        items = [entry["cve"] for entry in body["vulnerabilities"]]

        def priority(item):
            scores = [metric.get("cvssData", {}).get("baseScore", 0)
                      for metrics in item.get("metrics", {}).values() for metric in metrics]
            score = max((value for value in scores if type(value) in (int, float) and 0 <= value <= 10), default=None)
            return bool(item.get("cisaExploitAdd")), score, item["published"]

        result = []
        ranked = [(priority(item), item) for item in items]
        ranked.sort(key=lambda row: (row[0][0], row[0][1] or 0, row[0][2]), reverse=True)
        for (exploited, score, _), item in ranked[:source["limit"]]:
            identifier = item["id"]
            raw = datetime.fromisoformat(item["published"])
            moment = raw if raw.tzinfo else raw.replace(tzinfo=UTC)
            result.append(candidate(f"https://nvd.nist.gov/vuln/detail/{identifier}", identifier,
                                    moment, identifier, "nvd_published", cvss=score, exploited=exploited))
        return result, body["totalResults"] > len(result)

    result = []
    params = {
        "type": "reviewed", "sort": "updated", "direction": "desc", "per_page": source["limit"],
        "updated": f">={start.astimezone(UTC).isoformat(timespec='seconds')}",
    }
    entries = fetch.get_json(f"{target}?{urlencode(params)}")
    for item in entries:
        modified = timestamp(item["updated_at"])
        if modified <= end and not item.get("withdrawn_at"):
            result.append(candidate(url(item["html_url"], fetch.cfg["excluded_domains"]),
                                    item.get("summary"), modified, item["ghsa_id"], "updated",
                                    severity=item.get("severity")))
    return result, len(entries) >= source["limit"]


def collect_source(source, cfg, start, end):
    fetch = Fetcher(cfg, source["allowed_hosts"])
    result = {"id": source["id"], "name": source["name"], "category": source["category"],
              "web_url": source["web_url"], "status": "ok", "detail": "", "candidates": []}
    try:
        if source["method"] == "feed":
            result["candidates"] = feed_candidates(fetch, source["url"], start, end)[:source["limit"]]
        elif source["method"] == "html":
            urls = [source["url"]]
            if "additional_url" in source:
                urls.append(source["additional_url"])
            batches = []
            errors = []
            for target in urls:
                try:
                    batch = html_candidates(fetch, target, source)
                    batches.append(batch)
                    if not batch:
                        errors.append("一覧の候補リンクが見つかりません。")
                except (NewsError, ValueError, OSError) as exc:
                    errors.append(str(exc) if isinstance(exc, NewsError) else type(exc).__name__)
            candidates = [item for row in zip_longest(*batches) for item in row if item is not None]
            if errors and not candidates:
                raise NewsError(errors[0])
            result["candidates"] = candidates[:source["limit"]]
            if errors:
                result.update(status="partial", detail="一部の一覧を取得できませんでした。")
        else:
            result["candidates"], partial = api_candidates(fetch, source, start, end)
            if partial:
                result.update(status="partial", detail="一部の候補が取得上限または個別取得失敗の対象です。")
    except (KeyError, TypeError, ValueError, OSError, ElementTree.ParseError, OverflowError) as exc:
        reason = str(exc) if isinstance(exc, NewsError) else f"応答の確認に失敗しました ({type(exc).__name__})。"
        result.update(status="failed", detail=reason)
        if "mirror" in source:
            try:
                alternate = source | {"url": source["mirror"]}
                result["candidates"], partial = api_candidates(fetch, alternate, start, end)
                result.update(status="partial" if partial else "fallback", detail="公式ミラーを使用しました。")
            except (KeyError, TypeError, ValueError, OSError):
                pass
        elif source["method"] == "feed" and "pattern" in source:
            try:
                alternatives = html_candidates(fetch, source["web_url"], source)
                if alternatives:
                    result.update(status="fallback", detail="公式一覧を使用しました。", candidates=alternatives)
            except (ValueError, OSError):
                pass
    return result


def collect(entries, cfg, now, hours):
    start = now - timedelta(hours=hours)
    enabled = [source for source in entries if source["enabled"]]
    with ThreadPoolExecutor(max_workers=cfg["requests"]["workers"]) as workers:
        futures = [workers.submit(collect_source, source, cfg, start, now) for source in enabled]
        results = [future.result() for future in futures]
    return {"window_start": start.isoformat(), "window_end": now.isoformat(), "sources": results}
