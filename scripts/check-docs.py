"""Check the small, explicit module map without a YAML dependency."""
from pathlib import Path
import re
import subprocess
import sys

from source_comments import SUFFIXES, comments

# An optional argument names another root.
root = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).resolve().parents[1]
modules = {}
module = section = None
for line in (root / "docs/map.yml").read_text().splitlines():
    if not line or line.startswith("#") or line == "modules:":
        continue
    match = re.fullmatch(r"  ([a-z-]+):", line)
    if match:
        module = match[1]
        assert module not in modules, f"duplicate module: {module}"
        modules[module] = {"files": [], "tests": []}
        section = None
    elif match := re.fullmatch(r"    prefix: ([a-z]+)", line):
        modules[module]["prefix"] = match[1]
    elif match := re.fullmatch(r"    doc: (\S+)", line):
        modules[module]["doc"] = match[1]
    elif match := re.fullmatch(r"    (files|tests):", line):
        section = match[1]
    elif match := re.fullmatch(r"      - (\S+)", line):
        assert section, f"missing section: {line}"
        modules[module][section].append(match[1])
    else:
        raise ValueError(f"unsupported map line: {line}")

owned = []
all_rules = []
for name, entry in modules.items():
    doc = root / entry["doc"]
    body = doc.read_text()
    assert doc.stat().st_size <= 16384, f"oversized: {doc}"
    for heading in ("## Purpose", "## Rules", "## Code map"):
        assert heading in body, f"missing {heading}: {doc}"
    rules = re.findall(r"^- ([a-z]+\.R\d+):", body, re.MULTILINE)
    assert rules and len(rules) == len(set(rules)), f"missing/duplicate rules: {doc}"
    prefix = entry.get("prefix", name)
    assert all(rule.startswith(prefix + ".R") for rule in rules), f"rule prefix: {doc}"
    all_rules.extend(rules)
    for path in entry["files"] + entry["tests"]:
        assert (root / path).is_file(), f"missing mapped path: {path}"
    tests = "\n".join((root / path).read_text() for path in entry["tests"])
    for test in re.findall(r"`(Test\w+)`", body):
        assert re.search(r"func " + test + r"\(", tests), f"missing test {test}: {doc}"
    owned.extend(entry["files"])
actual = {
    str(path.relative_to(root))
    for directory in ("cmd", "internal", "integrations")
    for path in (root / directory).rglob("*.go")
    if not path.name.endswith("_test.go")
}
assert len(owned) == len(set(owned)), "multiple module owners"
assert len(all_rules) == len(set(all_rules)), "duplicate rule IDs across pages"
docs = [entry["doc"] for entry in modules.values()]
pages = {
    str(path.relative_to(root))
    for path in (root / "docs/modules").glob("*.md")
    if path.name != "_template.md"
}
assert len(docs) == len(set(docs)), "page mapped twice"
assert set(docs) == pages, f"page map mismatch: {set(docs) ^ pages}"
assert set(owned) == actual, f"map mismatch: {set(owned) ^ actual}"

# The feature map (docs/features.md) claims every module: each table row
# under a heading is | Feature | What it does | Decision | Modules |. The
# Decision cell has one closed form (DECISION_CELL below), and each
# anchor names a heading of its file (GitHub's slug). The Modules cell
# names map.yml modules, comma-separated. Headings are ATX headings
# outside fenced code blocks.
def slug(heading):
    text = re.sub(r"[^\w\- ]", "", heading.strip().lower())
    return text.replace(" ", "-")


def headings(text):
    fence = None
    for line in text.splitlines():
        if match := re.match(r" {0,3}(`{3,}|~{3,})", line):
            mark = match[1]
            if fence is None:
                fence = mark
            elif mark[0] == fence[0] and len(mark) >= len(fence) and not line.strip()[len(mark):].strip():
                fence = None
            continue
        if fence is None and (match := re.match(r" {0,3}#{1,6}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$", line)):
            yield match[1]


