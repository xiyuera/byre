#!/usr/bin/env python3
"""Check that every in-site link points at something that exists.

`mkdocs build --strict` already fails on a link to a missing *file*. It says nothing
about a link to a missing *fragment*: `operations.md#rotation` builds green even when
`operations.md` has no `#rotation`, and the reader lands at the top of the page
wondering what they clicked. A fragment-only link (`#anchor`) is the same failure
inside one page, so it is checked too.

Usage:
    python3 scripts/check-doc-links.py [--root docs] [--verbose]

Exit codes: 0 clean, 1 broken fragments found, 2 usage/setup error.
"""

from __future__ import annotations

import argparse
import re
import sys
import unicodedata
from pathlib import Path

import yaml

FENCE = re.compile(r"^\s*(```|~~~)")
HEADING = re.compile(r"^(#{1,6})\s+(.*)$")
# [text](target) and [text](target "title"); also <a href="target">
MD_LINK = re.compile(r"\[[^\]]*\]\(\s*([^)\s]+)(?:\s+[\"'][^)]*[\"'])?\s*\)")
HTML_LINK = re.compile(r"""<a\s[^>]*href\s*=\s*["']([^"']+)["']""", re.IGNORECASE)
# An explicit id on a heading: `## Title {#custom-id}` (python-markdown attr_list)
ATTR_ID = re.compile(r"\{[^}]*#([\w-]+)[^}]*\}")
# A raw HTML anchor: <a id="x"></a> / <a name="x"></a>
HTML_ANCHOR = re.compile(r"""<a\s[^>]*(?:id|name)\s*=\s*["']([^"']+)["']""", re.IGNORECASE)


def slug(text: str) -> str:
    """python-markdown's toc slug, with the defaults this site actually runs.

    The default is `slugify(value, separator, unicode=False)`, and `unicode=False` means the value is
    NFKD-normalised and then **encoded to ASCII with errors ignored** -- every non-ASCII character is
    dropped before any punctuation rule runs. That matters here because the site ships a Chinese
    edition: `## gateway 的 host key 变了` becomes `gateway-host-key`, not `gateway-的-host-key-变了`,
    and a heading that is entirely Chinese collapses to the empty string, which `unique()` then names
    `_1`, `_2`, ... by position.

    Getting this wrong is not a cosmetic difference: the check accused a correct `{#gateway-host-key}`
    link of pointing at nothing, while the built page carried exactly that id.
    """
    text = re.sub(r"`([^`]*)`", r"\1", text)          # inline code -> its text
    text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", text)  # links -> their text
    text = re.sub(r"[*_]{1,3}([^*_]+)[*_]{1,3}", r"\1", text)
    text = unicodedata.normalize("NFKD", text).encode("ascii", "ignore").decode("ascii")
    text = text.lower()
    text = re.sub(r"[^\w\s-]", "", text)
    text = re.sub(r"\s+", "-", text.strip())
    # No `.strip("-")`: python-markdown keeps a leading hyphen, which is why the heading
    # ``## `-check-config` 的行为`` anchors at `-check-config` and not at `check-config`.
    return text


def anchors_of(text: str) -> set[str]:
    """Every fragment a reader can land on in this file."""
    out: set[str] = set()
    seen: dict[str, int] = {}
    in_fence = False
    for line in text.splitlines():
        if FENCE.match(line):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        m = HEADING.match(line)
        if m:
            raw = m.group(2).strip()
            explicit = ATTR_ID.search(raw)
            if explicit:
                out.add(explicit.group(1))
                continue
            base = slug(raw)
            # python-markdown's `unique()`: an empty or already-seen id gets `_1`, `_2`, ... appended
            # until it is free. An all-Chinese heading slugs to the empty string, so it lands on `_1`,
            # `_2` by position -- which is why a link to a Chinese heading is not stable and the pages
            # that need one pin an explicit `{#id}` instead.
            candidate, k = base, 0
            while not candidate or candidate in out:
                k += 1
                candidate = f"{base}_{k}" if base else f"_{k}"
            out.add(candidate)
        for m2 in HTML_ANCHOR.finditer(line):
            out.add(m2.group(1))
        if line.strip() == "<!-- agent-prompt-box -->":
            # hooks/agent_prompt.py replaces this line with <section id="agent-prompt"> at build time.
            out.add("agent-prompt")
    return out


