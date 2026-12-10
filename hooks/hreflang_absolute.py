"""Rewrite `<link rel="alternate" hreflang=...>` hrefs from relative to absolute.

mkdocs-static-i18n emits the en/zh alternates after the theme's `extrahead` block has already rendered,
so they cannot be fixed in overrides/main.html. Its hrefs are relative to the current page
(`./`, `../../foo/`), and Google's multi-regional docs ask for fully qualified URLs:

    "Use fully qualified URLs for the hreflang attribute."

A relative href is not wrong in every case — browsers resolve it fine and some crawlers do too — but it
is resolved against fetch context rather than page identity, and it makes the alternates unreadable in
the generated HTML (you cannot tell what `../../` points at without knowing which file you are in).

This runs after the build and rewrites only `hreflang` links, leaving canonical, og:url and everything
else untouched. x-default is already absolute (written by hand in main.html) and is skipped by the
same filter, since `urljoin` of an absolute URL returns itself.

Idempotent: running twice produces the same output.
"""

import pathlib
import re
from urllib.parse import urljoin

# Matches the whole <link ...> tag so attribute order does not matter.
_LINK = re.compile(r"<link\b[^>]*>", re.IGNORECASE)
_HREFLANG = re.compile(r'\bhreflang\s*=\s*"([^"]*)"', re.IGNORECASE)
_HREF = re.compile(r'\bhref\s*=\s*"([^"]*)"', re.IGNORECASE)
_REL_ALTERNATE = re.compile(r'\brel\s*=\s*"alternate"', re.IGNORECASE)


def _page_url_from_path(rel_path: pathlib.Path) -> str:
    """site/zh/foo/index.html -> 'zh/foo' ; site/index.html -> '' .

    Callers must append the trailing slash before urljoin: without it the last segment is treated as a
    file name and `../../x/` resolves one level too high (a Chinese page's `hreflang="en"` would point at
    the site root instead of its English twin).
    """
    parts = list(rel_path.parts)
    if parts and parts[-1] == "index.html":
        parts = parts[:-1]
    return "/".join(parts)


def on_post_build(config):
    site_dir = pathlib.Path(config["site_dir"])
    base = (config.get("site_url") or "").rstrip("/") + "/"
    if not base.startswith("http"):
        return

    rewritten = 0
    files_touched = 0

    for html in site_dir.rglob("*.html"):
        rel = html.relative_to(site_dir)
        # Trailing slash matters: it tells urljoin the last segment is a directory, not a file.
        page_url = base + _page_url_from_path(rel) + "/"
        text = html.read_text(encoding="utf-8")
        original = text

        def fix(match):
            nonlocal rewritten
            tag = match.group(0)
            if not _REL_ALTERNATE.search(tag) or not _HREFLANG.search(tag):
                return tag
            href_m = _HREF.search(tag)
            if not href_m:
                return tag
            href = href_m.group(1)
            if href.startswith(("http://", "https://", "//")):
                return tag
            absolute = urljoin(page_url, href)
            if absolute == href:
                return tag
            rewritten += 1
            return tag[: href_m.start(1)] + absolute + tag[href_m.end(1) :]

        text = _LINK.sub(fix, text)
        if text != original:
            html.write_text(text, encoding="utf-8")
            files_touched += 1

    print(f"  [hreflang-absolute] {rewritten} href(s) made absolute across {files_touched} file(s)")
