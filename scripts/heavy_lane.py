"""The Python form of scripts/heavy-lane.sh.

A script that runs a daemon fixture calls take() first. Outside the lane
it runs itself again in it through the slot helper (built first, cached),
with the same interpreter flags and arguments; under the helper
(HEAVYSLOT_LANE) or with HEAVY_CHECK_PARALLEL=1 it goes on at once. The
caller loads this file by path, so it also works under python3 -I.
"""
import os
import subprocess
import sys
from pathlib import Path


def take(lane='heavy'):
    mark = os.environ.get('HEAVYSLOT_LANE')
    if mark in ('heavy', lane) or os.environ.get('HEAVY_CHECK_PARALLEL') == '1':
        return
    repo = Path(__file__).resolve().parents[1]
    subprocess.run([str(repo / 'scripts/go-check.sh'), 'build', '-o', 'bin/heavyslot', './scripts/heavyslot'], cwd=repo, check=True)
    helper = str(repo / 'bin/heavyslot')
    flags = ['-I'] if sys.flags.isolated else []
    target = Path(sys.argv[0]).name
    os.execv(helper, [helper, '-target', target, '-lane', lane, '--', sys.executable, *flags, *sys.argv])