def links_of(text: str) -> list[str]:
    out: list[str] = []
    in_fence = False
    for line in text.splitlines():
        if FENCE.match(line):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        # A fenced block is skipped on purpose: shell comments and YAML ids look like
        # markdown links to a naive regex, and they never render as links.
        out.extend(m.group(1) for m in MD_LINK.finditer(line))
        out.extend(m.group(1) for m in HTML_LINK.finditer(line))
    return out


def is_external(target: str) -> bool:
    return bool(re.match(r"^(https?:|mailto:|tel:|ftp:|//)", target))


def is_asset(target: str) -> bool:
    return bool(re.search(r"\.(png|jpe?g|gif|svg|webp|ico|pdf|zip|tar|gz|txt|json|ya?ml)$", target, re.I))


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default="docs", help="docs directory (default: docs)")
    ap.add_argument("--verbose", action="store_true", help="list every fragment checked")
    args = ap.parse_args()

    root = Path(args.root)
    if not root.is_dir():
        print(f"error: {root} is not a directory", file=sys.stderr)
        return 2

    files = sorted(root.rglob("*.md"))
    if not files:
        print(f"error: no markdown under {root}", file=sys.stderr)
        return 2

    # Front matter that does not parse is dropped *silently*: the page renders, `--strict` is happy, and
    # the only symptom is that the meta description and the OG tags fall back to the site-wide default.
    # Measured: three pages had `description: ... word: more ...` — an unquoted colon-space ends the
    # scalar, YAML errors, mkdocs ignores the block, and the page ships with the generic description.
    bad_meta: list[tuple[Path, str]] = []
    for path in files:
        text = path.read_text(encoding="utf-8", errors="replace")
        if not text.startswith("---\n"):
            continue
        head, _, _ = text[4:].partition("\n---\n")
        if not head:
            continue
        try:
            yaml.safe_load(head)
        except yaml.YAMLError as exc:
            first = str(exc).splitlines()[0]
            bad_meta.append((path.relative_to(root), first))

    # Key by resolved absolute path so a link written from anywhere matches the same file.
    root_abs = root.resolve()
    texts = {p.resolve(): p.read_text(encoding="utf-8", errors="replace") for p in files}
    anchors = {p: anchors_of(t) for p, t in texts.items()}

    broken: list[tuple[Path, str, Path]] = []
    checked = 0

    for path in files:
        for target in links_of(texts[path.resolve()]):
            if is_external(target) or is_asset(target):
                continue
            if "#" not in target:
                continue  # mkdocs --strict already fails a missing file
            where, _, frag = target.partition("#")
            if not frag:
                continue  # "/page/#" -- the page itself
            if where:
                dest = (path.parent / where).resolve()
                if dest.is_dir():
                    dest = dest / "index.md"
                # A Chinese page links to `operations.md`, but the i18n plugin rewrites that to the
                # Chinese page at build time — so the fragment has to resolve against the Chinese
                # headings, not the English ones. Without this, a correctly translated anchor looks
                # broken and a stale English one looks fine.
                if path.name.endswith(".zh.md") and dest.suffix == ".md" and not dest.name.endswith(".zh.md"):
                    sibling = dest.with_name(dest.stem + ".zh.md")
                    if sibling.exists():
                        dest = sibling
                if not dest.exists() or dest not in anchors:
                    continue  # outside docs_dir, or a file mkdocs will report itself
            else:
                dest = path.resolve()
            checked += 1
            if frag.lower() not in {a.lower() for a in anchors[dest]}:
                broken.append(
                    (path.resolve().relative_to(root_abs), target, dest.relative_to(root_abs))
                )

    if args.verbose:
        print(f"checked {checked} in-site fragment link(s) across {len(files)} file(s)")

    if bad_meta:
        print(f"\n{len(bad_meta)} page(s) have front matter that does not parse:\n")
        for path, first in bad_meta:
            print(f"  {path}\n    {first}")
        print(
            "\nA page whose front matter fails to parse still builds. Its meta description and OG tags\n"
            "silently fall back to the site-wide default, which is why this is checked here: --strict\n"
            "has nothing to say about it. Quote the value, or escape the `: ` that ended it."
        )

    if broken:
        print(f"\n{len(broken)} link(s) point at a fragment that does not exist:\n")
        for src, target, dest in broken:
            print(f"  {src}\n    -> {target}   (no such anchor in {dest})")
        print(
            "\nA reader who follows one of these lands at the top of the page. mkdocs --strict\n"
            "does not catch this: it validates files, not fragments."
        )
        return 1

    if bad_meta:
        return 1

    print(f"ok: {checked} in-site fragment link(s) resolve across {len(files)} file(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
