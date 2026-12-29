"""Attach a recorded demo to any page with one line.

A page opts in with a standalone line:

    <!-- demo: onboarding-lease-proof -->
    <!-- demo: onboarding-lease-proof script-only -->
    <!-- demo: onboarding-lease-proof replay-only -->

The default expands to both halves of the dual track: the replay iframe and a collapsible block
holding the agent-ready script that was exported from the same scenario. `script-only` and
`replay-only` keep one half.

Where the pieces come from:

    demos/<id>.json                        the scenario (checked in)
    docs/.generated/demos/<id>.html        built by `scripts/demo_kit.py build-all demos -o docs/.generated/demos`
    docs/.generated/demos/<id>.agent.sh    the same command, exported by the same build

`on_post_build` copies that directory to `<site_dir>/demos/`, so a replay is served from
`/demos/<id>.html` at the site root. The i18n plugin rewrites asset file names that live under
`docs/`, which is why the replays are published from the site root instead of `docs/assets/`.

Nothing from a scenario is emitted unescaped: the script text goes through `html.escape`, and the
iframe only ever carries the scenario id, which the directive syntax restricts to `[a-z0-9-]`.

Language: a page whose source is `<name>.zh.md` gets `?lang=zh`, everything else `?lang=en`. That
is a property of the source file, so the same directive in the two files of a pair produces two
correct embeds without any per-page configuration.
"""

from __future__ import annotations

import html
import json
import re
import shutil
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCENARIO_DIR = ROOT / "demos"
BUILD_DIR = ROOT / "docs" / ".generated" / "demos"

DIRECTIVE_RE = re.compile(
    r"^\s{0,3}<!--\s*demo:\s*([a-z0-9][a-z0-9-]*)\s*(script-only|replay-only)?\s*-->$")
FENCE_RE = re.compile(r"^\s{0,3}(`{3,}|~{3,})\s*$")
FENCE_OPEN_RE = re.compile(r"^\s{0,3}(`{3,}|~{3,})(.*)$")

LABELS = {
    "en": {
        "summary": "Run the commands (agent-ready)",
        "missing": "This demo has not been built yet. Run: python3 scripts/demo_kit.py build-all "
                   "demos -o docs/.generated/demos",
        "title": "byre demo replay",
    },
    "zh": {
        "summary": "运行这些命令（给 agent 直接执行）",
        "missing": "这个演示还没有构建。请运行：python3 scripts/demo_kit.py build-all demos "
                   "-o docs/.generated/demos",
        "title": "byre 演示回放",
    },
}

IFRAME_STYLE = ("width:100%;height:640px;border:1px solid var(--md-default-fg-color--lightest);"
                "border-radius:10px")


class DemoEmbedError(Exception):
    """A directive that cannot be resolved. Fails the build on purpose."""


def page_lang(page) -> str:
    src_uri = ""
    file = getattr(page, "file", None)
    if file is not None:
        src_uri = getattr(file, "src_uri", "") or ""
    return "zh" if src_uri.endswith(".zh.md") else "en"


def root_prefix(page) -> str:
    """Relative path from the page's own URL back to the site root."""
    url = getattr(page, "url", "") or ""
    url = url.split("#", 1)[0].split("?", 1)[0]
    if url.endswith(".html"):
        url = url[: -len(".html")]
    depth = len([segment for segment in url.split("/") if segment])
    return "../" * depth


def scenario_title(scenario_id: str, lang: str) -> str:
    path = SCENARIO_DIR / (scenario_id + ".json")
    if not path.is_file():
        raise DemoEmbedError("<!-- demo: %s --> has no scenario at demos/%s.json"
                             % (scenario_id, scenario_id))
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        raise DemoEmbedError("demos/%s.json cannot be read: %s" % (scenario_id, exc))
    title = data.get("title")
    if isinstance(title, dict) and isinstance(title.get(lang), str):
        return title[lang]
    return LABELS[lang]["title"]


def read_script(scenario_id: str):
    path = BUILD_DIR / (scenario_id + ".agent.sh")
    if not path.is_file():
        return None
    return path.read_text(encoding="utf-8")


def iframe_html(scenario_id: str, lang: str, prefix: str, title: str) -> str:
    src = "%sdemos/%s.html?lang=%s" % (prefix, scenario_id, lang)
    return ('<div class="demo-embed"><iframe class="demo-frame" src="%s" title="%s" loading="lazy" '
            'style="%s"></iframe></div>'
            % (html.escape(src, quote=True), html.escape(title, quote=True), IFRAME_STYLE))


def details_html(script: str, lang: str) -> str:
    # A blank line would end the raw HTML block and hand the rest to markdown, so an empty line
    # becomes a line holding one space: same height inside <pre>, still one HTML block.
    body = "\n".join(line if line else " " for line in script.split("\n"))
    return ('<details class="demo-script"><summary>%s</summary><pre><code>%s</code></pre></details>'
            % (html.escape(LABELS[lang]["summary"], quote=True), html.escape(body, quote=False)))


def missing_html(lang: str) -> str:
    return ('<div class="demo-missing"><p>%s</p></div>'
            % html.escape(LABELS[lang]["missing"], quote=False))


def render(scenario_id: str, variant, lang: str, prefix: str) -> str:
    parts = []
    title = scenario_title(scenario_id, lang)
    if variant != "script-only":
        parts.append(iframe_html(scenario_id, lang, prefix, title))
    if variant != "replay-only":
        script = read_script(scenario_id)
        parts.append(details_html(script, lang) if script is not None else missing_html(lang))
    return "\n".join(parts)


def rewrite(markdown: str, lang: str, prefix: str) -> str:
    """Expand every directive that is not inside a fenced code block."""
    out = []
    fence = None
    for line in markdown.split("\n"):
        if fence is None:
            opening = FENCE_OPEN_RE.match(line)
            if opening:
                fence = (opening.group(1)[0], len(opening.group(1)))
                out.append(line)
                continue
            directive = DIRECTIVE_RE.match(line)
            if directive:
                out.append(render(directive.group(1), directive.group(2), lang, prefix))
                continue
            out.append(line)
        else:
            closing = FENCE_RE.match(line)
            if closing and closing.group(1)[0] == fence[0] and len(closing.group(1)) >= fence[1]:
                fence = None
            out.append(line)
    return "\n".join(out)


def on_page_markdown(markdown, page=None, config=None, files=None):
    if "<!-- demo:" not in markdown:
        return markdown
    return rewrite(markdown, page_lang(page), root_prefix(page))


def on_post_build(config=None):
    site_dir = Path((config or {}).get("site_dir", ROOT / "site"))
    if not BUILD_DIR.is_dir():
        print("demo_embed: nothing to publish (%s does not exist)" % BUILD_DIR, file=sys.stderr)
        return
    target = site_dir / "demos"
    target.mkdir(parents=True, exist_ok=True)
    for item in sorted(BUILD_DIR.iterdir()):
        if item.is_file() and item.suffix in (".html", ".sh"):
            shutil.copy2(item, target / item.name)
