"""Replace each sitemap `<lastmod>` with the page's real last git commit date.

mkdocs-material's sitemap plugin stamps every entry with the build date, so a build that only rewords one
paragraph marks all 52 URLs as "changed today". Search engines discount a lastmod that is always today —
it removes the one signal the field exists to carry.

This hook records, per page, which source file it came from, then rewrites each `<lastmod>` after the build
using `git log` for that file. One `git log --name-only` walk covers the whole tree, so the cost is a single
subprocess regardless of page count.

Falls back silently (leaving build dates in place) when git is unavailable — a source tarball install has
no .git, and a missing lastmod is not worth failing a build over.
"""

import pathlib
import re
import subprocess

# page.url -> source file, relative to docs_dir. Filled during rendering, read after the build.
_page_sources: dict[str, str] = {}


def on_page_context(context, page, config, nav):
    _page_sources[page.url] = page.file.src_path
    return context


def _last_commit_dates(repo_root: pathlib.Path, docs_rel: str) -> dict[str, str]:
    """Map 'docs/foo.md' -> 'YYYY-MM-DD' for every file, newest commit wins."""
    try:
        out = subprocess.run(
            ["git", "log", "--name-only", "--format=@%cI", "--", docs_rel],
            cwd=str(repo_root),
            capture_output=True,
            text=True,
            timeout=60,
        ).stdout
    except (OSError, subprocess.SubprocessError):
        return {}

    dates: dict[str, str] = {}
    current = ""
    for line in out.splitlines():
        if line.startswith("@"):
            current = line[1:].strip()
        elif line.strip() and current:
            # First time a file appears is its most recent commit, since git log is newest-first.
            dates.setdefault(line.strip(), current[:10])
    return dates


def on_post_build(config):
    site_dir = pathlib.Path(config["site_dir"])
    sitemap = site_dir / "sitemap.xml"
    if not sitemap.exists():
        return

    repo_root = pathlib.Path(config["config_file_path"]).resolve().parent
    docs_dir = pathlib.Path(config["docs_dir"]).resolve()
    try:
        docs_rel = docs_dir.relative_to(repo_root).as_posix()
    except ValueError:
        return  # docs outside the repo; nothing to ask git about

    dates = _last_commit_dates(repo_root, docs_rel)
    if not dates:
        return

    site_url = config["site_url"] or ""
    xml = sitemap.read_text(encoding="utf-8")
    updated = 0
    unmatched = 0

    def rewrite(match: re.Match) -> str:
        nonlocal updated, unmatched
        loc, current = match.group(1), match.group(2)
        url = loc[len(site_url):] if loc.startswith(site_url) else loc
        src = _page_sources.get(url)
        if src is None:
            unmatched += 1
            return match.group(0)
        date = dates.get(f"{docs_rel}/{src}")
        if date is None:
            unmatched += 1
            return match.group(0)
        if date != current:
            updated += 1
        return f"<loc>{loc}</loc>\n          <lastmod>{date}</lastmod>"

    rewritten = re.sub(
        r"<loc>(.*?)</loc>\s*<lastmod>(.*?)</lastmod>", rewrite, xml, flags=re.S
    )
    sitemap.write_text(rewritten, encoding="utf-8")
    print(f"  [sitemap-lastmod] {updated} updated, {unmatched} left as build date")
