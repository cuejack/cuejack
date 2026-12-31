"""Refuse a costly script that does not take its lane.

A tracked script under apps/ or scripts/ (not scripts/research) that boots
or drives a simulator (simctl), builds the iOS app (xcodebuild) or starts
the daemon fixture (contract_fixture) must take a lane itself: source
scripts/heavy-lane.sh, or call heavy_lane.take() from Python. A direct run
then cannot go around the slot. Only a script without simctl and xcodebuild
may take the light lane (slot_lane=light). Prints each script that does
not; exit 1 if any.

    python3 scripts/check-lanes.py [ROOT]
"""
import re
import subprocess
import sys
from pathlib import Path

HEAVY = re.compile(r"\bsimctl\b|\bxcodebuild\b|\bcontract_fixture\b")
TAKES = re.compile(r"heavy-lane\.sh|heavy_lane\b")
HEAVY_TOOLS = re.compile(r"\bsimctl\b|\bxcodebuild\b")
LIGHT = re.compile(r"^slot_lane=light$", re.M)
# The checks and their tests name the tools in fixtures.
ALLOWED = {"scripts/check-lanes.py", "scripts/check-lanes-test.py", "scripts/check-signals-test.py",
           "scripts/heavy-lane.sh", "scripts/heavy_lane.py"}


def offenders(root):
    files = subprocess.run(["git", "-C", str(root), "ls-files", "-z", "apps", "scripts"], capture_output=True, check=True).stdout
    found = []
    for name in files.decode().split("\0"):
        if not name.endswith((".sh", ".py")) or name in ALLOWED or name.startswith("scripts/research/"):
            continue
        text = (Path(root) / name).read_text(errors="replace")
        if HEAVY.search(text) and not TAKES.search(text):
            found.append((name, "drives a simulator, the iOS build or the daemon fixture without taking a lane"))
        elif HEAVY_TOOLS.search(text) and LIGHT.search(text):
            found.append((name, "runs simctl or xcodebuild in the light lane"))
    return found


def main():
    found = offenders(sys.argv[1] if len(sys.argv) > 1 else ".")
    for name, why in found:
        print(f"{name}: {why}")
    if found:
        print("check-lanes: source scripts/heavy-lane.sh first (Python: heavy_lane.take()) (testenv.R16); simctl and xcodebuild take the heavy lane (testenv.R22)")
        sys.exit(1)
    print("check-lanes: passed")


if __name__ == "__main__":
    main()
