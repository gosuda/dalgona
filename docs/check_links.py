from __future__ import annotations

import os
import pathlib
import re
import sys
from collections.abc import Iterator

EXCLUDED = {
    ".git", ".references", "node_modules", ".svelte-kit", ".outline",
    "dist", ".gitkeep",
}

LINK_RE = re.compile(r"\[[^\]]*\]\(([^)\s]+)\)")
REF_RE = re.compile(r"(?m)^\[[^\]]+\]:\s*(\S+)")
FENCE_RE = re.compile(r"[ \t]*(`{3,}|~{3,})(.*)")
ATX_RE = re.compile(r" {0,3}#{1,6}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$")
CODE_RE = re.compile(r"(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)")
EMPHASIS_RE = re.compile(r"(?<![\w\\])(_+)(?![\s_])(.+?)(?<![\s\\])\1(?!\w)")
INLINE_LINK_RE = re.compile(r"!?\[([^\]]*)\]\([^)]*\)")
REFERENCE_LINK_RE = re.compile(r"\[([^\]]*)\]\[[^\]]*\]")


def heading_id(text: str, seen: dict[str, int]) -> str:
    spans: list[str] = []

    def protect(match: re.Match[str]) -> str:
        content = match[2]
        if content.startswith(" ") and content.endswith(" ") and content.strip():
            content = content[1:-1]
        spans.append(content)
        return f"\0{len(spans) - 1}\0"

    text = CODE_RE.sub(protect, text.replace("\0", "\ufffd"))
    text = REFERENCE_LINK_RE.sub(r"\1", INLINE_LINK_RE.sub(r"\1", text))
    text = EMPHASIS_RE.sub(r"\2", text)
    text = re.sub(r"\0(\d+)\0", lambda m: spans[int(m[1])], text)
    base = re.sub(r"[^\w\s-]", "", text.lower()).strip().replace(" ", "-")
    n = seen.get(base, 0)
    seen[base] = n + 1
    if n == 0:
        return base
    return f"{base}-{n}"


def fence_lines(text: str) -> Iterator[tuple[str, bool]]:
    fence = ""
    for line in text.splitlines():
        m = FENCE_RE.match(line)
        if fence:
            if m and m.group(1).startswith(fence[0]) and len(m.group(1)) >= len(fence) and not m.group(2).strip():
                fence = ""
            yield (line, True)
            continue
        if m and not (m.group(1).startswith("`") and "`" in m.group(2)):
            fence = m.group(1)
            yield (line, True)
            continue
        yield (line, False)


def heading_ids(path: pathlib.Path) -> set[str]:
    ids = set()
    seen = {}
    try:
        text = path.read_text(encoding="utf-8")
    except OSError:
        return ids
    for line, is_code in fence_lines(text):
        if is_code:
            continue
        m = ATX_RE.match(line)
        if m:
            ids.add(heading_id(m.group(1).strip(), seen))
    return ids


def iter_markdown(root: pathlib.Path) -> Iterator[pathlib.Path]:
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in EXCLUDED)
        dir_path = pathlib.Path(dirpath)
        for name in sorted(filenames):
            if not name.endswith(".md"):
                continue
            yield dir_path / name


def prose_lines(path: pathlib.Path) -> list[str]:
    lines = []
    for line, is_code in fence_lines(path.read_text(encoding="utf-8")):
        if is_code:
            lines.append("")
        else:
            lines.append(CODE_RE.sub("", line))
    return lines


def local_targets(path: pathlib.Path) -> list[tuple[int, str]]:
    out = []
    lines = prose_lines(path)
    for i, line in enumerate(lines, 1):
        for m in LINK_RE.finditer(line):
            out.append((i, m.group(1)))
    text = "\n".join(lines)
    for m in REF_RE.finditer(text):
        lineno = text.count("\n", 0, m.start()) + 1
        out.append((lineno, m.group(1)))
    return out


def is_remote(target: str) -> bool:
    return "://" in target or target.startswith("mailto:")


def is_placeholder(target: str) -> bool:
    return "<" in target or ">" in target


def anchors(cache: dict[str, set[str]], path: pathlib.Path) -> set[str]:
    key = os.path.normpath(path.as_posix())
    if key not in cache:
        cache[key] = heading_ids(path)
    return cache[key]


def check(root: pathlib.Path) -> list[str]:
    errors = []
    cache = {}
    for path in sorted(iter_markdown(root)):
        rel = path.as_posix()
        for lineno, target in local_targets(path):
            if is_remote(target) or is_placeholder(target):
                continue
            if "#" in target:
                fpart, frag = target.split("#", 1)
            else:
                fpart, frag = target, ""
            if not fpart:
                if frag and frag not in anchors(cache, path):
                    errors.append(f"{rel}:{lineno}: missing fragment #{frag}")
                continue
            if fpart.startswith("/"):
                errors.append(f"{rel}:{lineno}: absolute local path {target}")
                continue
            dest = os.path.normpath((path.parent / fpart).as_posix())
            if os.path.isdir(dest):
                if frag:
                    errors.append(f"{rel}:{lineno}: fragment #{frag} on directory {target}")
                continue
            if not os.path.exists(dest):
                errors.append(f"{rel}:{lineno}: missing file {target}")
                continue
            if frag:
                ids = anchors(cache, pathlib.Path(dest))
                if frag not in ids:
                    errors.append(f"{rel}:{lineno}: missing fragment #{frag} in {target}")
    return errors


def main() -> int:
    root = pathlib.Path(".")
    errors = check(root)
    for error in errors:
        print(error)
    if errors:
        print(f"docs-links: {len(errors)} unresolved references", file=sys.stderr)
        return 1
    print("docs-links: ok")
    return 0


if __name__ == "__main__":
    sys.exit(main())
