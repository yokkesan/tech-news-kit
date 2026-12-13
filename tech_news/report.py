"""Select saved reports, and validate and publish new ones."""

import fcntl
import hashlib
import html
import os
import re
from datetime import datetime, timedelta
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from .common import (
    CATEGORIES, JST, LEVELS, REPORT_NAME, SOURCE_ID, NewsError, atomic_new,
    clean, direct_file, project_dir, read_text, time_bounds, timestamp, url, window_state,
)

EVENTS = {"new": "新規公開", "kev": "KEV追加", "fix": "修正版公開", "update": "重要な続報"}
IDENTIFIER = re.compile(
    r"(?:CVE-\d{4}-\d{4,}|GHSA-[2-9cfghjmpqrvwx]{4}(?:-[2-9cfghjmpqrvwx]{4}){2}"
    r"|JVN(?:VU)?#[a-f0-9]{8}|JVNDB-\d{4}-\d+)", re.I,
)
KEY = re.compile(r"[a-z0-9][a-z0-9._:/+-]{0,119}", re.I)
HISTORY_LINE = re.compile(r"<!-- tech-news-history v1: ([a-f0-9,]*) -->")
TRACKING = frozenset({"gclid", "fbclid", "ref_src", "mc_cid", "mc_eid"})
STATUS_NAMES = {"ok": "取得済み", "partial": "一部取得", "fallback": "代替経路で取得", "failed": "未取得"}


def saved_path(target=None, *, day=None):
    """Resolve a named report or find the latest one, optionally on a given day."""
    directory = project_dir("reports")
    if target is not None:
        return direct_file(directory, target.removeprefix("reports/"), REPORT_NAME)
    pattern = "*.md" if day is None else f"{day.isoformat()}_*.md"
    paths = (path for path in directory.glob(pattern)
             if REPORT_NAME.fullmatch(path.name) and not path.is_symlink() and path.is_file())
    return max(paths, default=None)


def clean_field(obj, key, limit=450):
    result = clean(obj.get(key, ""), limit)
    if not result:
        raise NewsError(f"{key} が空です。")
    return result


def choice(obj, key, accepted):
    result = obj.get(key)
    if not isinstance(result, str) or result not in accepted:
        raise NewsError(f"{key} の値が無効です。")
    return result


def flag(obj, key):
    result = obj.get(key)
    if type(result) is not bool:
        raise NewsError(f"{key} は true または false を指定してください。")
    return result


def source_link(raw, cfg):
    if not isinstance(raw, dict):
        raise NewsError("出典は名前とURLを持つオブジェクトで指定してください。")
    return {"name": clean_field(raw, "name", 100), "url": url(raw.get("url"), cfg["excluded_domains"])}


def display_time(moment, original_zone=None):
    if isinstance(moment, datetime):
        return moment.strftime("%Y-%m-%d %H:%M:%S JST")
    suffix = f"{original_zone}・時刻未確認" if original_zone else "原典日付・時刻未確認"
    return f"{moment.isoformat()}（{suffix}）"


def item_time(raw, key):
    moment = timestamp(raw.get(key))
    timezone_name = raw.get(key + "_zone")
    if timezone_name is None or isinstance(moment, datetime):
        return moment, None
    if not isinstance(timezone_name, str):
        raise NewsError(f"{key}_zone はIANAタイムゾーンを指定してください。")
    try:
        return moment, ZoneInfo(timezone_name)
    except ZoneInfoNotFoundError as exc:
        raise NewsError(f"{key}_zone を確認してください。") from exc


def rank(story):
    broad = story["reach"] == "broad"
    material = story["effect"] == "material"
    action = story["action_required"]
    sec = story["security"]
    if sec:
        if sec["exploitation"] == "confirmed":
            return "high", "実際の悪用が確認されています。"
        critical = sec["severity"] == "critical"
        if critical and (broad or action):
            return "high", "深刻度が重大で、影響範囲または対策の必要性が確認されています。"
        if critical or sec["severity"] == "high" or (material and (broad or action)):
            return "medium", "深刻度または実務への影響を踏まえ、確認が必要です。"
    elif material and action and broad:
        return "high", "影響範囲が広く、利用者の対応が必要です。"
    elif material and (broad or action):
        return "medium", "利用者への具体的な影響があります。"
    return "low", "確認できた影響が限定的です。"


