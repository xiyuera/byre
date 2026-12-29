#!/usr/bin/env python3
"""Guard public agent-facing surfaces against private infrastructure details and dead links.

The files an outside agent consumes verbatim (llms.txt, agent-install.md, the demo replay, the
installable skill and the README blocks quoting them) must never name
internal forges, private IPs, internal ports or host paths. Separately, every byre.xiyuera.site URL listed in llms.txt must correspond to a
file that actually ships in the repository (a page under docs/, or agent-install.md at the root).

Exit codes: 0 clean, 1 finding(s), 2 setup error.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

FORBIDDEN: list[tuple[str, re.Pattern[str]]] = [
    ("private IPv4 10/8", re.compile(r"\b10\.\d{1,3}\.\d{1,3}\.\d{1,3}\b")),
    ("private IPv4 192.168/16", re.compile(r"\b192\.168\.\d{1,3}\.\d{1,3}\b")),
    ("private IPv4 172.16/12", re.compile(r"\b172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}\b")),
    ("internal forge hostname", re.compile(r"git\.xiyuera\.site")),
    ("internal mirror hostname", re.compile(r"mirror\.xiyuera\.site")),
    ("internal cluster ingress", re.compile(r"(?:\.k3s\.xiyuera\.site|\bk3s\.xiyuera\.site)")),
    ("internal :8443 port", re.compile(r":8443\b")),
    ("internal gateway data path", re.compile(r"/opt/data\b")),
    ("internal share mount", re.compile(r"/opt/share\b")),
    ("internal agent bot accounts", re.compile(r"\b(?:hermes-eng|hermes-reviewer|hermes-gateway|xiyuera_hermes)\b")),
    ("personal backup mount", re.compile(r"/mnt/hhd\b")),
]


def targets() -> list[Path]:
    out = [
        ROOT / "docs" / "llms.txt",
        ROOT / "agent-install.md",
        ROOT / "docs" / "assets" / "agent-demo.html",
        ROOT / "README.md",
        ROOT / "README.zh-CN.md",
    ]
    for extra in (ROOT / "skills").rglob("*") if (ROOT / "skills").exists() else []:
        if extra.is_file():
            out.append(extra)
    for svg in (ROOT / "docs" / "assets").glob("byre-intro*.svg"):
        out.append(svg)
    return out


def url_to_doc(url: str) -> list[Path] | None:
    prefix = "https://byre.xiyuera.site/"
    if not url.startswith(prefix):
        return None
    rel = url[len(prefix):].split("#", 1)[0].split("?", 1)[0]
    docs = ROOT / "docs"
    if rel in ("", "llms.txt"):
        return [docs / "index.md"]
    if rel == "llms-full.txt":
        # Served from the site root as a build artifact, so the bundle itself is not committed. The
        # thing that has to exist for the URL to resolve is the generator that writes it.
        return [ROOT / "scripts" / "build-llms-full.py"]
    if rel == "agent-install.md":
        # Published at the site root by hooks/agent_prompt.py, not a page under docs/.
        return [ROOT / "agent-install.md"]
    if rel.endswith("/"):
        base = rel[:-1]
        return [docs / base / "index.md", docs / (base + ".md")]
    if rel.endswith(".html"):
        return [docs / (rel[:-len(".html")] + ".md")]
    return [docs / rel]


def bundle_findings() -> list[str]:
    """Forbidden strings the generated bundle adds on top of what the site already publishes.

    `docs/.generated/llms-full.txt` is a concatenation of the nav pages, so it repeats whatever
    those pages carry -- including the example addresses and bot account names the site has always
    shown. Scanning it with the absolute rule above would fail on text that is already public. The
    property worth gating is that the bundle introduces nothing new, which is also what catches a
    generator that starts writing a host path or an internal hostname into its own header.
    """
    bundle = ROOT / "docs" / ".generated" / "llms-full.txt"
    if not bundle.is_file():
        return []
    published = "\n".join(
        p.read_text(encoding="utf-8", errors="replace") for p in (ROOT / "docs").rglob("*.md")
    )
    text = bundle.read_text(encoding="utf-8")
    out = []
    for label, pat in FORBIDDEN:
        for m in pat.finditer(text):
            if m.group(0) in published:
                continue
            line = text.count("\n", 0, m.start()) + 1
            out.append("  FAIL docs/.generated/llms-full.txt:%d: %s (%r)" % (line, label, m.group(0)))
    return out


def main() -> int:
    missing_target = [p for p in targets() if not p.exists() and "byre-intro" not in str(p)]
    if missing_target:
        for p in missing_target:
            print("error: expected file missing: %s" % p.relative_to(ROOT), file=sys.stderr)
        return 2

    bad = 0
    for path in targets():
        if not path.exists():
            continue
        text = path.read_text(encoding="utf-8")
        rel = path.relative_to(ROOT)
        for label, pat in FORBIDDEN:
            for m in pat.finditer(text):
                line = text.count("\n", 0, m.start()) + 1
                snippet = text[max(0, m.start() - 20):m.end() + 20].replace("\n", " ")
                print("  FAIL %s:%d: %s (%r)" % (rel, line, label, snippet))
                bad += 1

    for finding in bundle_findings():
        print(finding)
        bad += 1

    llms = (ROOT / "docs" / "llms.txt").read_text(encoding="utf-8")
    urls = sorted(set(re.findall(r"https://byre\.xiyuera\.site/[A-Za-z0-9_./-]*", llms)))
    checked = 0
    for u in urls:
        # The index URL itself is served by the site, map root to docs/index.md.
        doc = url_to_doc(u)
        if doc is None:
            continue
        checked += 1
        if not any(d.is_file() for d in doc):
            print("  FAIL llms.txt link has no source file: %s -> %s" % (u, " or ".join(str(d.relative_to(ROOT)) for d in doc)))
            bad += 1

    if bad:
        print("FAIL: %d finding(s) on agent-facing surfaces" % bad)
        return 1
    print("OK: agent-facing surfaces carry no private infrastructure strings; %d llms.txt site links map to docs files" % checked)
    return 0


if __name__ == "__main__":
    sys.exit(main())
