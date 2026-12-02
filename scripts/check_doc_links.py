#!/usr/bin/env python3
"""Checks relative Markdown links (files and #anchors) in all repository *.md files; exit 1 on a broken link."""
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
LINK = re.compile(r"\]\(([^)\s]+)\)")


def slug(heading: str) -> str:
    text = re.sub(r"[`*]", "", heading).strip().lower()
    text = re.sub(r"[^\w\- ]", "", text)
    return text.replace(" ", "-")


def anchors(path: pathlib.Path) -> set:
    found, counts, fence = set(), {}, False
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.startswith("```"):
            fence = not fence
        match = None if fence else re.match(r"#{1,6}\s+(.*)", line)
        if match:
            base = slug(match.group(1))
            n = counts.get(base, 0)
            counts[base] = n + 1
            found.add(base if n == 0 else f"{base}-{n}")
    return found


def main() -> int:
    bad = 0
    for md in sorted(ROOT.rglob("*.md")):
        if ".git" in md.parts or "node_modules" in md.parts:
            continue
        for number, line in enumerate(md.read_text(encoding="utf-8").splitlines(), 1):
            for target in LINK.findall(line):
                if re.match(r"[a-z]+:", target):
                    continue
                name, _, fragment = target.partition("#")
                dest = (md.parent / name).resolve() if name else md
                if not dest.exists():
                    print(f"{md.relative_to(ROOT)}:{number}: missing file {target}")
                    bad += 1
                elif fragment and dest.suffix == ".md" and fragment not in anchors(dest):
                    print(f"{md.relative_to(ROOT)}:{number}: missing anchor {target}")
                    bad += 1
    print("broken links:", bad)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