def read_story(raw, cfg, start, end):
    if not isinstance(raw, dict):
        raise NewsError("記事はオブジェクトで指定してください。")
    primary = source_link(raw.get("primary", {}), cfg)
    published, published_zone = item_time(raw, "published")
    category = choice(raw, "category", CATEGORIES)
    kind = choice(raw, "kind", EVENTS)
    event = None
    event_key = None
    relevant, relevant_zone = published, published_zone
    if kind != "new":
        relevant, relevant_zone = item_time(raw, "event_date")
        reference = raw.get("event_key")
        if not isinstance(reference, str) or not KEY.fullmatch(reference):
            raise NewsError("続報には event_key が必要です。")
        published_first, _ = time_bounds(published, published_zone)
        _, event_last = time_bounds(relevant, relevant_zone)
        if event_last < published_first or (event_last == published_first and not isinstance(relevant, datetime)):
            raise NewsError("続報の日付が初出日時より前です。")
        event_key = reference.lower()
        event = {"label": EVENTS[kind], "date": display_time(relevant, relevant_zone),
                 "source": source_link(raw.get("event_source", {}), cfg)}
    eligibility = window_state(relevant, start, end, relevant_zone)
    if eligibility == "outside":
        return None
    ids = raw.get("identifiers", [])
    if not isinstance(ids, list) or len(ids) > 50 or any(not isinstance(x, str) or not IDENTIFIER.fullmatch(x) for x in ids):
        raise NewsError("identifiers に有効なCVE・GHSA・JVN IDを指定してください。")
    # CVE/JVN IDs are normally uppercase. A uniform comparison also covers GHSA.
    ids = list(dict.fromkeys(identifier.upper() for identifier in ids))
    topic = raw.get("topic_key")
    if topic is not None and (not isinstance(topic, str) or not KEY.fullmatch(topic)):
        raise NewsError("topic_key に英数字で構成した製品・発表の識別子を指定してください。")
    supporting = raw.get("supporting", [])
    if not isinstance(supporting, list) or len(supporting) > 4:
        raise NewsError("supporting は最大4件の配列です。")
    links = {primary["url"]: primary}
    if event:
        links[event["source"]["url"]] = event["source"]
    for entry in supporting:
        link = source_link(entry, cfg)
        links.setdefault(link["url"], link)

    story = {
        "title": clean_field(raw, "title", 150), "summary": clean_field(raw, "summary"),
        "impact": clean_field(raw, "impact"), "category": category, "kind": kind,
        "published": display_time(published, published_zone), "event": event, "event_key": event_key,
        "boundary": eligibility == "boundary", "source_links": list(links.values()), "primary": primary,
        "reach": choice(raw, "reach", {"broad", "limited", "unknown"}),
        "effect": choice(raw, "effect", {"material", "minor", "unknown"}),
        "action_required": flag(raw, "action_required"), "identifiers": ids, "security": None,
        "topic": topic.lower() if topic else None,
    }
    if category == "security":
        sec = raw.get("security")
        if not isinstance(sec, dict):
            raise NewsError("セキュリティ記事には security の情報が必要です。")
        story["security"] = {
            "severity": choice(sec, "severity", {"critical", "high", "medium", "low", "unknown"}),
            "severity_detail": clean_field(sec, "severity_detail", 220),
            "exploitation": choice(sec, "exploitation", {"confirmed", "not_reported", "unknown"}),
            "affected": clean_field(sec, "affected"), "mitigation": clean_field(sec, "mitigation"),
        }
    if kind == "kev" and (not story["security"] or story["security"]["exploitation"] != "confirmed"
                          or not any(identifier.startswith("CVE-") for identifier in ids)):
        raise NewsError("KEV追加の記事は悪用確認を記録してください。")
    story["importance"], story["reason"] = rank(story)
    return story


def canonical(target):
    parsed = urlsplit(target)
    params = [(key, value) for key, value in parse_qsl(parsed.query, keep_blank_values=True)
              if not key.lower().startswith("utm_") and key.lower() not in TRACKING]
    path = parsed.path.rstrip("/") or "/"
    return urlunsplit(("https", parsed.netloc, path, urlencode(sorted(params)), ""))


def aliases(story):
    values = {"url:" + canonical(story["primary"]["url"])}
    values.update("id:" + identifier for identifier in story["identifiers"])
    if story["topic"]:
        values.add("topic:" + story["topic"])
    # KEV catalog query URLs are per CVE; other shared index URLs should not be primary sources.
    return values


