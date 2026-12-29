#!/usr/bin/env python3
"""Build docs/.generated/llms-full.txt -- every page in mkdocs.yml's nav, as raw markdown, in one file.

`llms.txt` is the index an agent reads first; this is the bundle behind it, so an agent that wants
the whole site fetches one URL instead of crawling HTML or pulling one raw file per page. It is
generated rather than committed because it is a concatenation: a hand-edited copy drifts from the
pages it claims to contain.

Both editions ship. For every nav entry the English page is emitted first, then its `.zh.md` sibling
when one exists -- mkdocs-static-i18n pairs on that suffix, and the nav itself is written once for
both locales.

Usage:
    python3 scripts/build-llms-full.py             write docs/.generated/llms-full.txt
    python3 scripts/build-llms-full.py --dry-run   list the pages and the total size, write nothing

Standard library only, like the other gate scripts here. mkdocs.yml is read with the small parser
below rather than PyYAML because the config carries `!!python/name:` tags that SafeLoader rejects.

Exit codes: 0 written (or dry run printed), 2 usage/setup error.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
MKDOCS = ROOT / "mkdocs.yml"
DOCS = ROOT / "docs"
OUT = DOCS / ".generated" / "llms-full.txt"

FRONT_MATTER = re.compile(r"\A---\n(.*?)\n---\n", re.S)
TITLE_KEY = re.compile(r"^title:[ \t]*(.+?)[ \t]*$", re.M)
H1 = re.compile(r"^#\s+(.+?)\s*$", re.M)
FENCE = re.compile(r"```.*?```", re.S)


def top_level(config: str, key: str) -> str:
    """A single-line top-level scalar (`site_name:`, `site_url:`) from mkdocs.yml."""
    m = re.search(r"^%s:[ \t]*(.+?)[ \t]*$" % re.escape(key), config, re.M)
    return m.group(1).strip() if m else ""


def split_entry(item: str) -> tuple[str, str]:
    """`Title: page.md` -> (title, page). A quoted title may contain colons, so it is read as quotes."""
    if item.startswith('"'):
        end = item.find('"', 1)
        if end != -1:
            rest = item[end + 1:]
            return item[1:end], rest[1:].strip() if rest.startswith(":") else ""
    title, _, value = item.partition(":")
    return title.strip(), value.strip()


def nav_pages(config: str) -> list[tuple[str, str]]:
    """Every `Title: page.md` in the nav block, in reading order, groups flattened.

    The nav is a hand-written nested list; a group line (`- Getting started:`) carries no page, so
    only the leaf entries with a `.md` value are returned and document order is preserved.
    """
    lines = config.splitlines()
    start = None
    for i, line in enumerate(lines):
        if line.strip() == "nav:" and line == line.lstrip():
            start = i
            break
    if start is None:
        raise SystemExit("error: no top-level nav: block in %s" % MKDOCS)

    pages: list[tuple[str, str]] = []
    for line in lines[start + 1:]:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        if line == line.lstrip():
            break  # the next top-level key ends the block
        item = line.strip()
        if not item.startswith("- "):
            continue
        title, value = split_entry(item[2:].strip())
        if value.endswith(".md"):
            pages.append((title, value))
    return pages


def unquote(value: str) -> str:
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        return value[1:-1]
    return value


def page_title(text: str, fallback: str) -> str:
    """Front matter `title:`, else the first H1 outside code fences, else the nav label.

    The page's own title is preferred over the nav label because the Chinese edition is built from
    the same nav: its label is the English one, and the Chinese page deserves its own heading.
    """
    fm = FRONT_MATTER.match(text)
    if fm:
        m = TITLE_KEY.search(fm.group(1))
        if m:
            return unquote(m.group(1))
    h1 = H1.search(FENCE.sub("", text))
    if h1:
        return h1.group(1).strip()
    return fallback


def build() -> tuple[str, list[tuple[str, Path]]]:
    if not MKDOCS.is_file():
        raise SystemExit("error: %s not found" % MKDOCS)
    config = MKDOCS.read_text(encoding="utf-8")
    nav = nav_pages(config)
    if not nav:
        raise SystemExit("error: the nav in %s lists no .md pages" % MKDOCS)

    pages: list[tuple[str, Path]] = []
    for label, rel in nav:
        en = DOCS / rel
        if not en.is_file():
            raise SystemExit("error: nav points at a page that does not exist: docs/%s" % rel)
        pages.append((page_title(en.read_text(encoding="utf-8"), label), en))
        zh = en.with_name(en.stem + ".zh.md")
        if zh.is_file():
            pages.append((page_title(zh.read_text(encoding="utf-8"), label), zh))

    name = top_level(config, "site_name") or "byre"
    url = top_level(config, "site_url") or "https://byre.xiyuera.site/"
    header = ("# %s -- every page of %s in one file -- generated by scripts/build-llms-full.py, "
              "do not edit" % (name, url))

    parts = [header, "\n\n"]
    for title, path in pages:
        raw = path.read_text(encoding="utf-8")
        if not raw.endswith("\n"):
            raw += "\n"
        parts.append("# %s\n" % title)
        parts.append(raw)
        parts.append("\n\n---\n\n")
    return "".join(parts), pages


def main() -> int:
    args = sys.argv[1:]
    if args and args[0] != "--dry-run":
        print("usage: build-llms-full.py [--dry-run]", file=sys.stderr)
        return 2

    content, pages = build()
    size = len(content.encode("utf-8"))
    if args:
        print("would write %s: %d page(s), %d bytes" % (OUT.relative_to(ROOT), len(pages), size))
        for title, path in pages:
            print("  %-44s %s" % (path.relative_to(DOCS), title))
        return 0

    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(content, encoding="utf-8")
    print("wrote %s: %d page(s), %d bytes" % (OUT.relative_to(ROOT), len(pages), size))
    return 0


if __name__ == "__main__":
    sys.exit(main())
