#!/usr/bin/env python3
"""发布边界门禁：`docs/` 发布，`docs-internal/` 不发布。

`docs_dir: docs` 是这条边界的机制，而机制会被一个方便的提交改掉。这个脚本守三件事：

  1. `docs_dir` 仍然是 `docs`。把它改成仓库根或加一个宽泛的 `exclude_docs`，都会让私有文档上线，
     而站点看起来完全正常。
  2. `docs/` 下每个页面都能从导航到达。2026-12-03 的失败正是「发布了但点不到」：`adr/index.md`
     因为 `navigation.indexes` 被提升为分组落地页，组标题吃掉了它的 label，"Decision records"
     在首页 HTML 里出现零次。页面存在、链接全通、`--strict` 全绿，而读者没有路。
  3. 公开页面不引用私有路径。那种链接在 `--strict` 下会红（文件不在 `docs_dir` 里），但一个
     绝对 URL（`https://github.com/…/docs-internal/…`）不会 —— 于是它会被当成站内链接留给读者。

Exit codes: 0 clean, 1 boundary broken, 2 setup error.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
MKDOCS = ROOT / "mkdocs.yml"

# mkdocs.yml is not plain YAML: it uses `!!python/name:` for callables referenced by extensions
# (`pymdownx.superfences`' fence format). SafeLoader has no constructor for those tags, and a
# boundary check that cannot read the config would report "setup error" forever. Resolve them to
# None -- this script never needs the value, only the key structure.
class _Loader(yaml.SafeLoader):
    pass


_Loader.add_multi_constructor("tag:yaml.org,2002:python/name:", lambda loader, suffix, node: None)
_Loader.add_multi_constructor("tag:yaml.org,2002:python/object", lambda loader, suffix, node: None)

# Pages that are published but deliberately have no nav entry. Keep this list empty if you can:
# every entry is a page a reader can only reach by typing its URL.
NAV_EXEMPT: set[str] = set()


def nav_pages(cfg: dict) -> set[str]:
    """Every .md path the nav points at, relative to docs_dir."""
    out: set[str] = set()

    def walk(node) -> None:
        if isinstance(node, str):
            if node.endswith(".md"):
                out.add(node)
        elif isinstance(node, list):
            for item in node:
                walk(item)
        elif isinstance(node, dict):
            for value in node.values():
                walk(value)

    walk(cfg.get("nav") or [])
    return out


def main() -> int:
    if not MKDOCS.exists():
        print("error: %s not found" % MKDOCS, file=sys.stderr)
        return 2
    try:
        cfg = _Loader(MKDOCS.read_text(encoding="utf-8")).get_single_data()
    except Exception as exc:  # noqa: BLE001 - any parse failure is a setup error
        print("error: cannot parse %s: %s" % (MKDOCS, exc), file=sys.stderr)
        return 2

    bad = 0

    # 1. The boundary itself.
    docs_dir = cfg.get("docs_dir", "docs")
    if docs_dir != "docs":
        print("  docs_dir is %r, expected 'docs' -- private docs under docs-internal/ would be built"
              % docs_dir)
        bad += 1
    if cfg.get("exclude_docs"):
        print("  exclude_docs is set (%r). The boundary is the directory, not a filter: a page that"
              " exists under docs_dir and is excluded here is one edit away from being published."
              % cfg["exclude_docs"])
        print("  Move the file to docs-internal/ instead.")
        bad += 1

    docs = ROOT / "docs"
    if not docs.is_dir():
        print("error: %s not found" % docs, file=sys.stderr)
        return 2

    # 2. Published implies reachable.
    nav = nav_pages(cfg)
    published = {
        str(p.relative_to(docs)).replace("\\", "/")
        for p in docs.rglob("*.md")
        if not p.name.endswith(".zh.md")
    }
    unreachable = sorted(published - nav - NAV_EXEMPT)
    if unreachable:
        print("  published but not in nav (a reader can only reach these by URL):")
        for p in unreachable:
            print("    %s" % p)
        print("  Either add it to mkdocs.yml's nav, or move it to docs-internal/.")
        bad += 1

    stale_nav = sorted(nav - published)
    if stale_nav:
        print("  nav points at pages that do not exist under docs/:")
        for p in stale_nav:
            print("    %s" % p)
        bad += 1

    # 3. Published pages must not *link* into the private tree.
    #
    # A path mention in backticks is fine and is how `contributing.md` tells a contributor where to
    # write an ADR: that reader is going into the repository anyway. What breaks is a link -- the
    # reader clicks, the target is not on the site, and they get the 404 or the GitHub redirect the
    # site is supposed to never hand out. So: markdown links and bare URLs are checked; code spans
    # are not.
    LINK = re.compile(r"\[[^\]]*\]\(([^)]+)\)")
    refs = []
    for p in docs.rglob("*.md"):
        text = p.read_text(encoding="utf-8")
        for m in LINK.finditer(text):
            target = m.group(1)
            if "docs-internal" in target:
                refs.append((str(p.relative_to(ROOT)), target))
        for m in re.finditer(r"https?://[^\s)\]\"']*docs-internal[^\s)\]\"']*", text):
            refs.append((str(p.relative_to(ROOT)), m.group(0)))
    if refs:
        print("  public pages link into the private tree:")
        for path, target in refs:
            print("    %s  ->  %s" % (path, target))
        print("  A reader cannot follow that. Name the decision, not the path.")
        bad += 1

    if bad:
        print("\n%d publishing-boundary problem(s). See docs-internal/publishing.md." % bad,
              file=sys.stderr)
        return 1
    print("ok: %d published page(s), all reachable; private tree not referenced" % len(published))
    return 0


if __name__ == "__main__":
    sys.exit(main())
