"""Run make check's script tests, and check their list (CHECK_SCRIPTS).

    python3 scripts/affected.py --run-check-scripts

runs every script test of CHECK_SCRIPTS in order; it stops at the first that
fails. CHECK_SCRIPTS is the one list of the script tests of check.

    python3 scripts/affected.py --check-declared [MAKEFILE]

fails when `make -n check` (the commands as make expands them, includes and
variables too) names a script test outside CHECK_SCRIPTS or does not run the
list, when a declared path is not what it says (an entry ending in "/" a
directory, any other a file), or when an include of MAKEFILE is unclear.
"""
import argparse
import json
import os
import re
import subprocess
import sys

# The script tests of make check, in their order (testenv.R56): the one
# list that make check runs. "reads": the files that a slower test reads, an
# entry ending in "/" a directory; None for one of a second or two. "macos":
# only on macOS. A .py test runs with this Python, any other directly.
CHECK_SCRIPTS = [
    {"script": "scripts/check-signals-test.py", "reads": None},
    {"script": "scripts/check-lanes-test.py", "reads": None},
    {"script": "scripts/notices-test.py", "reads": None},
    # claude plugin validate and test of the two plugin directories, each with
    # the modules of shared/; their tests import only those files.
    {"script": "scripts/plugin-test.sh", "reads": [
        "scripts/plugin-test.sh", "integrations/claude-code/plugin/", "integrations/claude-code/notices/",
        "integrations/claude-code/shared/"]},
]
SELECTABLE = [c["script"] for c in CHECK_SCRIPTS if c["reads"] is not None]
# A script test's name in make's commands.
SCRIPT_TEST = re.compile(r"[\w./-]+(?:-test\.sh|-test\.py|_test\.py)\b")
INCLUDE = re.compile(r"^\s*-?s?include\s+(.*)$")
# A child of --run-check-scripts: the slowest took 67 s; make check's
# hold bound (15m) ends the whole group before.
CHECK_TIMEOUT = 600
# Make's inputs that a caller can inherit; --check-declared clears them.
MAKE_INPUTS = ["MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "GNUMAKEFLAGS", "MAKELEVEL", "MAKEFILES"]
# Every child has a bound.
TIMEOUT = 120
SHOWN = 10


def run(args):
    out = subprocess.run(args, capture_output=True, timeout=TIMEOUT)
    if out.returncode != 0:
        sys.exit(f"affected: {' '.join(args)} exited {out.returncode}: {out.stderr.decode(errors='replace').strip()}")
    return out.stdout.decode()


def includes(root, makefile="Makefile"):
    """The makefiles that makefile includes, also through each other, each
    as git spells it (relative to the repository root, where make runs and
    resolves an include; ./x is x), and the includes that are unclear: a
    variable or a pattern, an absolute path, a path with a .. component
    (whether make finds it depends on directories outside the change), or
    one that is not a file there (make would search its include
    directories)."""
    found, unclear, todo = [], [], [makefile]
    while todo:
        name = todo.pop()
        path = os.path.join(root, name)
        if not os.path.isfile(path):
            unclear.append(f"{name}: not a file")
            continue
        for line in open(path).read().splitlines():
            match = INCLUDE.match(line)
            if not match:
                continue
            for word in match[1].split("#")[0].split():
                if any(c in word for c in "$%*?["):
                    unclear.append(f"{name}: include {word}")
                    continue
                if os.path.isabs(word) or ".." in word.split("/"):
                    unclear.append(f"{name}: include {word}: absolute or with ..")
                    continue
                rel = os.path.normpath(word)
                if rel not in found and rel != os.path.normpath(makefile):
                    found.append(rel)
                    todo.append(rel)
    return found, unclear


def run_check_scripts(root, skip_file):
    """make check's script tests, in order, without those skip_file names."""
    skipped = []
    if skip_file is not None:
        try:
            skipped = open(skip_file).read().split()
        except OSError as err:
            sys.exit(f"check: cannot read the list of script tests to skip: {err}")
        unknown = [n for n in skipped if n not in SELECTABLE]
        if unknown:
            sys.exit(f"check: asked to skip what is no selectable script test: {' '.join(unknown)}")
    for c in CHECK_SCRIPTS:
        name = c["script"]
        if name in skipped:
            print(f"check: {name} not run: no file it reads changed", flush=True)
            continue
        if c.get("macos") and sys.platform != "darwin":
            print(f"check: {name} not run: it needs macOS", flush=True)
            continue
        cmd = [sys.executable, name] if name.endswith(".py") else [os.path.join(".", name)]
        try:
            status = subprocess.run(cmd, cwd=root, timeout=CHECK_TIMEOUT).returncode
        except subprocess.TimeoutExpired:
            sys.exit(f"check: {name} did not end in {CHECK_TIMEOUT} s")
        if status != 0:
            sys.exit(f"check: {name} failed (exit {status})")


def check_declared(makefile, root):
    """What is wrong with CHECK_SCRIPTS against the Makefile."""
    errors = []
    names = [c["script"] for c in CHECK_SCRIPTS]
    for name in sorted({n for n in names if names.count(n) > 1}):
        errors.append(f"{name}: listed twice")
    for c in CHECK_SCRIPTS:
        name = c["script"]
        if not os.path.isfile(os.path.join(root, name)):
            errors.append(f"{name}: not a file")
        if c["reads"] is None:
            continue
        if name not in c["reads"]:
            errors.append(f"{name}: its declaration does not cover the script itself")
        for entry in c["reads"]:
            path = os.path.join(root, entry)
            if entry.endswith("/") and not os.path.isdir(path):
                errors.append(f"{name}: declares {entry}, which is no directory")
            elif not entry.endswith("/") and not os.path.isfile(path):
                errors.append(f"{name}: declares {entry}, which is no file (a directory ends with /)")
    _, unclear = includes(root, os.path.relpath(makefile, root))
    errors += [f"an unclear include: {u}" for u in unclear]
    env = {k: v for k, v in os.environ.items() if k not in MAKE_INPUTS}
    for target, want in (
        ("check", "affected.py --run-check-scripts;"),
    ):
        out = subprocess.run(["make", "-n", "--no-print-directory", "-f", makefile, target], cwd=root, env=env,
                             capture_output=True, text=True, timeout=TIMEOUT)
        if out.returncode != 0:
            errors.append(f"make -n {target} failed: {out.stderr.strip()[-500:]}")
            continue
        if want not in out.stdout:
            errors.append(f"make {target} does not run the list: no '{want}'")
        if target == "check" and "--skip" in out.stdout:
            errors.append("make check takes a list of script tests to skip")
        for name in sorted(set(SCRIPT_TEST.findall(out.stdout))):
            errors.append(f"{name}: a script test that make {target} runs outside CHECK_SCRIPTS")
    return errors


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--skip")
    parser.add_argument("--check-declared", nargs="?", const="Makefile", metavar="MAKEFILE")
    parser.add_argument("--run-check-scripts", action="store_true")
    args = parser.parse_args()
    if args.run_check_scripts:
        run_check_scripts(os.path.dirname(os.path.dirname(os.path.realpath(__file__))), args.skip)
        return
    root = os.path.realpath(run(["git", "rev-parse", "--show-toplevel"]).strip())
    os.chdir(root)
    if args.check_declared:
        errors = check_declared(args.check_declared, root)
        for error in errors:
            print(f"affected: {error}", file=sys.stderr)
        if errors:
            sys.exit(1)
        print(f"affected: every script test of make check is in CHECK_SCRIPTS ({len(SELECTABLE)} selectable, "
              f"{len(CHECK_SCRIPTS) - len(SELECTABLE)} always)")
        return
    parser.error("give --run-check-scripts or --check-declared")


if __name__ == "__main__":
    main()
