"""Render a user-owned macOS LaunchAgent without installing it."""

import os
import plistlib
import shutil
import sys
from pathlib import Path

from . import common
from .common import NewsError, integer, project_dir
from .snapshots import automation

LABEL = "local.tech-news-kit.generate"


def launch_agent(hour, minute, cfg):
    integer(hour, 0, 23, "hour")
    integer(minute, 0, 59, "minute")
    codex = shutil.which("codex")
    if not codex:
        raise NewsError("PATH上のCodex CLIを確認してください。")
    # Keep the directory containing the command name, even when codex is a symlink.
    codex_bin = str(Path(codex).absolute().parent)
    path = os.pathsep.join(dict.fromkeys([codex_bin, "/usr/bin", "/bin", "/usr/sbin", "/sbin"]))
    workspace = project_dir(".work", create=True)
    interval = automation(cfg)["delay_retry_minutes"]
    return plistlib.dumps({
        "Label": LABEL,
        "ProgramArguments": [str(Path(sys.executable).absolute()), "-m", "tech_news", "generate-batch",
                             "--scheduled-after", f"{hour:02}:{minute:02}"],
        "WorkingDirectory": str(common.ROOT),
        "EnvironmentVariables": {"PATH": path},
        "StartCalendarInterval": {"Hour": hour, "Minute": minute},
        "StartInterval": interval * 60,
        "StandardOutPath": str(workspace / "news-batch.out.log"),
        "StandardErrorPath": str(workspace / "news-batch.err.log"),
    })
