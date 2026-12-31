"""Write or check the generated part of THIRD_PARTY_NOTICES.md: the license
texts of every module that is linked into cuejack, and of Go itself.

    python3 scripts/notices.py --write|--check

The modules are what `go list -deps ./cmd/cuejack` reports for each target
below; the texts are the license files of the module cache. A module
without one, or a text that nobody has read yet (REVIEWED), stops both
forms. The part above MARK is
written by hand: what is no Go module, such as icons.
"""
import hashlib
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
FILE = "THIRD_PARTY_NOTICES.md"
MARK = "<!-- Generated from here on by scripts/notices.py; do not edit. -->\n"
TARGETS = [("darwin", "arm64"), ("darwin", "amd64"), ("linux", "amd64"), ("linux", "arm64")]
TIMEOUT = 120
LICENSE = re.compile(r"(?i)^(?:licen[cs]e|copying|notice|unlicense)")
# Each license text that a person read and found to go with Apache-2.0, by
# SHA-256. A new or changed text is read again.
REVIEWED = {
    "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad",  # Go LICENSE: BSD-3-Clause
    "cc0975a5f6305145bdd7b41ce9479632fdac3870e6ac4281f28017f18c767c4e",  # coder/websocket LICENSE.txt: ISC
    "a973b4498c13eb74baa2a8e5c351426a6826f2fcdd909916dbe53ee2e755fd71",  # dustin/go-humanize LICENSE: MIT
    "b40930bbcf80744c86c46a12bc9da056641d722716c378f5659b9e555ef833e1",  # ebitengine/purego LICENSE: Apache-2.0
    "0a8d61ed3cbfd5312326e8126c31ce9c627a283adc99131b56896d29ada04b2d",  # google/uuid LICENSE: BSD-3-Clause
    "08eab1118c80885fa1fa6a6dd7303f65a379fcb3733e063d20d1bbc2c76e6fa1",  # mattn/go-isatty LICENSE: MIT
    "38ae43959daf953a393a585b2988672cb65a5a541aca0d0be5e72595a0a16883",  # ncruces/go-strftime LICENSE: MIT
    "dd26a7abddd02e2d0aba97805b31f248ef7835d9e10da289b22e3b8ab78b324d",  # remyoudompheng/bigfft LICENSE: BSD-3-Clause
    "95ff867eb55a56935fa7492406cfa953fb7c13ca73f4c0a86ae05756b4605600",  # libc LICENSE: BSD-3-Clause
    "f597097efe3d97021f89170746bd3a0fb9a8b6fb26b82043ed68a4e0283bee6c",  # libc LICENSE-3RD-PARTY.md: MIT and BSD parts (musl, Go)
    "bfa9bf72a72ca009fd62a8f84fca3dca67e51d93af96352723646599898b6cf5",  # mathutil LICENSE: BSD-3-Clause
    "59895e669f48f168b6b858358f6005779cdf40a265f7828813061b56af67b496",  # memory LICENSE: BSD-3-Clause
    "2d36597f7117c38b006835ae7f537487207d8ec407aa9d9980794b2030cbc067",  # memory LICENSE-GO: BSD-3-Clause
    "5ae5bee3072a841376451b48d8cfcec7188e10543926d5870828d36c8a750dc5",  # memory LICENSE-LOGO: the source of a logo that is not in the program
    "c2eba69f20d05414538c3a5df7694dde392e065ff70882e1625e90f5d6659fff",  # memory LICENSE-MMAP-GO: BSD-3-Clause
    "c6fe05491a60ae13bcd223088d2705e36dede24e5587226231d2459ada5c4822",  # sqlite LICENSE: BSD-3-Clause
    "b4366b9c27a9364633e015011a231913ed19bf1228f335bf617e50a6f7b168a6",  # sqlite LICENSE-3RD-PARTY.md: permissive parts; its MPL-2.0 part is in no build
    "8438c9c89b849131ead81d5435cb97fcf052df5b0b286dda8a2d4c29e6cb3fd0",  # sqlite LICENSE-SQLITE: public domain
    "6ce72bbe12d975bd5286e5ab0a064c069693300c47bccbc57bec18485f1621ea",  # sqlite LICENSE-SQLITE_VEC: MIT
}


def linked(go):
    """{module path: (version, directory)} over the targets, and Go's root."""
    found = {}
    for goos, arch in TARGETS:
        env = {**os.environ, "GOOS": goos, "GOARCH": arch, "CGO_ENABLED": "0"}
        run = subprocess.run([go, "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", "./cmd/cuejack"],
                             cwd=ROOT, env=env, capture_output=True, text=True, timeout=TIMEOUT)
        if run.returncode != 0:
            sys.exit(f"notices: go list for {goos}/{arch}: {run.stderr.strip()}")
        for line in run.stdout.splitlines():
            path, version, folder = line.split("\t")
            found[path] = (version, Path(folder))
    root = Path(subprocess.run([go, "env", "GOROOT"], cwd=ROOT, capture_output=True, text=True, check=True, timeout=TIMEOUT).stdout.strip())
    # Homebrew keeps the text beside its libexec folder.
    return found, root if (root / "LICENSE").is_file() else root.parent


def generate(modules, goroot, reviewed=REVIEWED):
    """The generated text and what is wrong with it."""
    out, wrong = [MARK, "\n# Go modules in the program\n"], []
    # Go's version is not named: the text is the same for each.
    for path, (version, folder) in [("Go, with its standard library", ("", goroot)), *sorted(modules.items())]:
        names = sorted(n for n in os.listdir(folder) if LICENSE.match(n) and (folder / n).is_file())
        if path not in modules:
            names = [n for n in names if n == "LICENSE"]
        if not names:
            wrong.append(f"{path}: no license file")
        out.append(f"\n## {path} {version}".rstrip() + "\n")
        for name in names:
            text = (folder / name).read_text(errors="replace")
            if (found := hashlib.sha256(text.encode()).hexdigest()) not in reviewed:
                wrong.append(f"{path}: {name}: not reviewed: read whether it goes with Apache-2.0, then add {found} to REVIEWED")
            fence = "`" * max(3, 1 + max(map(len, re.findall(r"`+", text)), default=0))
            body = "\n".join(line.rstrip() for line in text.strip("\n").splitlines())
            out.append(f"\n{name}:\n\n{fence}text\n{body}\n{fence}\n")
    return "".join(out), wrong


def main():
    if sys.argv[1:] not in (["--write"], ["--check"]):
        sys.exit("usage: notices.py --write|--check")
    text, wrong = generate(*linked(os.environ.get("GO", "go")))
    if wrong:
        sys.exit("notices: " + "\nnotices: ".join(wrong))
    now = (ROOT / FILE).read_text()
    want = now.split(MARK)[0].rstrip("\n") + "\n\n" + text
    if sys.argv[1] == "--write":
        (ROOT / FILE).write_text(want)
    elif now != want:
        sys.exit(f"notices: {FILE} is not what the program links: run python3 scripts/notices.py --write")
    print("notices: passed")


if __name__ == "__main__":
    main()
