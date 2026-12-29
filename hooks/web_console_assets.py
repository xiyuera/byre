"""Publish locale-specific assets under their exact names and point every page at the right bytes.

mkdocs-static-i18n treats the second-to-last suffix of a filename as a locale marker, so a file named
`web-console-overview.en.png` would be emitted as `web-console-overview.png` (colliding with the
`.zh-CN.png` variant). Pages reference the explicit filenames via root-relative `<img src="/assets/...">`
tags; this hook copies the exact files into `<site_dir>/assets/` after each build pass and rewrites
those tags in every HTML file to relative paths so root- and subpath-hosted builds both load the
intended image bytes. The agent-demo replay and its two posters ride the same mechanism: the posters
carry locale suffixes, and the replay (`agent-demo.html`, embedded via `<iframe src>`) has none, so only
the default build copies it; the rewrite below points every page, including the `zh` tree, at that one
root copy.
"""
from __future__ import annotations

import os
import shutil
from pathlib import Path

NAMES = (
    "web-console-overview.en.png",
    "web-console-overview.zh-CN.png",
    "web-console-lease-details.en.png",
    "web-console-lease-details.zh-CN.png",
    "images/agent-demo.en.png",
    "images/agent-demo.zh.png",
    "agent-demo.html",
)


def on_post_build(config, **kwargs):
    site_dir = Path(config.site_dir).resolve()
    dest_dir = site_dir / "assets"
    dest_dir.mkdir(parents=True, exist_ok=True)
    for name in NAMES:
        dest = dest_dir / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(Path(config.docs_dir) / "assets" / name, dest)
    # Replace root-relative src="/assets/<name>" (and href, for the poster links) with a path relative
    # to each HTML file's directory so both root-hosted sites (byre.xiyuera.site) and subpath hosts
    # (GitHub Pages /byre/) load the right file.
    for html in site_dir.rglob("*.html"):
        text = html.read_text(encoding="utf-8")
        changed = False
        for name in NAMES:
            rel = os.path.relpath(dest_dir / name, html.parent).replace(os.sep, "/")
            # The demo iframe carries a ?lang= query so the replay follows the page language;
            # rewrite those variants too, keeping the query intact.
            suffixes = ("", "?lang=en", "?lang=zh") if name == "agent-demo.html" else ("",)
            for attr in ("src", "href"):
                for suffix in suffixes:
                    needle = f'{attr}="/assets/{name}{suffix}"'
                    if needle in text:
                        text = text.replace(needle, f'{attr}="{rel}{suffix}"')
                        changed = True
        if changed:
            html.write_text(text, encoding="utf-8")
