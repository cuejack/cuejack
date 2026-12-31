# Test environment: targets and scripts in a lane

## Purpose

How the iOS make targets and the scripts that boot a simulator, build
the iOS app or run a daemon fixture take their lane, and how a simulator
script cleans up. Part of the testenv module; its purpose, other rules and
code map are in testenv.md; the lanes themselves are in testenv-lanes.md.

## Rules

- testenv.R16: A script that boots a simulator, builds or installs an app,
  runs a browser check or runs a daemon fixture takes its lane itself, so a
  direct run is no way around it: it sources `scripts/heavy-lane.sh` first (in
  Python it calls `scripts/heavy_lane.py`), as `scripts/menubar-shots.sh` and
  `scripts/smoke.py` do. `scripts/check-lanes.py` (in `make check`) refuses a
  script that names such a tool and does not.
- testenv.R70: `make menubar-shots` runs the nine browser checks of the menu bar's
  page, with their pictures, beside each other: 60 to 75 s in the light lane, 85 s of
  CPU. Run it for a change under `internal/menubar/` (not `appkit/`); the Go code of
  other packages also shapes the models. It passes on
  its line `menubar-shots: passed`, which needs a pass of each fixture's test by name and
  of each `*render.cjs` in the directory. The browser is the machine's: the script takes
  playwright-core and a chrome-headless-shell from `~/.cache/cuejack-page-checks`, in
  the version that it names, or both from `PLAYWRIGHT_CORE` and `CHROME_HEADLESS`.
  Without them it prints `menubar-shots: not run:` with the command that installs
  them; the gate then passes, with a line `NOT PROVEN: …` before its last one. Tests:
  `gate-test.sh`.

## Code map

- `Makefile` (`SLOT`, `LIGHT_SLOT`, `HOLD`, `LANE`, `URGENT`, `help`): which target takes which lane (testenv.R16, R22).
- `scripts/heavy-lane.sh`, `heavy_lane.py`, `check-lanes.py`: a script that takes its lane itself, and the check (testenv.R16).