def fingerprints(story):
    suffix = story["kind"] + ":" + (story["event_key"] or "")
    return {hashlib.sha256(f"{key}|{suffix}".encode()).hexdigest() for key in aliases(story)}


def history(directory):
    previous = set()
    for path in directory.glob("*.md"):
        if not REPORT_NAME.fullmatch(path.name) or path.is_symlink() or not path.is_file():
            continue
        data = read_text(path)
        match = HISTORY_LINE.fullmatch(data.rstrip().split("\n")[-1])
        if match and match[1]:
            previous.update(match[1].split(","))
    return previous


def select(stories, cfg, previous):
    eligible = [story for story in stories
                if LEVELS[story["importance"]] >= LEVELS[cfg["minimum_importance"]]
                and not fingerprints(story) & previous]
    order = {"kev": 0, "fix": 1, "update": 2, "new": 3}
    eligible.sort(key=lambda s: (-LEVELS[s["importance"]], order[s["kind"]], s["boundary"],
                                 s["category"] != "security"))
    groups = []
    for story in eligible:
        keys = aliases(story)
        # A new disclosure can join a follow-up, but cannot join distinct follow-ups together.
        events = {(story["kind"], story["event_key"])} if story["event_key"] else set()
        matches = []
        for group in groups:
            if not keys & group[0] or (events and group[2] and events != group[2]):
                continue
            events.update(group[2])
            matches.append(group)
        if not matches:
            groups.append((keys, [story], events))
        else:
            first = matches[0]
            first[0].update(keys)
            first[1].append(story)
            first[2].update(events)
            for group in matches[1:]:
                first[0].update(group[0])
                first[1].extend(group[1])
                groups.remove(group)
    selected = []
    hashes = set()
    for _, group, _ in groups[:cfg["max_stories"]]:
        representative = group[0]
        links = {link["url"]: link for link in representative["source_links"]}
        identifiers = list(representative["identifiers"])
        for item in group:
            hashes.update(fingerprints(item))
            for link in item["source_links"]:
                links.setdefault(link["url"], link)
            identifiers.extend(item["identifiers"])
        security = representative["security"]
        if security:
            security = security.copy()
            for key in ("affected", "mitigation"):
                values = dict.fromkeys(item["security"][key] for item in group if item["security"])
                security[key] = "／".join(values)
        selected.append(representative | {"source_links": list(links.values())[:8], "security": security,
                                          "identifiers": list(dict.fromkeys(identifiers))[:50]})
    return selected, hashes


def md(value):
    text = html.escape(value, quote=False)
    return re.sub(r"([\\`*_{}\[\]#|])", r"\\\1", text)


def markdown_link(link):
    return f"[{md(link['name'])}](<{link['url']}>)"


def render(stories, hashes, statuses, start, end, now):
    lines = ["# ITニュースレポート", "",
             f"- 対象期間　{display_time(start)} ～ {display_time(end)}",
             f"- 作成日時　{display_time(now)}", f"- 掲載件数　{len(stories)}", "", "## 主なニュース", ""]
    if stories:
        lines.extend(f"- {md(story['title'])}（{'高' if story['importance'] == 'high' else '中'}）"
                     for story in stories[:3])
    else:
        if not statuses or all(status == "failed" and not web for _, status, _, web in statuses):
            lines.append("情報源を確認できなかったため、掲載の有無を判断できませんでした。")
        else:
            lines.append("確認できた範囲で、掲載基準を満たす未掲載の項目はありませんでした。")
    exploit = {"confirmed": "確認あり", "not_reported": "確認の報告なし", "unknown": "確認できず"}
    for category, label in CATEGORIES.items():
        category_stories = [story for story in stories if story["category"] == category]
        if not category_stories:
            continue
        lines.extend(["", f"## {label}"])
        for story in category_stories:
            importance = "高" if story["importance"] == "high" else "中"
            lines.extend(["", f"### {md(story['title'])}", "",
                          f"- 重要度　{importance}。{story['reason']}",
                          f"- 公開日時　{story['published']}",
                          f"- 要約　{md(story['summary'])}", f"- 影響　{md(story['impact'])}"])
            if story["event"]:
                event = story["event"]
                lines.append(f"- {event['label']}　{event['date']} · {markdown_link(event['source'])}")
            if story["boundary"]:
                lines.append("- 期間判定　原典の日付が対象期間の境界に該当し、公開時刻は未確認です。")
            if story["identifiers"]:
                lines.append("- 識別子　" + "、".join(story["identifiers"]))
            if story["security"]:
                sec = story["security"]
                lines.extend([f"- 深刻度　{md(sec['severity_detail'])}",
                              f"- 悪用状況　{exploit[sec['exploitation']]}",
                              f"- 影響製品・バージョン　{md(sec['affected'])}",
                              f"- 対策　{md(sec['mitigation'])}"])
            lines.append("- 出典　" + " · ".join(markdown_link(link) for link in story["source_links"]))
    lines.extend(["", "## 取得状況", ""])
    if not statuses:
        lines.append("収集結果ファイルに有効な情報源がありません。")
    for name, status, count, web_checked in statuses:
        web = "。Webで補足確認あり" if web_checked else ""
        lines.append(f"- {md(name)}　{STATUS_NAMES[status]}（候補 {count} 件{web}）")
    lines.extend(["", "<!-- tech-news-history v1: " + ",".join(sorted(hashes)) + " -->", ""])
    return "\n".join(lines)


