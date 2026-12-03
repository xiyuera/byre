#!/usr/bin/env python3
"""Measure the properties that make Chinese documentation read like a machine wrote it.

The metrics exist because "this reads like AI" is not actionable and "the bold count is 7.4 per
thousand characters" is. Two of them catch almost everything seen in this repository:

  * bold-phrases standing in for headings ("**1. Build.**" above a code block; a numbered list where
    every item is "**short noun.** explanation"), and
  * meta descriptions padded to a length limit by listing the page's own section headings.

The denominator is Han characters only. Dividing by total characters and by Han characters differ by
roughly a factor of six for the same file -- a mixed-language page with code blocks can pass one rule and
fail the other, so the unit is fixed here and stated in every report.

Noise is excluded the same way everywhere: fenced code, inline code, tables, list markers, headings,
image alt text and link URLs do not count as prose. Without that, pasting more examples lowers the score.

Ratchet, not a target: the baseline is generated from the repository as it is, and a later commit may
only make a number better. Loosening it means editing the baseline file, so the decision shows up in a
diff instead of happening silently.

  prose-metrics.py FILE...          print a table
  prose-metrics.py --update         rewrite the baseline from the current tree
  prose-metrics.py --check          compare against the baseline; exit 1 if anything got worse
"""
from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BASELINE = ROOT / "docs" / ".prose-baseline.json"

# Thresholds that are facts about the text rather than about a particular file, so they are asserted
# directly instead of ratcheted. A description longer than this is truncated by every search engine.
MAX_DESCRIPTION = 100
# A heading longer than this is either a sentence wearing a heading, or a heading that swallowed the
# paragraph after it -- which is exactly what happened once when bold runs were rewritten as `###` without
# a blank line. Density metrics cannot see it, because the long line is excluded from prose as a heading.
#
# 50, not 40, because these pages are Chinese: 40 Han characters carry what 80+ Latin characters do, and
# every English heading of that length would pass here only because this script reads `*.zh.md` alone. Yet
# length is still only a proxy, so `SWALLOWED` below checks the actual symptom -- a sentence terminator
# inside a heading, with text after it, is a paragraph that lost its blank line, whatever its length.
MAX_HEADING = 50
SWALLOWED = re.compile(r"。\s*\S")
# Only h2-h4: the page title (h1) is allowed to be a description of the page, and it never appears in a
# table of contents, so a long one costs the reader nothing.
# Bold beyond this is emphasis inflation: at 8 the page has roughly one bold run every 125 characters.
MAX_BOLD = 8.0
# Comment dashes ("——") are ordinary Chinese punctuation, but a run of them in prose is the shape of a
# translated English em-dash. Tables use them to separate a value from its explanation and are excluded.
MAX_DASH = 15.0

HAN = re.compile(r"[\u4e00-\u9fff]")


def strip_noise(text: str) -> str:
    text = re.sub(r"```.*?```", "", text, flags=re.S)
    text = re.sub(r"`[^`]*`", "", text)
    text = re.sub(r"^\s*\|.*$", "", text, flags=re.M)
    text = re.sub(r"^\s*[-*+]\s.*$", "", text, flags=re.M)
    text = re.sub(r"^\s*\d+\.\s.*$", "", text, flags=re.M)
    text = re.sub(r"^#.*$", "", text, flags=re.M)
    text = re.sub(r"!\[[^\]]*\]\([^)]*\)", "", text)
    return re.sub(r"\]\([^)]*\)", "]", text)


def metrics(path: Path) -> dict:
    raw = path.read_text(encoding="utf-8")
    body = strip_noise(raw)
    han = len(HAN.findall(body))
    bold = len(re.findall(r"\*\*[^*]+\*\*", body))
    dash = body.count("——") + len(re.findall(r"\s—\s", body))
    sents = [x for x in re.split(r"[。！？；\n]+", body) if len(HAN.findall(x)) >= 4]
    lens = [len(HAN.findall(x)) for x in sents]
    desc = re.search(r'^description:\s*"(.*?)"\s*$', raw[:2000], re.M | re.S)

    # Headings measured on the raw file minus code fences: a shell comment starts with `#`, and a line like
    # `# 256 SHA256:... you@laptop (ED25519)` is 77 characters of "heading" that no reader ever sees as one.
    # An explicit `{#anchor}` comes off too -- it is a link target, not prose. So does inline code: a
    # heading like "### If the controller predates `additionalPodMetadata`" is 17 visible characters plus
    # one 24-character identifier, and counting the identifier as prose made a short heading look like a
    # paragraph that had been swallowed. The metric exists to catch that accident, so it must measure
    # what a reader reads.
    no_code = re.sub(r"```.*?```", "", raw, flags=re.S)
    headings = [re.sub(r"\{#.*?\}", "", h).strip() for h in re.findall(r"^#{2,4} (.+)$", no_code, re.M)]
    visible = [re.sub(r"`[^`]*`", "x", h) for h in headings]

    return {
        "han": han,
        "bold": round(bold / han * 1000, 2) if han else 0.0,
        "dash": round(dash / han * 1000, 2) if han else 0.0,
        "avg_sentence": round(sum(lens) / len(lens), 1) if lens else 0.0,
        "long_sentences": sum(1 for n in lens if n > 80),
        "description": len(desc.group(1)) if desc else 0,
        "long_heading": max((len(h) for h in visible), default=0),
        "swallowed": [h for h in headings if SWALLOWED.search(h)],
    }


