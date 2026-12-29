# demos/ — scenario-to-demo kit

A **scenario** is one real recorded session, written down as JSON: chat bubbles, terminal commands
and terminal output, each stamped with the offset at which it really happened. From one scenario
this kit builds two things from the same source:

* a self-contained **replay page** (dark terminal + chat columns, typewriter rhythm, play/pause,
  scrubber, bilingual chrome, reduced-motion static state), and
* an **agent-ready script** containing only the commands the scenario marks `runnable`.

The engine is `scripts/demo_kit.py` (standard library only, deterministic) and the embedding hook
is `hooks/demo_embed.py`.

```
demos/<id>.json          the scenario (committed)
demos/schema.json        the contract (generated from the engine; a test fails if they drift)
demos/test_demo_kit.py   the tests
scripts/demo_kit.py      validate / build / build-all / verify
hooks/demo_embed.py      <!-- demo: <id> --> in any page
```

## The one rule

**Every line of terminal output comes from a real recorded session.** A scenario is a transcript,
not a mock-up. Concretely:

* terminal `command` and `output` text is verbatim and locale-independent — never reworded,
  re-wrapped or "cleaned up";
* anything you leave out is marked with an explicit `block` step carrying `elided: true`
  (`{"t": 12, "track": "terminal", "kind": "block", "text": "⋯", "elided": true}`). Silently
  shortening a block is the failure mode this rule exists to prevent;
* chat bubbles carry the real question and answer; a bubble may be `{en, zh}` when both exist, or
  one string when the session only ever said it in one language;
* `provenance` says where the transcript came from, on what date, on what machine, and what was
  normalized. Command lines that were run from a helper script may be written in a canonical form
  (`$HOME` → `~`, a key variable inlined): mark those steps `canonicalized: true` and explain the
  normalization in `provenance.notes`.

`validate` enforces the mechanical half of this: it rejects a scenario whose strings contain any
forbidden pattern (see below) and rejects an assertion that does not appear in the track it names.

## Quick start

```bash
python3 scripts/demo_kit.py --schema          # the contract
python3 scripts/demo_kit.py --example         # a minimal valid scenario to copy
python3 scripts/demo_kit.py --forbidden       # the patterns validate() rejects

python3 scripts/demo_kit.py validate demos/onboarding-lease-proof.json
python3 scripts/demo_kit.py build    demos/onboarding-lease-proof.json -o /tmp/out.html --json
python3 scripts/demo_kit.py verify   demos/onboarding-lease-proof.json /tmp/out.html

python3 scripts/demo_kit.py build-all demos -o docs/.generated/demos
python3 -m unittest discover -s demos -v
```

`build` and `build-all` write `<id>.html` and `<id>.agent.sh`. Same input, byte-identical output:
two builds of one scenario have the same sha256, and `verify` re-derives the schedule to prove the
page was not hand-edited.

`verify` runs static checks (data block escapes, assertions present, no forbidden strings in the
scenario or the page, no markup assignment in the runtime) and, when a chromium is on `PATH`,
browser checks: the final state renders every line, reduced motion renders the final state without
animating, autoplay reveals content, and no page error is raised. Use `--no-browser` where no
browser exists; the report says which checks ran.

Exit codes: `0` clean, `1` findings, `2` usage or setup error. `build-all` is atomic — if any
scenario fails validation it builds nothing and exits 2. It reads every `*.json` in the
directory except JSON Schema documents (a file that declares `$schema` or `$id`), so
`demos/schema.json` can live next to the scenarios.

## Scenario reference

Top level (unknown keys are rejected):

| field | required | meaning |
| --- | --- | --- |
| `schema` | yes | always `"byre-demo-scenario/1"` |
| `id` | yes | `^[a-z0-9][a-z0-9-]*$`; also the output file name and the directive id |
| `version` | yes | integer >= 1; bump it when the recorded content changes |
| `title`, `caption` | yes | `{en, zh}`, non-empty |
| `subtitle`, `pipeline` | no | `{en, zh}`; the header chip and the footer line |
| `provenance` | yes | `{source, date, environment{os, kernel?, arch, docker_version, disk_before_mb}, notes}` |
| `clock` | yes | `{start: "HH:MM:SS", tz?}` — the wall clock at `t = 0` |
| `locale_default` | yes | `"zh"` or `"en"` |
| `playback` | no | overrides for `max_gap_ms`, `min_gap_ms`, `cps`, `chat_cps`, `out_stagger_ms`, `settle_ms`, `paste_ms`, `report_ms`, `note_ms`, `block_ms`, `tail_ms` |
| `ui` | no | `{en: {...}, zh: {...}}` chrome-string overrides (known keys only) |
| `script_lang` | no | language of the exported script's comments, default `en` |
| `script_header` | no | `{en, zh}` comment block at the top of the exported script |
| `metrics` | no | free-form `{name: string|number|boolean}` — the measured numbers |
| `assertions` | no | `[{id, expect, track?, note?}]`; `expect` must appear in that track |
| `steps` | yes | non-empty array, see below |

Step (unknown keys are rejected):

