"""Refuse code that ends processes by name.

Several agents run checks on one machine: a script or test helper that
ends processes by name or command line (pkill, killall, a kill of what
pgrep found) also ends other agents' runs. Scripts and test helpers end
only their own process group or a process they recorded.
This scans the tracked files outside docs and prints each line that names
pkill or killall, or that kills what pgrep found. Exit 1 if any.

    python3 scripts/check-signals.py [ROOT]
"""
from pathlib import Path
import re
import subprocess
import sys

PATTERN = re.compile(r"\b(pkill|killall)\b|\bkill\b.*\bpgrep\b|\bpgrep\b.*\|\s*xargs\s+kill\b")
# Files that may name the tools: this check and its test, and the
# executor's process rule, which forbids them in agent-facing text.
ALLOWED = {"scripts/check-signals.py", "scripts/check-signals-test.py", "internal/executor/processrule.go"}
SKIPPED_DIRS = ("docs/", "_references/")


def offenders(root):
    files = subprocess.run(["git", "-C", str(root), "ls-files", "-z"], capture_output=True, check=True).stdout
    found = []
    for name in files.decode().split("\0"):
        if not name or name in ALLOWED or name.startswith(SKIPPED_DIRS) or name.endswith(".md"):
            continue
        path = Path(root) / name
        try:
            text = path.read_text(errors="replace")
        except (OSError, UnicodeDecodeError):
            continue
        for number, line in enumerate(text.splitlines(), 1):
            if PATTERN.search(line):
                found.append(f"{name}:{number}: {line.strip()}")
    return found


def main():
    root = sys.argv[1] if len(sys.argv) > 1 else "."
    found = offenders(root)
    for line in found:
        print(line)
    if found:
        print("check-signals: end only your own process group or a recorded process, never by name (testenv.R27)")
        sys.exit(1)
    print("check-signals: passed")


if __name__ == "__main__":
    main()
