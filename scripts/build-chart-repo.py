#!/usr/bin/env python3
"""Build the Helm repository index that ships with the documentation site.

The docs tell readers to run `helm repo add byre https://xiyuera.github.io/byre/charts`. Before this
script, nothing ever produced that path: the release attached a `.tgz` to the GitHub release and the
instruction assumed a repository that did not exist.

Why it runs here rather than in the release job
-----------------------------------------------
`mirror.yml` publishes Gitea's `main` to github.com, one direction only. Anything written onto the GitHub
side is either overwritten by the next mirror run or forks the two histories, so the index cannot be
committed to that branch from a GitHub workflow. The Pages build is the one place that (a) runs on GitHub,
(b) already has the repository checked out, and (c) is the thing serving the URL readers are told to add.
Generating the index here means it can never be older than the site.

Why the charts are copied in rather than linked to the release assets
--------------------------------------------------------------------
`helm repo index --url` takes one prefix for every entry. Chart URLs under a release are per-tag
(`/releases/download/v0.8.1/byre-0.8.1.tgz`), so a single prefix cannot describe more than one version.
Serving the tarballs from `site/charts/` makes every URL share one prefix and keeps the repository
self-contained: no dependency on release assets staying where they are.

Usage: build-chart-repo.py [--repo OWNER/NAME] [--site site] [--base-url URL]
Reads GITHUB_TOKEN from the environment, as `gh` does.
"""

from __future__ import annotations

import hashlib
import io
import json
import os
import subprocess
import sys
import tarfile
import urllib.request
from pathlib import Path
from typing import Any

DEFAULT_REPO = "xiyuera/byre"
DEFAULT_BASE = "https://xiyuera.github.io/byre/charts"


def api(path: str) -> Any:
    token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    req = urllib.request.Request(f"https://api.github.com{path}")
    req.add_header("Accept", "application/vnd.github+json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.load(r)


def download(url: str, dest: Path) -> bytes:
    token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    req = urllib.request.Request(url)
    req.add_header("Accept", "application/octet-stream")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(req, timeout=60) as r:
        data = r.read()
    dest.write_bytes(data)
    return data


def chart_metadata(blob: bytes) -> dict[str, str]:
    """Pull Chart.yaml out of a .tgz without unpacking it anywhere."""
    with tarfile.open(fileobj=io.BytesIO(blob), mode="r:gz") as tf:
        for name in tf.getnames():
            # A packaged chart is always <chartname>/Chart.yaml at depth 1.
            if name.count("/") == 1 and name.endswith("/Chart.yaml"):
                member = tf.extractfile(name)
                if member is None:
                    continue
                return parse_yaml(member.read().decode("utf-8"))
    raise ValueError("no Chart.yaml at depth 1 in the archive")


def parse_yaml(text: str) -> dict:
    """Chart.yaml is flat enough that a real YAML parser would be a dependency for five keys.

    Only scalar `key: value` lines are read; `version` and `appVersion` are the two that matter and both
    are plain strings or plain unquoted scalars in this chart.
    """
    out: dict[str, str] = {}
    for line in text.splitlines():
        if not line or line.startswith(("#", " ")) or ":" not in line:
            continue
        k, _, v = line.partition(":")
        v = v.strip().strip('"').strip("'")
        if k and v:
            out[k.strip()] = v
    return out


def main() -> int:
    repo = DEFAULT_REPO
    site = Path("site")
    base = DEFAULT_BASE
    args = sys.argv[1:]
    while args:
        a = args.pop(0)
        if a == "--repo":
            repo = args.pop(0)
        elif a == "--site":
            site = Path(args.pop(0))
        elif a == "--base-url":
            base = args.pop(0)

    out_dir = site / "charts"
    out_dir.mkdir(parents=True, exist_ok=True)

    releases = api(f"/repos/{repo}/releases?per_page=100")
    entries: dict[str, list[dict]] = {}
    kept: list[str] = []

    for rel in releases:
        tag = rel.get("tag_name") or ""
        if rel.get("draft"):
            continue
        asset = next(
            (a for a in rel.get("assets") or [] if a["name"].startswith("byre-") and a["name"].endswith(".tgz")),
            None,
        )
        if asset is None:
            # Tags cut before the chart was packaged (v0.4.1 and earlier) simply have no chart.
            print(f"  {tag}: no chart asset, skipped", file=sys.stderr)
            continue

        blob = download(asset["browser_download_url"], out_dir / asset["name"])
        meta = chart_metadata(blob)
        version = meta.get("version", "")
        if not version:
            print(f"  {tag}: chart has no version, skipped", file=sys.stderr)
            continue

        entries.setdefault(meta.get("name", "byre"), []).append(
            {
                "apiVersion": meta.get("apiVersion", "v2"),
                "appVersion": meta.get("appVersion", ""),
                "description": meta.get("description", ""),
                "digest": "sha256:" + hashlib.sha256(blob).hexdigest(),
                "name": meta.get("name", "byre"),
                "type": meta.get("type", "application"),
                "urls": [f"{base}/{asset['name']}"],
                "version": version,
            }
        )
        kept.append(asset["name"])

    if not entries:
        print("no charts collected; leaving the repository absent rather than publishing an empty index")
        return 0

    # helm requires newest-first ordering inside each chart's version list.
    def key(v: dict) -> tuple:
        return tuple(int(p) if p.isdigit() else 0 for p in v["version"].replace("-", ".").split("."))

    for chart in entries.values():
        chart.sort(key=key, reverse=True)

    index = {
        "apiVersion": "v1",
        "entries": entries,
        "generated": __import__("datetime").datetime.now(
            __import__("datetime").timezone.utc
        ).strftime("%Y-%m-%dT%H:%M:%SZ"),
    }
    (out_dir / "index.yaml").write_text(
        json.dumps(index, indent=2) + "\n", encoding="utf-8"
    )

    # Written for humans reading the directory and for the smoke test in ci.yml.
    versions = ", ".join(v["version"] for vs in entries.values() for v in vs)
    print(f"chart repository: {len(kept)} package(s) [{versions}] -> {out_dir}/index.yaml")
    for name in kept:
        print(f"  {out_dir / name}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