def create_report(collection, verified, cfg, now, *, batch_id=None):
    if batch_id is not None and not re.fullmatch(r"[a-f0-9]{64}", batch_id):
        raise NewsError("収集データの識別子が無効です。")
    if not isinstance(collection, dict) or not isinstance(verified, dict):
        raise NewsError("収集結果と確認済み入力はJSONオブジェクトが必要です。")
    start = timestamp(collection.get("window_start"))
    end = timestamp(collection.get("window_end"))
    if (not isinstance(start, datetime) or not isinstance(end, datetime)
            or not timedelta(0) < end - start <= timedelta(hours=720) or end > now):
        raise NewsError("収集結果の対象期間が無効です。")
    input_stories = verified.get("stories")
    checked = verified.get("web_checked", [])
    entries = collection.get("sources")
    if (not isinstance(input_stories, list) or len(input_stories) > 400
            or not isinstance(checked, list)
            or any(not isinstance(key, str) or not SOURCE_ID.fullmatch(key) for key in checked)
            or not isinstance(entries, list)):
        raise NewsError("stories・web_checked・sources の形式または件数を確認してください。")
    statuses = []
    for entry in entries:
        if not isinstance(entry, dict) or not isinstance(entry.get("candidates"), list):
            raise NewsError("収集結果の情報源形式が無効です。")
        statuses.append((clean_field(entry, "name", 100), choice(entry, "status", STATUS_NAMES),
                         len(entry["candidates"]), entry.get("id") in checked))
    stories = []
    errors = []
    for index, raw in enumerate(input_stories, 1):
        try:
            story = read_story(raw, cfg, start, end)
            if story:
                stories.append(story)
        except (AttributeError, ValueError, OverflowError) as exc:
            detail = str(exc) if isinstance(exc, NewsError) else "日時または構造が無効です。"
            errors.append(f"stories[{index - 1}]: {detail}")
    if errors:
        raise NewsError("確認済み入力を修正してください。\n" + "\n".join(errors[:10]))
    directory = project_dir("reports", create=True)
    descriptor = os.open(directory / ".publish.lock", os.O_CREAT | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX)
        selected, hashes = select(stories, cfg, history(directory))
        path = publish(directory, selected, hashes, statuses, start, end, now, batch_id=batch_id)
    finally:
        os.close(descriptor)
    return path, len(selected)


def publish(directory, selected, hashes, statuses, start, end, now, *, batch_id=None):
    now = now.astimezone(JST)
    document = render(selected, hashes, statuses, start, end, now)
    if batch_id:
        footer = f"<!-- tech-news-batch v1: {batch_id} -->\n"
        history_marker = document.rindex("<!-- tech-news-history v1:")
        document = document[:history_marker] + footer + document[history_marker:]
    encoded = document.encode("utf-8")
    stem = now.strftime("%Y-%m-%d_%H%M%S")
    for sequence in range(1000):
        suffix = f"_{sequence:03d}" if sequence else ""
        path = directory / f"{stem}{suffix}.md"
        try:
            atomic_new(path, encoded)
            return path
        except FileExistsError:
            continue
    raise NewsError("同じ時刻の出力ファイルが多すぎます。")
