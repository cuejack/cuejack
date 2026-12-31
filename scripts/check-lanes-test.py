"""Tests of check-lanes.py on a small git tree."""
from pathlib import Path
import subprocess
import sys
import tempfile

check = Path(__file__).resolve().parent / "check-lanes.py"


def run(files):
    with tempfile.TemporaryDirectory() as root:
        for name, text in files.items():
            path = Path(root) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        subprocess.run(["git", "init", "-q", root], check=True)
        subprocess.run(["git", "-C", root, "add", "-A"], check=True)
        return subprocess.run([sys.executable, str(check), root], capture_output=True, text=True)


good = {
    "apps/ios/scripts/a-shots.sh": '. "$(dirname "$0")/../../../scripts/heavy-lane.sh"\nxcrun simctl boot x\n',
    "apps/ios/scripts/build.sh": '. "$(dirname "$0")/../../../scripts/heavy-lane.sh"\nxcodebuild build\n',
    "apps/ios/scripts/fixture.py": "_lane.take()  # heavy_lane\nimport contract_fixture\n",
    "apps/ios/scripts/contract.sh": 'slot_lane=light\n. "$(dirname "$0")/../../../scripts/heavy-lane.sh"\ncontract_fixture.py\n',
    "scripts/research/probe.sh": "xcodebuild\n",
    "scripts/plain.sh": "echo no simulator\n",
}
result = run(good)
assert result.returncode == 0, result.stdout
for name, text in [("apps/ios/scripts/new-shots.sh", "xcrun simctl boot x\n"),
                   ("scripts/build.sh", "xcodebuild -scheme X build\n"),
                   ("apps/ios/scripts/run.py", "subprocess.run(['python3', 'contract_fixture.py'])\n"),
                   ("apps/ios/scripts/b-shots.sh", 'slot_lane=light\n. "$(dirname "$0")/../../../scripts/heavy-lane.sh"\nxcrun simctl boot x\n')]:
    result = run(dict(good, **{name: text}))
    assert result.returncode == 1 and name in result.stdout, (name, result.stdout)
print("check-lanes-test: passed")
