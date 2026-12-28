"""Publish locale-specific README console screenshots under their exact .en.png / .zh-CN.png names.

mkdocs-static-i18n treats the second-to-last suffix of a filename as a locale marker, so a file named
`web-console-overview.en.png` would be emitted as `web-console-overview.png` (colliding with the
`.zh-CN.png` variant). Pages reference the explicit filenames via root-relative `<img>` tags; this hook
copies the exact four files into `<site_dir>/assets/` after each build pass so both locales serve the
intended image bytes.
"""
from __future__ import annotations

import shutil
from pathlib import Path

NAMES = (
    "web-console-overview.en.png",
    "web-console-overview.zh-CN.png",
    "web-console-lease-details.en.png",
    "web-console-lease-details.zh-CN.png",
)


def on_post_build(config, **kwargs):
    root = Path(config.docs_dir).resolve().parent
    out = root / config.site_dir if not Path(config.site_dir).is_absolute() else Path(config.site_dir)
    dest_dir = root / "site" / "assets"
    dest_dir.mkdir(parents=True, exist_ok=True)
    for name in NAMES:
        shutil.copy2(Path(config.docs_dir) / "assets" / name, dest_dir / name)
