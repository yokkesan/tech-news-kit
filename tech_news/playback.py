"""Run one cancellable macOS news playback per workspace."""

import os
import stat
import subprocess
import sys
import tempfile
from contextlib import ExitStack
from time import monotonic, sleep

from . import common, speech
from .common import NewsError, atomic_new, locked, project_dir

PLAYER = "/usr/bin/afplay"
POLL_INTERVAL = 0.1
PLAYBACK_TIMEOUT = 900
STOP_TIMEOUT = 6


def state_directory():
    directory = project_dir(".work", create=True) / "playback"
    directory.mkdir(mode=0o700, exist_ok=True)
    info = directory.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
        raise NewsError("読み上げの管理ディレクトリは自分だけがアクセスできるディレクトリにしてください。")
    return directory


def start(script, voice, rate):
    directory = state_directory()
    with locked(directory / "commands.lock"), ExitStack() as resources:
        try:
            lease = resources.enter_context(locked(directory / "active.lock", nonblocking=True))
        except BlockingIOError as exc:
            raise NewsError("すでにニュースを読み上げています。停止するには tech-news-stop を実行してください。") from exc

        (directory / "stop").unlink(missing_ok=True)
        (directory / "speech.aiff").unlink(missing_ok=True)
        with tempfile.TemporaryFile() as text:
            text.write(script.encode("utf-8"))
            text.seek(0)
            flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW | os.O_NONBLOCK
            fd = os.open(directory / "error.log", flags, 0o600)
            with os.fdopen(fd, "wb") as errors:
                # The worker takes over the open lock and has no connection to the caller's terminal.
                subprocess.Popen([sys.executable, "-m", "tech_news.playback", str(lease), voice, str(rate)],
                                 cwd=common.ROOT, stdin=text, stdout=subprocess.DEVNULL, stderr=errors,
                                 start_new_session=True, pass_fds=(lease,))


def active(directory):
    try:
        with locked(directory / "active.lock", nonblocking=True):
            return False
    except BlockingIOError:
        return True


def stop():
    directory = state_directory()
    request = directory / "stop"
    with locked(directory / "commands.lock"):
        if not active(directory):
            request.unlink(missing_ok=True)
            return False
        atomic_new(request, b"", replace=True)
        deadline = monotonic() + STOP_TIMEOUT
        while active(directory):
            if monotonic() >= deadline:
                raise NewsError("読み上げの停止を確認できませんでした。.work/playback/error.log を確認してください。")
            sleep(POLL_INTERVAL)
        request.unlink(missing_ok=True)
        return True



def stop_message():
    return "ニュースの読み上げを停止しました" if stop() else "再生中のニュースはありません"


def run_native(command, request, lease, *, stdin=subprocess.DEVNULL):
    if request.exists():
        return False
    # A child also holds the lease, so even an unexpected worker exit cannot allow overlapping playback.
    with subprocess.Popen(command, stdin=stdin, pass_fds=(lease,)) as child:
        deadline = monotonic() + PLAYBACK_TIMEOUT
        try:
            while not request.exists():
                try:
                    status = child.wait(timeout=POLL_INTERVAL)
                except subprocess.TimeoutExpired:
                    if monotonic() >= deadline:
                        raise NewsError(f"{os.path.basename(command[0])} がタイムアウトしました。")
                else:
                    if status:
                        raise NewsError(f"{os.path.basename(command[0])} が終了コード {status} で失敗しました。")
                    return True
        finally:
            # Only this worker can reap its own child. A live child PID cannot be reassigned.
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
    return False


def worker(lease, voice, rate):
    directory = state_directory()
    request = directory / "stop"
    draft = directory / "speech.aiff"
    try:
        if not run_native(speech.say_command(voice, rate) + ["-o", str(draft)], request, lease, stdin=sys.stdin):
            return
        if not speech.valid_audio(draft):
            raise NewsError("macOSから有効な音声データを取得できませんでした。実行環境と日本語音声を確認してください。")
        run_native([PLAYER, str(draft)], request, lease)
    finally:
        draft.unlink(missing_ok=True)
        request.unlink(missing_ok=True)


if __name__ == "__main__":
    try:
        worker(int(sys.argv[1]), sys.argv[2], int(sys.argv[3]))
    except (NewsError, OSError) as exc:
        print(f"tech-news-kit: {exc}", file=sys.stderr)
        raise SystemExit(1)