| field | required | meaning |
| --- | --- | --- |
| `t` | yes | offset from the start of the session: seconds, or `"mm:ss"`. Must never go backwards |
| `track` | yes | `chat-user`, `chat-agent`, `terminal` or `note` |
| `kind` | yes | `message` (chat and note), `command`, `output` or `block` (terminal) |
| `text` | yes | terminal: one verbatim string. chat/note: a string, or `{en, zh}` |
| `mode` | no | chat: `type` (default), `paste`, `report`. note: `sticky` (default), `transient` |
| `column` | no | note only: `chat` (default) or `terminal` |
| `elided` | no | terminal `output`/`block` only; a `block` must set it to `true` |
| `highlight` | no | terminal `output` only: substrings whose lines render highlighted |
| `pause_ms` | no | extra playback pause after the step (0–20000) |
| `runnable` | no | terminal `command` only: export this command into the `.agent.sh` |
| `section` | no | runnable only: `setup`, `verify` (default) or `cleanup` |
| `why` | no | runnable only: `{en, zh}` — becomes the comment above the command |
| `expect_exit` | no | runnable only: the exit code the session observed; a non-zero one is asserted in the script |
| `canonicalized` | no | terminal `command` only: the command line was normalized |
| `src` | no | where in the transcript this step came from |

Rules the validator enforces beyond the types: `t` is monotonic non-decreasing; the scenario has
at least one terminal step and at least one terminal output step; terminal text is a string, never
a localized object; a `block` declares `elided: true`; a `runnable` command may not escalate
privileges, evaluate a shell string, pipe into a shell, or delete recursively from the filesystem
root.

## Forbidden strings

`validate` and `verify` reject the patterns printed by `--forbidden`: the private-infrastructure
list copied from `scripts/check-agent-surface.py` (private IPv4 ranges, internal hostnames, the
internal port, host data paths, bot accounts) plus the evaluation-harness vocabulary. A scenario
that passes here is safe to publish on the same surfaces that gate checks.

## Playback

The engine turns real offsets into playback milliseconds with integer arithmetic: each step gets
its own typing/stagger duration, and the idle gap before it is `clamp(real gap - previous
duration, min_gap_ms, max_gap_ms)`. The defaults (`max_gap_ms` 2000, 90 cps) make a ten-minute
session replay in roughly a minute and a half; the clock in the header still shows the real wall
clock, because it is computed from `clock.start` plus the real offset. Query parameters:
`?lang=en|zh`, `?t=<ms>` (seek), `?noplay` (do not autoplay).

Embedding: when `window.self !== window.parent` the page hides its own language toggle, accepts
`{type: "byre-demo-lang", lang}` messages from the parent and posts its own language back with the
same message shape.

## One line on any page

Add a standalone line to any markdown page, in either language file of a pair:

```markdown
<!-- demo: onboarding-lease-proof -->
<!-- demo: onboarding-lease-proof script-only -->
<!-- demo: onboarding-lease-proof replay-only -->
```

The default expands to both halves: the replay iframe (`/demos/<id>.html?lang=<page locale>`) and
a collapsible block with the exported script. `script-only` and `replay-only` keep one half. The
locale comes from the source file name: `*.zh.md` -> `?lang=zh`, everything else -> `?lang=en`.

The hook never expands a directive inside a fenced code block or an indented code block, so a page
may document the syntax above. An id with no `demos/<id>.json` fails the build on purpose; a
scenario whose artifacts were not built leaves a visible placeholder instead of breaking the docs
build.

Replays are published from the site root (`on_post_build` copies `docs/.generated/demos/` to
`<site_dir>/demos/`) rather than from `docs/assets/`, because the i18n plugin rewrites asset file
names under `docs/`.

## Adding a scenario

1. **Record.** Run the thing for real on a throwaway machine and keep the untruncated transcript.
   Note the wall clock at the moment the session starts, the OS/arch, the docker version and the
   free disk before the run.
2. **Write `demos/<id>.json`.** Start from `--example`. Copy output lines verbatim; mark every trim
   with an `elided` block; mark canonicalized command lines; fill `provenance`, `metrics` and
   `assertions` (one assertion per fact the page claims).
3. **Flag the runnable commands.** Only `runnable: true` commands reach the exported script, so a
   verification-only `echo` or a path that only existed on the recording host never becomes advice
   to a reader. Give each one a `section` and a `why`.
4. **Validate and build.** `validate` -> `build` -> `verify` (with a browser if you have one). Read
   the replay once; the terminal column is the part readers trust.
5. **Publish.** `python3 scripts/demo_kit.py build-all demos -o docs/.generated/demos`, then add
   `<!-- demo: <id> -->` to the pages that should carry it. Build artifacts are not committed.

## Tests

```bash
python3 -m unittest discover -s demos -v
```

39 tests: schema rejection (missing track, backwards `t`, unknown kind, unknown keys, localized
terminal text, undeclared elision, dangling assertion), forbidden strings in both the scenario and
the built page, the XSS string `</script><script>alert(1)</script>` (never reaches the data block
unescaped, renders as text, adds no script element), determinism, atomic `build-all`, script
export, and the hook (locale detection, relative root, escaping, fenced and indented code blocks,
unknown id, `on_post_build`). The browser-backed tests skip themselves without a chromium.

## Not wired yet

CI does not run `build-all` yet — that is a four-line follow-up in `.github/workflows/ci.yml`
(`python3 scripts/demo_kit.py build-all demos -o docs/.generated/demos` before the docs build).
Until then a page that carries a directive shows the placeholder in a CI-built site, and the
replays are built by hand.
