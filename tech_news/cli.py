"""Python CLI used to verify migration behavior before switching entry points."""

import argparse
import json
import re
import subprocess
import sys
from datetime import date, datetime
from pathlib import Path
from uuid import uuid4

from . import batch, collect, editor, playback, report, report_git, snapshots, speech
from .common import JST, NewsError, atomic_new, direct_file, integer, project_dir, read_json, read_text, settings

WORK_FILE = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}\.json")


def collection_day(value):
    try:
        if date.fromisoformat(value).isoformat() == value:
            return value
    except ValueError:
        pass
    raise argparse.ArgumentTypeError("収集日を YYYY-MM-DD 形式で指定してください。")


def arguments(argv):
    parser = argparse.ArgumentParser(prog="python3 -m tech_news")
    commands = parser.add_subparsers(dest="command", required=True)
    download = commands.add_parser("collect", help="情報源から候補と取得状況を収集")
    download.add_argument("--hours", type=int, help="対象期間（JST現在からの時間数）")
    download.add_argument("--source", action="append", help="指定した有効な情報源だけ取得。複数指定可能")
    publish = commands.add_parser("report", help="一次情報を確認した記事からレポートを保存")
    publish.add_argument("--collection", required=True, help=".work/ 内の収集結果のファイル名")
    publish.add_argument("--verified", required=True, help=".work/ 内の確認済み入力のファイル名")
    view = commands.add_parser("view", help="保存済みレポートを標準出力に表示")
    view.add_argument("target", nargs="?", help="生成日 (YYYY-MM-DD) または reports/ 内のファイル名")
    reading = commands.add_parser("read", help="指定のレポート、または最新のレポートを読み上げ")
    reading.add_argument("report", nargs="?", help="reports/ のレポート名または narration/ の原稿名")
    reading.add_argument("--latest-narration", action="store_true", help="最新の生成済み原稿を選ぶ")
    modes = reading.add_mutually_exclusive_group()
    modes.add_argument("--script-only", action="store_true", help="原稿を標準出力に表示")
    modes.add_argument("--save-audio", action="store_true", help="再生に代えてaudio/へAIFFを保存")
    commands.add_parser("stop", help="このワークスペースで実行中のニュース読み上げを停止")
    daily = commands.add_parser("collect-batch", help="GitHub保存用の日次データを作成")
    daily.add_argument("--output-dir", type=Path, required=True)
    store = commands.add_parser("save-batch", help="受け渡しデータを検証して日次JSONに保存")
    store.add_argument("--input-dir", type=Path, required=True)
    store.add_argument("--output-dir", type=Path, required=True)
    store.add_argument("--summary-dir", type=Path, help="収集サマリーの保存先")
    commands.add_parser("data-branch", help="設定された収集データブランチの名前を表示")
    generate = commands.add_parser("generate-batch", help="収集データからレポートと読み上げ原稿を手動で作成")
    generate.add_argument("--date", type=collection_day)
    generate.add_argument("--result-json", action="store_true")
    commands.add_parser("sync", help="実行ブランチへ変更を取り込み、保留分をpush")
    validate = commands.add_parser("validate-report-merge", help="レポートのみのGit差分を検証")
    validate.add_argument("--base", required=True)
    validate.add_argument("--tree", required=True)
    validate.add_argument("--reports-only", action="store_true")
    web = commands.add_parser("web", help="ローカルWebエディターを起動")
    web.add_argument("--port", type=int, default=8787)
    args = parser.parse_args(argv)
    if args.command == "web" and not 1 <= args.port <= 65535:
        web.error("ポートには 1〜65535 を指定してください。")
    if args.command == "validate-report-merge" and not all(
        report_git.OBJECT_ID.fullmatch(value) for value in (args.base, args.tree)
    ):
        validate.error("変更前後のGitオブジェクトIDを指定してください。")
    if args.command == "read" and args.latest_narration and args.report:
        reading.error("--latest-narration とファイル名は同時に指定できません。")
    return args


def main(argv=None):
    args = arguments(argv)
    try:
        if args.command == "validate-report-merge":
            report_git.validate_merge(args.base, args.tree, args.reports_only)
            return 0
        if args.command not in {"data-branch", "collect-batch", "save-batch"}:
            report_git.execution_branch()
        if args.command == "web":
            editor.serve(args.port)
            return 0
        if args.command == "view":
            target = args.target
            day = None
            if target and re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", target):
                try:
                    day = date.fromisoformat(target)
                except ValueError as exc:
                    raise NewsError("実在する生成日を YYYY-MM-DD 形式で指定してください。") from exc
                target = None
            path = report.saved_path(target, day=day)
            if path is None:
                prefix = f"{day.isoformat()} の" if day is not None else ""
                raise NewsError(f"{prefix}保存済みレポートがありません。")
            sys.stdout.buffer.write(read_text(path).encode("utf-8"))
            return 0
        if args.command == "stop":
            print(playback.stop_message())
            return 0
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
            with report_git.report_changes(cfg) as queue:
                path, count = report.create_report(collection, verified, cfg, now)
                queue(path)
            print(f"reports/{path.name} ({count} 件)")
        elif args.command == "read":
            print(speech.read_output(
                args.report, cfg["speech"], script_only=args.script_only,
                save=args.save_audio, latest_narration=args.latest_narration,
            ), end="")
        elif args.command == "data-branch":
            snapshots.automation(cfg)
            print(snapshots.DATA_BRANCH)
        elif args.command == "collect-batch":
            snapshots.automation(cfg)
            path, healthy = snapshots.write_daily(args.output_dir, cfg, now)
            print(path.name)
            if not healthy:
                print("全情報源で取得できませんでした。日次JSONに今回の取得状況を保存しました。", file=sys.stderr)
                return 3
        elif args.command == "save-batch":
            attempt = snapshots.read_handoff(args.input_dir, cfg, now)
            path, healthy = snapshots.store_daily(args.output_dir, attempt, cfg, summary_dir=args.summary_dir)
            print(path.name)
            return 0 if healthy else 3
        elif args.command == "sync":
            with report_git.report_changes(cfg, sync=True):
                pass
            print("実行専用ブランチを同期しました。")
        elif args.command == "generate-batch":
            with report_git.report_changes(cfg) as queue:
                path, narration, created = batch.generate(cfg, now, day=args.date, on_saved=queue)
            if args.result_json:
                print(json.dumps({"saved": True, "created": created, "report": path.name}))
                return 0
            prefix = "生成しました" if created else "処理済みデータを使用しました"
            print(f"{prefix} (reports/{path.name}, narration/{narration.name})。")
        return 0
    except batch.BatchDeferred as exc:
        if getattr(args, "result_json", False):
            print(json.dumps({"saved": False}))
        else:
            print(f"tech-news-kit: {exc}")
        return 0
    except (batch.AuthenticationError, batch.UsageLimitError) as exc:
        print(f"tech-news-kit: {exc}", file=sys.stderr)
        return 10 if isinstance(exc, batch.AuthenticationError) else 11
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
