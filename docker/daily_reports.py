"""Run the existing report CLI for each due collection date in Japan."""
import argparse
from datetime import date, datetime, time, timedelta
import fcntl
import json
from pathlib import Path
import sqlite3
import subprocess
import time as clock
from zoneinfo import ZoneInfo

JST = ZoneInfo("Asia/Tokyo")
EXECUTION = "refs/heads/report-submissions"
SNAPSHOT = "refs/remotes/origin/report-submissions"


def run(root, *args, capture=False):
    return subprocess.run(
        args, cwd=root, check=True, text=True, stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE if capture else None,
        timeout=1800 if args[0] == "tech-news" else 120,
    ).stdout


def process_due(root, state, first_day, last_day):
    run(root, "git", "fetch", "--no-tags", "origin", f"{EXECUTION}:{SNAPSHOT}")
    ancestry = subprocess.run(
        ["git", "merge-base", "--is-ancestor", "HEAD", SNAPSHOT],
        cwd=root, stdin=subprocess.DEVNULL, timeout=30,
    )
    if ancestry.returncode == 0:
        run(root, "git", "-c", "core.hooksPath=/dev/null", "merge", "--ff-only", SNAPSHOT)
    elif ancestry.returncode != 1:
        ancestry.check_returncode()
    paths = run(root, "git", "ls-tree", "--name-only", f"{SNAPSHOT}:data", capture=True)
    snapshots = set(paths.splitlines())
    completed = {row[0] for row in state.execute("SELECT day FROM completed")}
    for ordinal in range(first_day.toordinal(), last_day.toordinal() + 1):
        day = date.fromordinal(ordinal).isoformat()
        if day in completed or f"{day}.json" not in snapshots:
            continue
        print(f"{day} JST: 生成を開始します。", flush=True)
        output = run(
            root, "tech-news", "generate-batch", "--date", day, "--result-json", capture=True,
        )
        result = json.loads(output)
        if not result["saved"]:
            print(f"{day} JST: 処理できる収集データを待っています。", flush=True)
            continue
        print(f"{day} JST: {result['report']} を保存・同期済みです。", flush=True)
        with state:
            state.execute("INSERT INTO completed VALUES (?)", (day,))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--state", type=Path, required=True)
    parser.add_argument("--start-time", type=time.fromisoformat, default=time(6))
    parser.add_argument("--first-day", type=date.fromisoformat)
    parser.add_argument("--poll-seconds", type=int, default=300)
    parser.add_argument("--once", action="store_true")
    args = parser.parse_args()
    if args.start_time.tzinfo is not None or args.poll_seconds < 1:
        parser.error("JSTの時刻（オフセットなし）と正の確認間隔を指定してください。")

    args.state.mkdir(parents=True, exist_ok=True)
    with (args.state / "scheduler.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with sqlite3.connect(args.state / "scheduler.sqlite3") as state:
            state.execute("CREATE TABLE IF NOT EXISTS schedule (first_day TEXT)")
            state.execute("CREATE TABLE IF NOT EXISTS completed (day TEXT PRIMARY KEY)")
            row = state.execute("SELECT first_day FROM schedule").fetchone()
            first_day = date.fromisoformat(row[0]) if row else (
                args.first_day or datetime.now(JST).date()
            )
            if row is None:
                with state:
                    state.execute("INSERT INTO schedule VALUES (?)", (first_day.isoformat(),))
            while True:
                now = datetime.now(JST)
                last_day = now.date() - timedelta(days=now.time() < args.start_time)
                try:
                    if first_day <= last_day:
                        process_due(args.root, state, first_day, last_day)
                except subprocess.CalledProcessError as error:
                    print(f"定期処理を再試行します（終了コード {error.returncode}）。", flush=True)
                    if args.once:
                        return 1
                except subprocess.TimeoutExpired:
                    print("定期処理がタイムアウトしました。次回再試行します。", flush=True)
                    if args.once:
                        return 1
                if args.once:
                    return 0
                clock.sleep(args.poll_seconds)


if __name__ == "__main__":
    raise SystemExit(main())