def anchors(path):
    """Each heading's anchor with the heading's text."""
    seen = {}
    for heading in headings((root / path).read_text()):
        base = slug(heading)
        count = seen.get(base, 0)
        seen[base] = count + 1
        yield (base if count == 0 else f"{base}-{count}"), heading


claimed = set()
feature_problems = []
rows = 0
for number, line in enumerate((root / "docs/features.md").read_text().splitlines(), 1):
    if not line.startswith("|") or re.fullmatch(r"\|[-| :]+\|", line) or line.startswith("| Feature |"):
        continue
    cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
    where = f"docs/features.md:{number}"
    if len(cells) != 4 or not all(cells[:2]):
        feature_problems.append(f"{where}: a row has four cells: feature, what it does, decision, modules")
        continue
    rows += 1
    names = [name.strip() for name in cells[3].split(",") if name.strip()]
    if not names:
        feature_problems.append(f"{where}: no module")
    for name in names:
        if name not in modules:
            feature_problems.append(f"{where}: {name} is no module of docs/map.yml")
        claimed.add(name)
for name in modules:
    if name not in claimed:
        feature_problems.append(f"module {name} is in no row of docs/features.md")
assert not feature_problems, "the feature map does not follow:\n" + "\n".join(feature_problems)

# A code comment says what the code cannot show and carries no id: no
# rule ID (a rule is linked to its code by docs/map.yml and to its tests
# by its page's Tests line), no review finding id, no date, no
# person's name (git and the review records keep those). Standard names such
# as UTF-8, SHA-256 and P-256 are no finding ids; a date inside a file
# name is a pointer. Short plan ids (D3, T1) are not checked: they cannot
# be told from standard names (H2, P95). HISTORY_KEPT lists the dates
# that are facts of the outside world (a protocol version, a probe
# record, test data), by path and a part of the comment line.
HISTORY = {
    "rule id": re.compile(r"\b[a-z]+\.R\d+\b"),
    "review id": re.compile(
        r"\b(?!(?:UTF|SHA|UTC|GMT|ISO|RFC)-)[A-Z]{2,6}-\d+\b"
        r"|\b[A-Z][A-Z0-9]*\d[A-Z0-9]*-\d+\b"
        r"|\b[Rr]eview (?:of )?[A-Z]*\d+\w*"
    ),
    "date": re.compile(r"(?<![\w/-])\d{4}-\d\d-\d\d(?![\w/-]|\.\w)"),
}
HISTORY_KEPT = {
    # MCP protocol version.
    "internal/cli/agents.go": ("protocol 2026-07-28",),
    "internal/local/relayclient.go": ("spec 2026-07-28",),
    "internal/mcp/modern.go": ("spec 2026-07-28", "2026-07-28, basic/"),
    "internal/mcp/modern_test.go": ("a 2026-07-28 client",),
    "internal/mcp/remote.go": ("spec 2026-07-28",),
    "internal/mcp/server.go": ("spec 2026-07-28",),
    "internal/mcp/subscribe_test.go": ("spec 2026-07-28",),
    "internal/oauth/ingress_test.go": ("the 2026-07-28 era",),
    # Probe and fetch records that test data was taken from.
    "internal/acp/acptest/wakes.go": ("probe recorded (2026-10-14",),
    "internal/harness/claude/wakes.go": ("(probe, 2026-10-14)",),
    "internal/harness/claude/wakes_test.go": ("probe (2026-10-14",),
    "internal/harness/claude/usage_reports_test.go": ("shape of 2026-11-12, case 7",),
    "internal/oauth/oauth_test.go": ("client.json, 2026-10-29",),
    "internal/price/price_test.go": ("on 2026-11-18: base", "fetched on 2026-11-19"),
    # Test data, clocks and formats.
    "internal/harness/codex/limits_test.go": ("on 2026-11-01 in New York", "on 2026-03-08", "2026-10-25 01:30"),
    "internal/host/limit_test.go": ("2026-10-10 04:00 in Shanghai",),
    "internal/host/unit_test.go": ("01:30 of 2026-11-01 in New York",),
    "internal/limitsview/limitstest/limitstest.go": ("Saturday 2026-11-14 15:30 UTC", "1970-01-01"),
    "internal/limitsview/view.go": ("1970-01-01",),
    "internal/limitsview/view_test.go": ("2026-11-14 15:30 UTC", "1970-01-01"),
    "apps/ios/AppModelTests/Tests/AppModelTests/LimitsModelTests.swift": ("Saturday 2026-11-14 15:30 UTC",),
    "internal/schedule/schedule.go": ('"2006-01-02 15:04"',),
    "internal/schedule/schedule_test.go": ("on 2028-02-29",),
    "internal/task/schedules_test.go": ("2028-02-29 comes",),
    "internal/task/usage_delegation_test.go": ("2026-10-01 (2,000 tasks",),
    "apps/ios/App/Sources/Usage.swift": ('("2026-11-13")',),
    "apps/ios/AppModelTests/Sources/AppModel/Usage.swift": ('("2026-11-13")',),
}

