"""Convert a saved report into a Japanese script and use macOS speech."""

import html
import os
import re
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

from .common import CATEGORIES, REPORT_NAME, NewsError, atomic_new, clean, direct_file, project_dir, read_text
from .report import saved_path

SPOKEN_FIELDS = {"要約", "影響", "深刻度", "悪用状況", "影響製品・バージョン", "対策"}
URL_TEXT = re.compile(r"(?:https?://|www\.)[^\s<>]+", re.I)
LOCALE = re.compile(r"^(.*?)\s+(ja(?:_[A-Z]{2})?)\s+#")
NARRATION_NAME = re.compile(REPORT_NAME.pattern.removesuffix(r"\.md") + r"\.txt")
SAY = "/usr/bin/say"


def report_path(target=None):
    path = saved_path(target)
    if path is None:
        raise NewsError("読み上げ可能なレポートがありません。先に tech-news-report を実行してください。")
    return path


def pronounce(value, limit):
    value = re.sub(r"\\([\\`*_{}\[\]#|])", r"\1", html.unescape(value))
    value = re.sub(r"\[\[.*?(?:\]\]|$)", "", value)
    value = re.sub(r"<[^>]*>", "", value)
    value = URL_TEXT.sub("", value)
    value = value.translate(str.maketrans("", "", "[]`*_{}<>"))
    for original, spoken in {"AI": "エーアイ", "AWS": "エーダブリューエス",
                             "CVE": "シーブイイー", "CVSS": "シーブイエスエス"}.items():
        value = re.sub(rf"\b{original}\b", spoken, value)
    result = clean(value, limit + 1)
    return result if len(result) <= limit else result[:limit].rstrip() + "…"


def build_script(document):
    lines = document.splitlines()
    if not lines or lines[0] != "# ITニュースレポート":
        raise NewsError("tech-news-report が作成したレポートを指定してください。")
    parts = ["こんにちは。テクノロジーニュースをお伝えします。"]
    categories = set(CATEGORIES.values())
    active = False
    story = False
    count = 0
    for line in lines[1:]:
        if line.startswith("## "):
            section = line[3:]
            active = section in categories
            story = False
            if active:
                parts.append(f"続いて、{pronounce(section, 50)}です。")
        elif active and line.startswith("### "):
            title = pronounce(line[4:], 150)
            if title:
                parts.append(title + "。")
                count += 1
            story = bool(title)
        elif story and line.startswith("- ") and "　" in line:
            key, value = line[2:].split("　", 1)
            if key in SPOKEN_FIELDS:
                spoken = pronounce(value, 450)
                if spoken:
                    lead = {"影響": "影響については、", "対策": "対策です。", "深刻度": "深刻度は、",
                            "悪用状況": "悪用状況は、", "影響製品・バージョン": "影響を受ける製品は、"}.get(key, "")
                    parts.append(lead + spoken.rstrip("。") + "。")
    if count == 0:
        parts.append("このレポートに掲載されたニュースはありません。確認できた情報源は、レポートの取得状況をご覧ください。")
    parts.append("以上、テクノロジーニュースでした。")
    return "\n\n".join(parts) + "\n"


def japanese_voices():
    result = subprocess.run(
        [SAY, "-v", "?"], capture_output=True, text=True, check=True, timeout=15,
    )
    names = {match[1].strip() for line in result.stdout.splitlines() if (match := LOCALE.match(line))}
    return names | {name.split(" (", 1)[0] for name in names}


def valid_audio(draft):
    if not draft.is_file():
        return False
    frames = 0
    sound = False
    size = draft.stat().st_size
    with draft.open("rb") as stream:
        header = stream.read(12)
        if header[:4] != b"FORM" or header[8:] not in {b"AIFF", b"AIFC"}:
            return False
        end = min(size, int.from_bytes(header[4:8], "big") + 8)
        while stream.tell() + 8 <= end:
            chunk, length = struct.unpack(">4sI", stream.read(8))
            start = stream.tell()
            if start + length > end:
                return False
            if chunk == b"COMM" and length >= 18:
                frames = int.from_bytes(stream.read(6)[2:], "big")
            if chunk == b"SSND" and length >= 8:
                offset = int.from_bytes(stream.read(4), "big")
                sound = length > 8 + offset
            stream.seek(start + length + (length % 2))
    return frames > 0 and sound


def say_command(voice, rate):
    return [SAY, "-v", voice, "-r", str(rate), "-f", "-"]


def say(script, speech, stem, save=False):
    if sys.platform != "darwin":
        raise NewsError("音声の再生・保存にはmacOSが必要です。")
    voice = speech["voice"]
    if voice not in japanese_voices():
        raise NewsError("指定された日本語音声が見つかりません。システム設定または speech.voice を確認してください。")
    if not save:
        from . import playback

        playback.start(script, voice, speech["rate"])
        return None
    cmd = say_command(voice, speech["rate"])
    directory = project_dir("audio", create=True)
    with tempfile.TemporaryDirectory(prefix=".speech-", dir=directory) as temporary:
        draft = Path(temporary) / "speech.aiff"
        subprocess.run(cmd + ["-o", str(draft)], input=script, text=True, check=True, timeout=900)
        if not valid_audio(draft):
            raise NewsError("macOSから有効な音声データを取得できませんでした。実行環境と日本語音声を確認してください。")
        for counter in range(1000):
            suffix = f"_{counter:03d}" if counter else ""
            target = directory / f"{stem}{suffix}.aiff"
            try:
                os.link(draft, target)
                return target
            except FileExistsError:
                continue
    raise NewsError("同名の音声ファイルが多すぎます。")


def save_narration(report):
    target = project_dir("narration", create=True) / (report.stem + ".txt")
    if target.is_symlink():
        raise NewsError("原稿ファイルにシンボリックリンクを使用できません。")
    if not target.exists():
        script = build_script(read_text(report))
        try:
            atomic_new(target, script.encode("utf-8"))
        except FileExistsError:
            if target.is_symlink() or not target.is_file():
                raise
    elif not target.is_file():
        raise NewsError("原稿の保存先がファイルではありません。")
    return target


def narration_path(target=None):
    directory = project_dir("narration")
    if target is not None:
        return direct_file(directory, target.removeprefix("narration/"), NARRATION_NAME)
    paths = (path for path in directory.glob("*.txt")
             if NARRATION_NAME.fullmatch(path.name) and not path.is_symlink() and path.is_file())
    path = max(paths, default=None)
    if path is None:
        raise NewsError("生成済みの読み上げ原稿がありません。")
    return path


def read(target, speech, script_only=False, save=False, *, latest_narration=False):
    if latest_narration or (target and target.endswith(".txt")):
        path = narration_path(target)
        script = "\n".join(pronounce(line, 600) for line in read_text(path).splitlines()) + "\n"
        if not script.strip():
            raise NewsError("読み上げ原稿に有効なテキストがありません。")
    else:
        if target is None:
            try:
                narration = narration_path()
            except NewsError:
                narration = None
            try:
                path = report_path()
            except NewsError:
                if narration is None:
                    raise
                return read(narration.name, speech, script_only, save)
            if narration is not None and narration.stem >= path.stem:
                return read(narration.name, speech, script_only, save)
        else:
            path = report_path(target)
        script = build_script(read_text(path))
    return path, script if script_only else say(script, speech, path.stem, save)


def read_output(target, settings, *, script_only=False, save=False, latest_narration=False):
    path, output = read(target, settings, script_only, save, latest_narration=latest_narration)
    if script_only:
        return output
    if output:
        return f"audio/{output.name}\n"
    return f"読み上げを開始しました ({path.parent.name}/{path.name})。\n"
