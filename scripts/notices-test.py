"""Tests of notices.py: each linked module's texts are there, and a module
without a license file, or with a text that is not word for word a reviewed
one, is named."""
import hashlib
import sys
import tempfile
from pathlib import Path

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import notices  # noqa: E402

MIT = "Permission is hereby granted, free of charge, to any person\n"
with tempfile.TemporaryDirectory() as tmp:
    def module(name, **files):
        folder = Path(tmp, name)
        folder.mkdir()
        for file, text in files.items():
            (folder / file).write_text(text)
        return "v1.0.0", folder

    goroot = module("go", LICENSE=MIT, PATENTS="x")[1]
    good = {"a.example/good": module("good", LICENSE="Copyright Good\n" + MIT, NOTICE="```\n" + MIT, README="no\n")}
    reviewed = {hashlib.sha256(t.encode()).hexdigest() for t in (MIT, "Copyright Good\n" + MIT, "```\n" + MIT)}
    text, wrong = notices.generate(good, goroot, reviewed)
    assert not wrong and "## a.example/good v1.0.0\n" in text and "Copyright Good" in text and "\n````text\n```\n" in text and "\nno\n" not in text, (wrong, text)
    assert text == notices.generate(good, goroot, reviewed)[0]
    # A familiar phrase is no approval.
    bad = {"a.example/none": module("none", README="x"), "a.example/odd": module("odd", LICENSE="Ask me first.\n"),
           "a.example/negated": module("negated", LICENSE="This is not in the Public Domain.\n"),
           "a.example/limited": module("limited", COPYING=MIT + "for personal use only; do not distribute it.\n")}
    wrong = notices.generate(bad, goroot, reviewed)[1]
    assert [w.split(":")[0] for w in wrong] == sorted(bad), wrong
print("notices-test: passed")
