# Web console visual review record (Round 1 and Round 2)

Scope: the four README candidate screenshots under `docs/assets/` generated from the final React
build (`PR #152`, embedded `cmd/byre/web/dist`):

- `web-console-overview.en.png` (1440×960)
- `web-console-overview.zh-CN.png` (1440×960)
- `web-console-lease-details.en.png` (480×960, drawer element capture)
- `web-console-lease-details.zh-CN.png` (480×960, drawer element capture)

All fixtures are synthetic (`ci`, `product`, `sandbox`, `endpoints`); no internal IPs, hostnames or real
user data appear. This file lives in `docs-internal/` and is intentionally outside the published site.

## Round 1: MiniMax-M4 (vision reviewer: `minimax-cn/MiniMax-M4`)

Six real React screenshots were reviewed (`overview.{en,zh-CN}`, `lease-details.{en,zh-CN}`,
`admin-dialog.zh-CN`, `mobile-768.zh-CN`). Result: **P0 = 0, P1 = 2** (the same static-pool issue on the
English and Chinese overview), plus P2 polish notes.

1. **Shared P1 — static pool semantics read as a contradiction.** The `endpoints` row showed an
   "unknown" instance count alongside a green "Healthy" badge while the KPI card read "Backends needing
   attention: 0". Static host lists do not count instances, so making the row a warning would be wrong;
   the capacity cell itself needed neutral wording and an explanation.
2. **P2 notes.** The "Needs attention" count badge had weak pale-yellow contrast; each backend row
   repeated its metric labels instead of sharing one table header; detail labels ("local time and time
   zone", spacing of relative durations, Chinese date format) and disabled danger-button contrast on the
   admin dialog / 768px layout were flagged for polish.

**Fixes applied and verified:** the static `endpoints` capacity cell now renders the neutral label
`Fixed host pool` / `固定主机池` with the explanatory note ("Fixed host pools use configured endpoints
and do not report an instance count…"), Backend capacity uses one consistent column header row
(Instances / Warm pool / Creating / Status), and the label and contrast polish items were applied.

## Round 2: MiniMax-M4 unavailable (`402` / `1008`), independent multimodal review instead

When Round 2 was attempted, MiniMax-M4 was **unavailable**: the API returned
`402 insufficient_balance_error (1008)`. This was an account/balance failure, not a model verdict.
Review switched to an independent vision-capable submodel (Kimi multimodal). **MiniMax-M4 did not run
Round 2 or the final acceptance pass.**

- **Independent visual pass 1 (4 README candidates): P0 = 0, P1 open.** Findings:
  - Overview en/zh: the new Backend capacity header labels were offset ~22–27px from the numeric cells,
    and the trailing `↗` affordance sat outside the aligned Status column.
  - Lease details en/zh: the README full-page capture sliced the background table mid-column under the
    modal overlay (`x≈960` cut filter and refresh text), and the row matching `?selected=` had no
    selected-row highlight to connect it to the open drawer.
  - P2: duplicate "最近活动" labels, sidebar tagline echoing the Overview subtitle verbatim, and an
    awkward reclaim-rule phrasing when active connections are already zero.
- **Fixes after visual pass 1:** aligned `th`/`td` column rules, moved the open action into the aligned
  Status cell, added a visible selected-row state for the lease whose drawer is open, separated the
  relative vs. local absolute activity labels and clarified the reclaim-rule copy, and changed
  `scripts/capture-docs.mjs` so the README lease-detail images are **element captures of the drawer
  (`role="dialog"`)** (480×960) rather than cropped full-page screenshots.
- **Final review (independent multimodal reviewer, two follow-up passes to convergence): P0 = 0 and
  P1 = 0 on all four final images.** Worker C also visually spot-checked
  `web-console-overview.en.png` (clean three-view navigation, read-only badge, `Fixed host pool` label,
  aligned capacity columns) before embedding it.