def targets() -> list[Path]:
    # glob, not a whitelist: a new page that never enters the table is the failure mode a whitelist
    # creates, and anyone can add a line to one to silence it.
    return sorted(ROOT.glob("docs/**/*.zh.md"))


def report(files: list[Path]) -> dict:
    out = {}
    print("  %-44s %5s %6s %6s %6s %5s %4s" % ("file", "han", "bold", "dash", "avg", "desc", ">80"))
    for f in files:
        m = metrics(f)
        if m["han"] < 150:
            continue
        out[str(f.relative_to(ROOT))] = m
        print("  %-44s %5d %6.1f %6.1f %6.1f %5d %4d" % (
            str(f.relative_to(ROOT)).replace("docs/", ""), m["han"], m["bold"], m["dash"],
            m["avg_sentence"], m["description"], m["long_sentences"]))
    return out


def check(files: list[Path]) -> int:
    if not BASELINE.exists():
        print("error: %s is missing; run --update once and commit it" % BASELINE, file=sys.stderr)
        return 2
    base = json.loads(BASELINE.read_text())
    bad = 0
    for f in files:
        rel = str(f.relative_to(ROOT))
        m = metrics(f)
        if m["han"] < 150:
            continue
        old = base.get(rel)
        # A page in the baseline is judged against its own recorded value, not against MAX_BOLD: the
        # absolute ceiling is what a page has to clear the first time, and the baseline is what says
        # "this one was considered and accepted". Without that distinction a faithful translation of
        # English prose can never pass -- it carries the source's bold count over a denominator
        # (Han characters) half the size, so the same emphasis always scores higher. Pages that are
        # not in the baseline still meet the ceiling on their first commit.
        bold_limit = old["bold"] + 0.05 if old else MAX_BOLD
        dash_limit = old["dash"] + 0.05 if old else MAX_DASH
        if m["description"] > MAX_DESCRIPTION:
            print("  %-44s description %d chars > %d" % (rel.replace("docs/", ""), m["description"], MAX_DESCRIPTION))
            bad += 1
        if m["bold"] > bold_limit:
            print("  %-44s bold %.1f/1k > %.1f%s" % (rel.replace("docs/", ""), m["bold"], bold_limit,
                  "" if old else " (new page, ceiling)"))
            bad += 1
        if m["long_heading"] > MAX_HEADING:
            print("  %-44s heading %d chars > %d (did a paragraph get swallowed?)"
                  % (rel.replace("docs/", ""), m["long_heading"], MAX_HEADING))
            bad += 1
        for h in m["swallowed"]:
            print("  %-44s heading contains a sentence break, so a paragraph lost its blank line: %s"
                  % (rel.replace("docs/", ""), h[:60]))
            bad += 1
        if m["dash"] > dash_limit:
            print("  %-44s dash %.1f/1k > %.1f%s" % (rel.replace("docs/", ""), m["dash"], dash_limit,
                  "" if old else " (new page, ceiling)"))
            bad += 1
        if old is None:
            print("  %-44s new file: add it to the baseline with --update" % rel.replace("docs/", ""))
            bad += 1
    if bad:
        print("\n%d regression(s). Either fix the prose or edit %s deliberately." % (bad, BASELINE.name), file=sys.stderr)
        return 1
    print("prose: no regressions")
    return 0


def update(files: list[Path]) -> int:
    dirty = subprocess.run(["git", "status", "--porcelain", "docs"],
                           cwd=ROOT, capture_output=True, text=True).stdout.strip()
    if dirty:
        # A baseline taken from a tree with uncommitted prose makes the ratchet meaningless: the next
        # commit compares against numbers that describe a draft.
        print("error: docs/ has uncommitted changes; commit the prose first, then regenerate the baseline",
              file=sys.stderr)
        return 2
    data = {}
    for f in files:
        m = metrics(f)
        if m["han"] >= 150:
            data[str(f.relative_to(ROOT))] = m
    BASELINE.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print("baseline rewritten: %d entries" % len(data))
    return 0


def main() -> int:
    args = sys.argv[1:]
    files = targets()
    if not args:
        report(files)
        return 0
    if args[0] == "--update":
        return update(files)
    if args[0] == "--check":
        return check(files)
    report([Path(a).resolve() for a in args])
    return 0


if __name__ == "__main__":
    sys.exit(main())
