"""Manual command entry points shared by the two Codex skills."""

import argparse
import json
import re
import subprocess
import sys
from datetime import datetime
from uuid import uuid4

from . import collect, report, speech
from .common import JST, NewsError, atomic_new, direct_file, integer, project_dir, read_json, settings

WORK_FILE = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}\.json")


def arguments(argv):
    parser = argparse.ArgumentParser(prog="python3 -m tech_news")
    commands = parser.add_subparsers(dest="command", required=True)
    download = commands.add_parser("collect", help="情報源から候補と取得状況を収集")
    download.add_argument("--hours", type=int, help="対象期間（JST現在からの時間数）")
    download.add_argument("--source", action="append", help="指定した有効な情報源だけ取得。複数指定可能")
    publish = commands.add_parser("report", help="一次情報を確認した記事からレポートを保存")
    publish.add_argument("--collection", required=True, help=".work/ 内の収集結果のファイル名")
    publish.add_argument("--verified", required=True, help=".work/ 内の確認済み入力のファイル名")
    playback = commands.add_parser("read", help="指定のレポート、または最新のレポートを読み上げ")
    playback.add_argument("report", nargs="?", help="reports/ 内のレポート名")
    modes = playback.add_mutually_exclusive_group()
    modes.add_argument("--script-only", action="store_true", help="原稿を標準出力に表示")
    modes.add_argument("--save-audio", action="store_true", help="再生に代えてaudio/へAIFFを保存")
    return parser.parse_args(argv)


def main(argv=None):
    args = arguments(argv)
    try:
        cfg = settings()
        now = datetime.now(JST)
        if args.command == "collect":
            hours = integer(cfg["lookback_hours"] if args.hours is None else args.hours, 1, 720, "hours")
            entries = collect.sources(cfg)
            if args.source:
                unknown = set(args.source) - {item["id"] for item in entries if item["enabled"]}
                if unknown:
                    raise NewsError("未登録または無効な情報源が指定されています。")
                entries = [item for item in entries if item["id"] in args.source]
            if not any(item["enabled"] for item in entries):
                raise NewsError("有効な情報源がありません。")
            workspace = project_dir(".work", create=True)
            result = collect.collect(entries, cfg, now, hours)
            filename = f"collect-{uuid4().hex}.json"
            atomic_new(workspace / filename, (json.dumps(result, ensure_ascii=False, indent=2) + "\n").encode())
            print(f".work/{filename}")
            for item in result["sources"]:
                print(f"{item['id']}\t{item['status']}\t{len(item['candidates'])}\t{item['detail']}", file=sys.stderr)
        elif args.command == "report":
            workspace = project_dir(".work")
            collection = read_json(direct_file(workspace, args.collection, WORK_FILE))
            verified = read_json(direct_file(workspace, args.verified, WORK_FILE))
            path, count = report.create_report(collection, verified, cfg, now)
            print(f"reports/{path.name} ({count} 件)")
        else:
            path, output = speech.read(args.report, cfg["speech"], args.script_only, args.save_audio)
            if args.script_only:
                print(output, end="")
            elif output:
                print(f"audio/{output.name}")
            else:
                print(f"再生の処理を終了しました (reports/{path.name})。")
        return 0
    except (NewsError, OSError, ValueError, subprocess.SubprocessError) as exc:
        if isinstance(exc, NewsError):
            detail = str(exc)
        elif isinstance(exc, json.JSONDecodeError):
            detail = f"JSON形式のエラー ({exc.lineno}行 {exc.colno}列)"
        elif isinstance(exc, OSError):
            detail = exc.strerror or type(exc).__name__
        else:
            detail = type(exc).__name__
        print(f"tech-news-kit: {detail}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