# The comments are read with each language's syntax, so strings do not
# count.
historic = []
for directory in ("cmd", "internal", "integrations", "apps", "relay", "scripts"):
    for path in (root / directory).rglob("*"):
        if path.suffix not in SUFFIXES or not path.is_file():
            continue
        if "node_modules" in path.parts or "testdata" in path.parts:
            continue
        name = str(path.relative_to(root))
        for number, text in comments(path.read_text(), path.suffix):
            kinds = [kind for kind, pattern in HISTORY.items() if pattern.search(text)]
            if kinds and not any(part in text for part in HISTORY_KEPT.get(name, ())):
                historic.append(f"{name}:{number}: {', '.join(kinds)}: {text.strip()}")
assert not historic, "ids or history in code comments:\n" + "\n".join(historic)

# A living doc names only repo paths that exist: a single-backtick span
# without whitespace that starts with a top folder and ends in an
# extension, from the root. A run of two or more backticks (a fence line)
# opens no span. Markdown links and reference links are not read.
# Records name what was there at their time and are not read: the
# CHANGELOG and its months, the removed-docs list, the decision logs, and reviews,
# research and plans except their README; relay/README.md and the relay
# plan are read. A path with YYYY is a pattern. PATHS_KEPT lists paths
# outside this repo or removed on purpose, by doc.
TICKED = re.compile(r"(?<!`)`((?:cmd|internal|integrations|scripts|docs|apps|relay)/[\w./-]+\.[a-z]{1,5})`(?!`)")
RECORDS = {"docs/CHANGELOG.md", "docs/history.md", "docs/decisions.md", "docs/decisions-archive.md"}
RECORD_DIRS = ("docs/changelog/", "docs/reviews/", "docs/research/", "docs/plans/")
PATHS_KEPT = {
    # A file of the ACP repository.
    "docs/modules/harness-turn-usage.md": ("docs/rfds/end-turn-token-usage.mdx",),
    # A probe script removed after its run; the entry names its commit.
    "docs/experiments.md": ("scripts/research/agy-plugin/p3.py",),
}
LIVING_RECORDS = {"docs/plans/relay.md"}
living = [root / "AGENTS.md", root / "README.md", root / "relay/README.md"] + sorted((root / "docs").rglob("*.md"))
missing = []
for doc in living:
    name = str(doc.relative_to(root))
    if not doc.is_file() or name in RECORDS or (
        name.startswith(RECORD_DIRS) and doc.name != "README.md" and name not in LIVING_RECORDS
    ):
        continue
    for path in TICKED.findall(doc.read_text()):
        if "YYYY" not in path and not (root / path).exists() and path not in PATHS_KEPT.get(name, ()):
            missing.append(f"{name}: {path}")
assert not missing, "docs name paths that do not exist:\n" + "\n".join(missing)

print(f"Documentation check passed: {len(modules)} modules, {len(owned)} source files, {rows} features")
