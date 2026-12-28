"""Publish locale-specific README console screenshots under their exact .en.png / .zh-CN.png names.

mkdocs-static-i18n treats the second-to-last suffix of a filename as a locale marker, so a file named
`web-console-overview.en.png` would be emitted as `web-console-overview.png` (colliding with the
`.zh-CN.png` variant). Pages reference the explicit filenames via `<img src="/assets/...">` tags; this hook copies the exact
four files into `<site_dir>/assets/` after each build pass and rewrites those tags in every HTML file to
relative paths so root- and subpath-hosted builds both load the intended image bytes.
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
)


def on_post_build(config, **kwargs):
    site_dir = Path(config.site_dir).resolve()
    dest_dir = site_dir / "assets"
    dest_dir.mkdir(parents=True, exist_ok=True)
    for name in NAMES:
        shutil.copy2(Path(config.docs_dir) / "assets" / name, dest_dir / name)
    # Replace root-relative src="/assets/<name>" with a path relative to each HTML file's directory so
    # both root-hosted sites (byre.xiyuera.site) and subpath hosts (GitHub Pages /byre/) load the right file.
    for html in site_dir.rglob("*.html"):
        text = html.read_text(encoding="utf-8")
        changed = False
        for name in NAMES:
            rel = os.path.relpath(dest_dir / name, html.parent).replace(os.sep, "/")
            needle = f'src="/assets/{name}"'
            if needle in text:
                text = text.replace(needle, f'src="{rel}"')
                changed = True
        if changed:
            html.write_text(text, encoding="utf-8")
