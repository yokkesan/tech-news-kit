"""Compatibility launcher for the shared Go CLI."""

import os
import sys
from pathlib import Path


def main():
    executable = Path.cwd() / ".work" / "bin" / "tech-news"
    try:
        os.execv(executable, [str(executable), *sys.argv[1:]])
    except OSError as exc:
        print(f"tech-news-kit: Go CLIを実行できません。リポジトリのルートでビルドしてください ({exc.strerror})。",
              file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
