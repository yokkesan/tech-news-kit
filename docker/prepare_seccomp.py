"""Prepare the Docker profile required by the nested read-only Codex sandbox."""
import hashlib
import json
from pathlib import Path
from urllib.request import urlopen

REVISION = "8c7b0d245fcc96dcb12ded02e1c2a976933cda90"
SOURCE = f"https://raw.githubusercontent.com/moby/profiles/{REVISION}/seccomp/default.json"
SHA256 = "3320527d4568265ac97a077609b1bfd4cfd0d789eeb9239b7e094b1526675406"
CLONE_NEWUSER = 0x10000000


def main():
    with urlopen(SOURCE, timeout=30) as response:
        source = response.read(64 * 1024)
    if hashlib.sha256(source).hexdigest() != SHA256:
        raise SystemExit("Dockerのseccompプロファイルの検証に失敗しました。")
    profile = json.loads(source)
    profile["syscalls"].extend([
        {
            "names": ["clone", "unshare"],
            "action": "SCMP_ACT_ALLOW",
            "args": [{
                "index": 0,
                "value": CLONE_NEWUSER,
                "valueTwo": CLONE_NEWUSER,
                "op": "SCMP_CMP_MASKED_EQ",
            }],
        },
        {
            "names": ["mount", "umount2", "pivot_root"],
            "action": "SCMP_ACT_ALLOW",
        },
    ])
    output = Path(__file__).resolve().parents[1] / ".work" / "codex-seccomp.json"
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(profile, indent=2) + "\n", encoding="utf-8")
    print(output)


if __name__ == "__main__":
    main()
