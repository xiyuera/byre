"""Publish the generated llms-full.txt bundle at the site root.

`scripts/build-llms-full.py` writes `docs/.generated/llms-full.txt` before the build. mkdocs copies
every file under docs_dir, so without this hook the bundle would only be reachable at
`/.generated/llms-full.txt`, while llms.txt tells agents to fetch it from the site root. A build
that never ran the generator simply has no bundle, which is not an error.
"""
from __future__ import annotations

import shutil
from pathlib import Path


def on_post_build(config, **kwargs):
    source = Path(config.docs_dir) / ".generated" / "llms-full.txt"
    if not source.is_file():
        return
    site_dir = Path(config.site_dir).resolve()
    shutil.copy2(source, site_dir / "llms-full.txt")
