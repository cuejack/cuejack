"""Comments of Go, JavaScript, TypeScript, HTML and Swift sources, string
literals excluded.

comments(text, suffix) returns (line number, comment text) pairs, one per
line of a comment.

Go and Swift are lexed: line and block comments (Swift's nest), strings,
Go raw strings and runes, Swift multi-line and raw strings.

JavaScript, TypeScript and HTML are not lexed, because a regular
expression and a division cannot be told apart without a parser. Only
comments that begin a line after indentation count: a `//` line, a
block that a `/*` line opens (each of its lines, up to `*/`), and a
`<!--` line in HTML (up to `-->`). A comment after code on the same
line, and text in a string or a quoted attribute, are not read. This
checker is a documentation aid.
"""
import re

SUFFIXES = (".go", ".swift", ".html", ".js", ".cjs", ".mjs", ".jsx", ".ts")


def comments(text, suffix):
    if suffix in (".go", ".swift"):
        return _code(text, suffix[1:])
    return _leading(text, html=suffix == ".html")


def _lines(text, first):
    return [(first + k, line) for k, line in enumerate(text.split("\n"))]


def _leading(text, html):
    out = []
    end = None  # the closing delimiter of an open block comment
    for number, line in enumerate(text.split("\n"), 1):
        if end:
            stop = line.find(end)
            out.append((number, line if stop < 0 else line[:stop]))
            end = None if stop >= 0 else end
            continue
        stripped = line.lstrip()
        if stripped.startswith("//"):
            out.append((number, stripped[2:]))
            continue
        for open_, close in (("/*", "*/"), ("<!--", "-->")) if html else (("/*", "*/"),):
            if stripped.startswith(open_):
                body = stripped[len(open_) :]
                stop = body.find(close)
                out.append((number, body if stop < 0 else body[:stop]))
                end = None if stop >= 0 else close
                break
    return out


def _skip_quoted(text, i, quote, escapes=True, multiline=False):
    """Index after the closing quote of a string starting at text[i]."""
    j = i + len(quote)
    while j < len(text):
        if escapes and text[j] == "\\":
            j += 2
            continue
        if text.startswith(quote, j):
            return j + len(quote)
        if text[j] == "\n" and not multiline:
            return j
        j += 1
    return j


def _code(text, lang):
    out = []
    n = len(text)
    i = 0
    while i < n:
        c = text[i]
        line = text.count("\n", 0, i) + 1 if c == "/" else 0
        if text.startswith("//", i):
            end = text.find("\n", i)
            end = n if end < 0 else end
            out.append((line, text[i + 2 : end]))
            i = end
            continue
        if text.startswith("/*", i):
            depth, j = 1, i + 2
            while j < n and depth:
                if lang == "swift" and text.startswith("/*", j):
                    depth, j = depth + 1, j + 2
                elif text.startswith("*/", j):
                    depth, j = depth - 1, j + 2
                else:
                    j += 1
            out += _lines(text[i + 2 : j - 2 if depth == 0 else j], line)
            i = j
            continue
        if lang == "swift" and (c == "#" or c == '"'):
            hashes = len(text[i:]) - len(text[i:].lstrip("#"))
            rest = text[i + hashes :]
            if rest.startswith('"'):
                quote = '"""' if rest.startswith('"""') else '"'
                if hashes:
                    close = quote + "#" * hashes
                    end = text.find(close, i + hashes + len(quote))
                    i = n if end < 0 else end + len(close)
                else:
                    i = _skip_quoted(text, i, quote, multiline=quote == '"""')
                continue
        if lang == "go" and c in "\"'":
            i = _skip_quoted(text, i, c)
            continue
        if lang == "go" and c == "`":
            i = _skip_quoted(text, i, "`", escapes=False, multiline=True)
            continue
        i += 1
    return out

