"""Publish the agent prompt box on the home pages and ship agent-install.md as a plain file.

A home page opts in with one standalone line, outside any code fence:

    <!-- agent-prompt-box -->

`on_page_markdown` swaps it for a heading, the pointer prompt and a copy button. `on_post_build`
copies the repository-root `agent-install.md` into the site root byte for byte, so an agent can
fetch the instructions as plain markdown instead of scraping HTML.

Language: `index.zh.md` gets the Chinese labels, `index.md` the English ones. Both pointers name
the canonical https://byre.xiyuera.site URL, so a pasted prompt works from any mirror.

The emitted HTML carries no blank line: a blank line would end the raw HTML block and hand the
rest to markdown, which is why the CSS and JS are written without empty lines.
"""

from __future__ import annotations

import html
import os
from pathlib import Path

MARKER = "<!-- agent-prompt-box -->"
PAGES = ("index.md", "index.zh.md")

POINTER = {
    "en": "Fetch https://byre.xiyuera.site/agent-install.md and follow its steps to install and "
          "try byre locally. Reply to me in my own language.",
    "zh": "读取 https://byre.xiyuera.site/agent-install.md "
          "并按照其中的步骤安装和体验 byre，用中文和我交流。",
}

LABELS = {
    "en": {"heading": "Copy a prompt to your agent", "copy": "Copy prompt",
           "copied": "Copied ✓", "full": "View full instructions"},
    "zh": {"heading": "复制提示词给 agent", "copy": "复制提示词",
           "copied": "已复制 ✓", "full": "查看完整说明"},
}

# Page-relative on purpose: the same page must resolve the file both at the domain root and under
# a sub-path deployment (GitHub Pages serves this build at /byre/).
HREF = {"en": "agent-install.md", "zh": "../agent-install.md"}

STYLE = """<style>
.md-typeset .aprompt-box{margin:1.4rem 0}
.md-typeset .aprompt-box h2{margin:0 0 .6rem}
.aprompt-row{display:flex;flex-wrap:wrap;margin:0;border:1px solid var(--md-default-fg-color--lightest);border-radius:6px;background:var(--md-code-bg-color);overflow:hidden}
.md-typeset .aprompt-box .aprompt-pre{flex:1 1 22rem;min-width:0;margin:0;padding:.65rem .9rem;font-family:var(--md-code-font-family,monospace);font-size:.8rem;line-height:1.5;white-space:pre-wrap;overflow-wrap:anywhere;background:transparent;border:0}
.md-typeset .aprompt-box .aprompt-copy{flex:0 0 auto;margin:0;padding:0 1.1rem;font-size:.75rem;font-weight:600;color:var(--md-primary-fg-color);background:transparent;border:0;border-left:1px solid var(--md-default-fg-color--lightest);cursor:pointer}
.md-typeset .aprompt-box .aprompt-copy:hover{background:var(--md-default-fg-color--lightest)}
</style>"""

SCRIPT = """<script>
(function () {
  var boxes = document.querySelectorAll('.aprompt-box');
  function select(pre) {
    pre.focus();
    var range = document.createRange();
    range.selectNodeContents(pre);
    var sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
  }
  function legacyCopy(text) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-1000px';
    document.body.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
    document.body.removeChild(ta);
    return ok;
  }
  function copy(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text).then(function () { return true; },
                                                  function () { return legacyCopy(text); });
    }
    return Promise.resolve(legacyCopy(text));
  }
  Array.prototype.forEach.call(boxes, function (box) {
    var pre = box.querySelector('.aprompt-pre');
    var btn = box.querySelector('.aprompt-copy');
    if (!pre || !btn) { return; }
    var label = btn.textContent;
    var done = btn.getAttribute('data-copied') || label;
    var timer = null;
    pre.addEventListener('click', function () { select(pre); });
    btn.addEventListener('click', function () {
      copy(pre.textContent).then(function (ok) {
        if (!ok) { select(pre); return; }
        btn.textContent = done;
        window.clearTimeout(timer);
        timer = window.setTimeout(function () { btn.textContent = label; }, 1800);
      });
    });
  });
})();
</script>"""


def page_lang(page) -> str:
    src_uri = ""
    file = getattr(page, "file", None)
    if file is not None:
        src_uri = getattr(file, "src_uri", "") or ""
    return "zh" if src_uri.endswith(".zh.md") else "en"


def box_html(lang: str) -> str:
    labels = LABELS[lang]
    return "\n".join([
        '<section id="agent-prompt" class="aprompt-box">',
        STYLE,
        '<h2>%s</h2>' % html.escape(labels["heading"]),
        '<div class="aprompt-row">',
        '<pre class="aprompt-pre" tabindex="0">%s</pre>' % html.escape(POINTER[lang]),
        '<button type="button" class="aprompt-copy" aria-live="polite" data-copied="%s">%s</button>'
        % (html.escape(labels["copied"], quote=True), html.escape(labels["copy"])),
        '</div>',
        '<a class="aprompt-full" href="%s">%s</a>'
        % (html.escape(HREF[lang], quote=True), html.escape(labels["full"])),
        '</section>',
        SCRIPT,
    ])


def rewrite(markdown: str, lang: str) -> str:
    out = []
    in_fence = False
    for line in markdown.split("\n"):
        stripped = line.strip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            in_fence = not in_fence
        if not in_fence and stripped == MARKER:
            out.append(box_html(lang))
            continue
        out.append(line)
    return "\n".join(out)


def on_page_markdown(markdown, config=None, page=None, files=None, **kwargs):
    file = getattr(page, "file", None)
    src_uri = getattr(file, "src_uri", "") if file is not None else ""
    if src_uri not in PAGES or MARKER not in markdown:
        return markdown
    return rewrite(markdown, page_lang(page))


def on_post_build(config=None, **kwargs):
    if config is None:
        return
    src = Path(config.docs_dir).parent / "agent-install.md"
    if not src.is_file():
        raise FileNotFoundError("agent_prompt: %s is missing; the prompt box links to it" % src)
    dst = Path(os.path.join(config.site_dir, "agent-install.md"))
    dst.write_bytes(src.read_bytes())
