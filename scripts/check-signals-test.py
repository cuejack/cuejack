"""Tests of check-signals.py on a small git tree.

A clean tree passes; each kill by name (pkill, killall, a kill of pgrep's
pids) fails and is named; a doc may name the tools.
"""
from pathlib import Path
import subprocess
import sys
import tempfile

check = Path(__file__).resolve().parent / "check-signals.py"


def run(files):
    with tempfile.TemporaryDirectory() as root:
        for name, text in files.items():
            path = Path(root) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        subprocess.run(["git", "init", "-q", root], check=True)
        subprocess.run(["git", "-C", root, "add", "-A"], check=True)
        return subprocess.run([sys.executable, str(check), root], capture_output=True, text=True)


clean = {"scripts/a.sh": 'kill -TERM -- "-$pgid"\nkill "$own_pid"\n', "docs/x.md": "never pkill\n"}
result = run(clean)
assert result.returncode == 0, result.stdout + result.stderr

for bad in ["pkill -f swift\n", "killall xcodebuild\n", "kill $(pgrep -f 'go test')\n",
            "pgrep swift-build | xargs kill\n"]:
    result = run(dict(clean, **{"apps/ios/scripts/b.sh": bad}))
    assert result.returncode == 1, (bad, result.stdout)
    assert "apps/ios/scripts/b.sh:1:" in result.stdout, (bad, result.stdout)

result = run({"internal/x/x_test.go": 'exec.Command("killall", "swift")\n'})
assert result.returncode == 1, result.stdout
print("check-signals-test: passed")
