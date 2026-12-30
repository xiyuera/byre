# Changelog

All notable changes are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

A version is cut when there is something a user would notice. There is no calendar cadence: a release
that contains only "some commits happened" is noise, and a fix that affects users should not wait for a
date. See [docs-internal/release.md](docs-internal/release.md) for the rule and the mechanics.

## [Unreleased]

## [1.5.0] - 2026-12-30

Gateway host keys can rotate without touching clients through an optional OpenSSH host certificate.
The release pipeline builds byte-identically, and the README and docs site now lead with a one-line
prompt that hands installation to a coding agent.

### Added

- **Host certificate support for zero-touch host-key rotation (`host_key_cert`).** When set, the
  gateway presents an OpenSSH host certificate for `host_key`. Clients pin the signing CA once in
  `known_hosts` (`@cert-authority [<host>]:<port> ssh-ed25519 AAAA…`); later key rotations are
  re-signing a new host key with the same CA, with no client change. The rollout keeps a dual-trust
  window: add the `@cert-authority` line while the gateway still presents the plain key, then enable
  `host_key_cert`. Config validation rejects plain keys, user certificates and certificates that do
  not certify `host_key`; startup logs the CA fingerprint. See the operations handbook's rotation
  section and ADR-0019.
- **Agent onboarding surface.** The hosted docs site publishes `/agent-install.md` as a minimal
  self-contained install-and-try guide plus `llms.txt` / `llms-full.txt` as a machine-readable index.
  The homepage and README lead with a one-line prompt that points an agent at it, the homepage
  "See it in action" section replays a recorded blind onboarding session in the page language, and
  `skills/byre` ships the onboarding skill in the repository.

### Changed

- **README and docs site slimmed down.** README went from ~600 to ~350 lines, with detail moved into
  the handbook; the separate `/for-agents/` page was retired (the hosted site 301-redirects its old
  URLs to the homepage prompt anchor), and the hero and replay follow the page language with one
  language switch.
- **Management API docs state the exact idempotency-key behaviour.** A failed write (including
  `409 lease_changed`) releases its `Idempotency-Key`, so it can be reused with an updated
  `expected_revision` from `details.current_revision`; only successful responses are cached, per
  process (256 entries, 1-hour TTL), cleared on restart or leader failover — `expected_revision` is
  the cross-replica guard. `drain_epoch` is recorded under deliberately not planned in the roadmap.

### Fixed

- **Release builds are reproducible.** The release workflow now calls `make dist` instead of an
  inline build loop with a wall-clock `BuildDate`: the stamp is the commit time, both binaries of
  both architectures share one input set, `build-info.txt` records the ldflags, Go toolchain and
  per-asset GOOS/GOARCH with a copy-paste reproduce line, and `SHA256SUMS` covers it. Two builds of
  one commit produce byte-identical assets. Rebuilds must run from a regular git clone, not a
  worktree (Go omits VCS stamping in a worktree).
- **Every release workflow step opens with the forge gate.** The check now runs before any step
  touches the workspace, so the non-build forge no longer fails on an empty checkout.

## [1.4.1] - 2026-12-28

A patch release: the console stops rendering the warm pool as `0 / 0`, and a gateway that does not pin
`lease.ttl` now reclaims an idle lease after the same 10 minutes the Helm chart installs use.

### Changed

- **The default idle timeout is now 10 minutes** (`lease.ttl` 600s, up from 360s), matching the Helm chart's
  `lease.ttl: 10m` so a gateway and a chart install no longer disagree about the reclaim window. An
  explicit `lease.ttl` in the config file still wins; only the fallback changed. With the default grace
  of 60s an idle lease is now reclaimed after 660s instead of 420s.

### Fixed

- **The console's Warm pool column no longer renders `0 / 0`.** It now distinguishes a real warm target
  (`ready / target`), a backend with instances but no warm target (`Not enabled` / `未启用`), and a fixed
  host pool (`Not applicable` / `不适用`).

## [1.4.0] - 2026-12-28

A human-facing bilingual Web console for byre at `/ui/` and a token-protected management API behind it:
people can inspect leases and capacity, reset idle timers, release or rebuild instances, drain a replica
and adjust warm pools from the browser, while anonymous and public read access stay read-only.

### Changed (breaking)

- **Management API authentication and structured JSON.** New `BYRE_ADMIN_TOKEN`-protected endpoints live
  on the existing `:8099` listener under `/api/v1/admin/` (renew, release, rebuild, pool-target, drain,
  operation polling, and capabilities), guarded by Bearer tokens (UTF-8, at least 32 bytes), per-request
  `Idempotency-Key` (16–128 characters), optimistic `revision` preconditions on lease writes, and
  leader-only execution (followers forward to the internal leader address). `/status` gains
  `grace_seconds`, `draining`, `role`, per-lease `revision`, and `backends[].pool_inflight` without
  changing existing fields.
- **`POST /drain` is a breaking change for callers.** Legacy `POST :8099/drain` now requires
  `Authorization: Bearer <BYRE_ADMIN_TOKEN>` and returns JSON `{"status":"draining","request_id":"..."}`
  instead of plain-text `draining started`. Anonymous calls return `401 unauthorized` when an admin token
  is configured, or `503 admin_disabled` when `BYRE_ADMIN_TOKEN` is unset (management stays read-only by
  default). Operator runbooks must send the Bearer header, e.g.
  `curl -fsS -X POST -H "Authorization: Bearer $BYRE_ADMIN_TOKEN" http://<pod-ip>:8099/drain`.

### Added

- **React web console at `/ui/`** (`/ui` redirects `301` to `/ui/`), built with React 19 and embedded into
  the `byre` binary (`cmd/byre/web/dist`). Hash-routed Overview, Leases and Backends views, English and
  Chinese (browser language by default with a saved manual switch), 10-second auto-refresh with pause and
  tab-visibility handling, reclaim-risk-first attention list, `Fixed host pool` labelling for static
  `endpoints` pools, and lease detail drawers deep-linked via `/ui/#/leases?selected=<identity>`.
  Read-only by default; it exposes neither a byre self-upgrade button nor template editing.
- **Token-enabled management mode in the console.** Enabling it with `BYRE_ADMIN_TOKEN` (stored in
  `sessionStorage`, sent as `Authorization: Bearer`) unlocks idle-timer reset (renew), lease release,
  rebuild (where `can_rebuild`), drain (typing `DRAIN` to confirm) and warm-pool target adjustment (where
  `can_edit_pool`). Before a write the UI refetches `/status` with `cache: no-store` and sends fresh
  `expected_revision`/`expected_target`, an `Idempotency-Key`, and the required `confirmation`; ambiguous
  network results trigger a refresh and an unconfirmed-result banner rather than automatic POST replay.
  Public `GET /api/v1/capabilities` reports `{"admin_enabled":...}` without a token.
- **README and handbook documentation and screenshots.** Bilingual `README.md` / `README.zh-CN.md` and
  the Operations handbook document `/status` (`grace_seconds`, `draining`, `role`, `leases[].revision`,
  `backends[].pool_inflight`), `byre status` / `byre ls`, authenticated `POST /drain` (including
  `503 admin_disabled` vs `401 unauthorized`), and the console's management workflow. Four screenshots
  (`web-console-overview` and `web-console-lease-details` in `.en.png` and `.zh-CN.png`) are included.

## [1.3.0] - 2026-12-26

Hot rolling updates without cutting live SSH sessions: an operator-triggered drain on the health
port steps the old replica down from leadership, refuses new connections and hands existing sessions
over cleanly to a peer (or the new-version pod).

One thing a user notices:

- **Voluntary drain for rolling updates** (#149). `POST :8099/drain` starts an orderly drain in the
  running process instead of killing sessions on SIGTERM: the old pod leaves the Service endpoints
  and stops allocating leases, a peer takes over leadership in about one retry period (~2s), and
  already-established SSH sessions (commands, extra channels and `-L`/`-R` tunnels) keep running
  until they close or the drain budget runs out. Existing sessions on the drained pod survive a
  subsequent `SIGTERM` from Kubernetes as well, bounded by `terminationGracePeriodSeconds`.

### Added

- **`POST :8099/drain` on the `:8099` listener** (#149). Returns `202 Accepted` with body
  `draining started` (or `drain already in progress` on repeat calls, which never restart the
  budget). Before the response is returned, `/readyz` switches to `503` (`not ready: draining`) and
  the SSH front end enters drain mode: the TCP listener stays open so clients get an immediate close
  to retry through the Service, but every new connection is closed before the handshake — a
  draining replica neither serves a new session locally nor forwards one to the leader, and refused
  sockets are not counted as live. The process and health listener stay alive for the whole drain;
  it exits with `0` once the drain finishes. A follower (non-leader) replica drains too: it marks
  itself unready and refuses new connections, with step-down skipped when leadership is not held.
- **Leader step-down (`Elector.StepDown`)** (#149). Drops local leadership and cancels the run loop
  (so this replica never re-enters leader election for the rest of its process lifetime), then
  releases the Lease only if `holderIdentity` still matches its own — writing an empty holder
  identity and `leaseDurationSeconds: 1` — never clearing another replica's lease. The write budget
  is capped at `min(10s, -drain-timeout)`. A voluntary step-down is not counted as lease loss: it
  does not increment the elector's internal `lostRenewal` counter. If the
  Lease write fails, the local drain continues and leadership falls back to normal lease-expiry timing.
- **`-drain-timeout` flag and drain-aware SIGTERM handling** (#149). `-drain-timeout` (default `30m`)
  bounds how long the drained process keeps live SSH connections open; `0` disables connection
  draining and closes immediately. With `timeout > 0` the controller polls `byre_ssh_live_conns`
  every 500ms and finishes when it reaches 0 or the timeout expires (whichever comes first). A
  SIGTERM arriving *during* a drain waits for the rest of the drain budget instead of cutting
  sessions after `-shutdown-delay` (so the pod's `terminationGracePeriodSeconds` is the hard outer
  ceiling); plain SIGTERM without a drain keeps the historical `-shutdown-delay` behaviour unchanged.
- **`byre_draining` and `byre_ssh_live_conns` gauges on `/metrics`** (#149). `byre_draining` is `1`
  once the replica is draining until the process exits and `0` otherwise; `byre_ssh_live_conns`
  reports the open client TCP connections still tracked by the SSH front end (terminated locally,
  forwarded, or still in handshake).
- **Handbook, Kubernetes guidance and tests** (#149). `docs/handbook/operations.md` and
  `operations.zh.md` (+ `.i18n.json` manifest) document the `/drain` endpoint, metric semantics, the
  shortened leader-takeover window and the safe-upgrade procedure: `maxSurge: 1` (or more),
  `maxUnavailable: 0`, PDB `minAvailable: 1` and `terminationGracePeriodSeconds` >= `-drain-timeout`.
  Two limits are documented explicitly: connections still open at `-drain-timeout` are closed, and
  the new leader's reaper ages the old pod's still-open leases by `ttl + grace` since the last store
  touch (~7m with defaults). Covered by leader step-down, SSH drain-refusal and controller unit
  tests plus a local two-process end-to-end test over a shared HTTP Lease store (no chart or default
  Deployment argument changes in this release).

## [1.2.1] - 2026-12-26

A controlled way to reclaim the leftover lease rows and instances of identities this deployment
removed — without re-adopting a neighbour's rows in a shared namespace — plus the store-versus-memory
gauge that makes those leftovers visible.

One thing a user notices:

- **Opt-in reclamation of retired identities** (#145). An identity removed from `identities` is
  still deliberately skipped by adoption and by the TTL reaper, because another byre deployment in
  the same namespace may be using it. That exemption also let our own removed identities leave
  `ByreLease` rows and backend instances behind indefinitely (observed in production as a 22-day-old
  lease). Listing a removed identity's fingerprint under `lease.retired_identities` now tells the
  allocating leader to reclaim its leftover rows after an observation window, while unlisted and
  foreign identities keep the untouched behaviour.

### Added

- **`lease.retired_identities` and `lease.retired_grace`** (#145). Entries are SHA256 fingerprints
  only (with or without the `SHA256:` prefix and base64 `=` padding): configuration validation
  rejects identity names, entries that overlap an active identity's fingerprint, and duplicates.
  Names are refused because `spec.name` is not unique in a namespace shared with another byre
  deployment, so matching by name could reclaim a neighbour's row. `retired_grace` defaults to
  `10m`; an explicit `0s` reclaims on the first sweep. Retired bindings never enter the adopted
  table or the TTL reaper, so `lease.ttl` and `lease.grace` keep their meaning.
- **Grace-gated release order and instance-level guard S1** (#145). At `Recover` and on each leader
  reap sweep (every 30s), the leader records when it first saw each retired binding; once it has
  been continuously visible to that leader for `retired_grace` (the clock lives in memory and
  restarts on leader failover), the sweep calls the backend's `Release` for `spec.instance` first
  and deletes the `ByreLease` row only after `Release` succeeds. If `Release` fails or the backend
  is no longer configured, the row is kept as evidence and retried on the next sweep. Rows whose
  identity is currently in the in-memory lease table are never touched, and under guard S1 a
  retired row is also skipped while its `spec.instance` is held by any live in-memory lease (for
  example after a key rotation rebuilt onto the same persistent claim).
- **`byre_store_rows_unmanaged` gauge on `/metrics`** (#145). Counts lease-store rows that have no
  lease in this process's in-memory table — foreign rows, retired rows still inside their grace
  window, and stale rows alike — and is refreshed by the allocating leader at `Recover` and on each
  reap sweep. It reports `0` when no lease store is configured (and on followers that have never
  led); if listing the store fails, the last known value is kept rather than resetting to `0`.

### Fixed

- **Comments and handbook aligned with the fingerprint-only contract** (#145 review round 2). The
  first revision's comments and documentation described entries as accepting `identities[].name`
  as well as fingerprints; after review B1 the code comments and the English/Chinese handbook
  (`operations.md`, `backends.md` and their `.zh.md` pages) were corrected to state that only
  fingerprints are accepted and why, and to document guard S1 and the claim-first manual cleanup
  order (never delete only the `ByreLease` object, which neither deletes the `SandboxClaim` nor
  stops the pod). No runtime behaviour outside #145 changed.

## [1.2.0] - 2026-12-26

A read-only view of what byre is leasing — on the port the gateway already serves, with a
`byre status` subcommand and a page at `/ui` that read the same document — plus the release-script
fix the v1.1.0 cut ran into.

Three things a user notices:

- **`GET :8099/status`** (#143). The `:8099` listener that already answered `/healthz`, `/readyz`
  and `/metrics` now also returns one JSON document describing the leases byre knows about and
  each configured backend's instances and warm pool. It is built from the lease table and the
  `backend.Backend` abstraction instead of Prometheus gauges, so it answers the same way for
  `claims`, `workloads`, `endpoints` and `command`. Read-only: `POST`, `PUT`, `PATCH` and `DELETE`
  return `405` (`Allow: GET`), and the handler touches no `ttl`, `grace`, reference count,
  `LastSeen` or reaper state. With `lease.store: crd` the rows from the store are merged with the
  replica's in-memory table, so a follower replica reports leases instead of an empty view.
- **`byre status` and `/ui`** (#144). `byre status` (alias `byre ls`) prints `IDENTITY`, `BACKEND`,
  `INSTANCE`, `PHASE`, `IDLE`, `TTL` and `LAST_SEEN` as a table, marks rows past the reaper horizon
  `Leased (stale)`, takes `--json` for the raw document and `--url` / `BYRE_URL` to point it at a
  gateway or a port-forward; exit status is `0` on success, `1` when the endpoint answers non-200
  or non-JSON, `2` for bad usage. `GET :8099/ui` is one self-contained HTML page — inline CSS and
  JavaScript, no external fonts, scripts or CDN links — that fetches `/status` every 10 seconds,
  highlights `expired` rows in red with a `stale` badge, keeps the last loaded data on screen with
  a banner when a refresh fails, and has no buttons. The document gained an additive `ttl_seconds`
  field so both views can show the configured lease TTL.
- **The release script reads a Gitea tag ref whether it answers a list or an object** (#141).
  Gitea 28.4 answers `GET /git/refs/tags/<tag>` with a one-element JSON array while the script
  expected an object; the `AttributeError` was swallowed and the read-back step reported
  `tag object '<missing>'` for a tag that existed on both forges. The v1.1.0 cut aborted there
  after the tag had been pushed and the release workflow had already started.

### Added

- **`GET :8099/status`** (#143) on the gateway's existing `:8099` listener — no config key or flag.
  The document has `collected_at`, `lease_count`, `leases[]` (`identity`, `name`,
  `fingerprint_prefix`, `backend`, `instance`, `instance_uid`, `address`, `state`, `phase`,
  `last_seen`, `idle_seconds`, `expired`, `refs`), `backends[]` (`name`, `instances`, `warm_pool`,
  `pool_target`, optional `error`), `ttl_seconds`, and `store_error` when the lease store cannot be
  listed. The endpoint has no auth of its own beyond the network path to `:8099` — the same
  boundary as `/metrics` — so keep `:8099` on the pod network and ClusterIP Service. A backend
  whose `List` fails carries `error` and omits `instances`; a driver that cannot enumerate and
  returns an empty result (such as `command` without `command.list`) reports `0` with no `error`
  field. A store that cannot be listed still answers `200` with whatever the in-memory table
  holds.
- **`byre status` CLI** (#144), a plain HTTP client of `GET /status` that takes no Kubernetes
  credentials: `--json` prints the document verbatim, `--url` accepts either `http://host:8099`
  or the full `.../status` URL, and `BYRE_URL` sets the default.
- **`GET :8099/ui`** (#144), a read-only HTML page served from the binary with no external assets
  and no mutating requests; it needs JavaScript for auto-refresh, and the raw document stays
  available at `/status`.
- **`ttl_seconds` in the status document** (#144), so `byre status` and `/ui` can show the TTL
  without a second config read.
- **`docs/handbook/operations.md`** and its Chinese page gained "Lease status API" and "Human
  views: `byre status` and `/ui`" (#143, #144), with the field table, the `lease.store`
  difference and the `405` contract.

### Fixed

- **The release script read Gitea's tag ref as an object** (#141): both the Gitea and the GitHub
  read-back now accept a one-element list, so the check no longer reports a tag that exists on
  both forges as `<missing>`.
- **`BackendStatus.Instances` comment** (#146): it claimed `Instances` is nil "when the backend
  cannot list or its `List` call failed". Only the second half is true — a driver with nothing to
  list returns an empty result and the report carries `"instances": 0` with no `error` field. The
  handbook already described the behaviour correctly; this aligns the comment with it. Comment
  only.

### Documentation

- **Per-page meta descriptions and shorter titles** from the Search Console data (#140), and the
  README now names v1.1.0 and links the pages search engines had not found (#142).

## [1.1.0] - 2026-12-17

A client binary that makes exit codes mean something, a sandbox image a first run no longer has to
build, and the defect that kept a failing build's stderr from ever reaching the client.

Three things a user notices:

- **`byre-cli exec -- <cmd>`** (#133). One connection, one lease, one command. The command's own
  exit status is forwarded verbatim across 0–255, `255` included; byre-cli's own failures use `125`,
  and bad usage exits `2`. That is the distinction OpenSSH cannot make, where `255` is both "the
  command exited 255" and "the connection failed". Shipped as a second binary beside the gateway for
  `linux/amd64` and `linux/arm64`, with no `-X` stamp (its identity is the tag it ships under).
- **A prebuilt quickstart sandbox image** (#132). `ghcr.io/xiyuera/byre-sandbox:latest`, built for
  `linux/amd64` and `linux/arm64` by `.github/workflows/quickstart-image.yml`. It is keyless on
  purpose: `authorized_keys` is empty and the pool key is still generated on your machine, so the
  image is a base `run.sh` adds one `COPY` layer to. If the pull fails, `run.sh` falls back to the
  from-scratch build it always did, which cannot make a first run worse than before.
- **stderr reaches the client.** `internal/sshfront/splice.go` copied only the session channel's main
  stream; extended data (stderr) was never read, so it was dropped whole and a command that wrote one
  window of stderr (64 packets, ~2 MiB) blocked on its next write and stalled its stdout behind it.
  #134 forwards both streams in both directions and orders teardown so the last bytes and the exit
  status arrive before the client sees EOF.

### Added

- **`byre-cli exec -- <cmd>`** (#133): a thin SSH client that opens one connection, is handed one
  lease, runs one command, streams stdout and stderr back in separate streams, forwards stdin, and
  exits with the command's status. No queue, no concurrency limit, no retry, no ttl negotiation, no
  pty, no client-side state. Flags `-g/--gateway`, `-p/--port`, `-i/--key`, `-u/--user`,
  `--known-hosts`, `--insecure`, `--config`, with environment variables `BYRE_GATEWAY`, `BYRE_PORT`,
  `BYRE_KEY`, `BYRE_USER` and `~/.config/byre/config.toml` beneath them. Host keys are checked
  (`accept-new` in `known_hosts`) unless `--insecure` is passed. Released as
  `byre-cli-v1.1.0-linux-amd64` and `-arm64`; `make dist` builds both binaries per architecture and
  records them in `build-info.txt`.
- **Prebuilt sandbox image `ghcr.io/xiyuera/byre-sandbox:latest`** (#132), multi-arch
  (`linux/amd64,linux/arm64`), published on `v*` tags and on `workflow_dispatch`. Keyless: the image
  bakes no key of its own. `examples/quickstart/run.sh` pulls it and layers the pool public key on
  top; when the pull fails it builds the sandbox from scratch as before. `BYRE_SANDBOX_BASE`
  overrides the image reference.
- **`docs/handbook/concurrency.md`** and its Chinese page (#136): what happens when many clients
  arrive at once. No queue, no concurrency limit, no retry; the two warm-pool knobs
  (`lease.pool_size`, gateway-side, honoured as written when `0`, vs `SandboxWarmPool.replicas`,
  owned by the sandbox controller) as the only capacity control; client-go's default 5 QPS / burst 10
  limiter and why the two Kubernetes polls do not share an interval (`waitForPod` 1 s,
  `waitForClaim` 250 ms); a table of every time bound (ready timeout, ttl, grace, reaper and warmer
  intervals, dial and handshake); and a symptom table (`no capacity`, `closed by remote host`,
  timeouts, the client-go rate-limit error) with what to do about each.
- **`docs/byre-exec.md`** and its Chinese page (#133): when to reach for `byre-cli` and when plain
  `ssh` is the better tool (ControlMaster reuse, an interactive shell, port forwarding, ssh-agent
  or a passphrase-protected key, `scp`/`rsync`).
- **Other documentation pages**: `docs/agent-ssh-build-failed.md` (#126), a symptom-first page for
  "the build failed and the artifact is missing" when each SSH command lands on a different machine;
  `docs/run-claude-code-on-a-lease.md` (#129), pointing Claude Code and Codex at a leased instance
  through `~/.ssh/config`; the limits pages now explain why the instance is destroyed instead of
  suspended (#131) and that a per-identity home directory survives while processes do not (#130).
- **Unit tests for the splice and the host-key policy**: `internal/sshfront/splice_stderr_test.go`
  (#134) covers both stderr directions, exit status surviving stderr traffic, and large stderr not
  stalling; `internal/sshfront/hostkey_session_test.go` (#138) covers a managed host whose key
  rotates under the same address.

### Fixed

- **A command's stderr was dropped at the gateway** (#134). `spliceSession` copied the session
  channel itself, which moves only the main data stream; extended data of type 1 was left unread in
  the multiplexer. A failing `make`, `go test` or Python script therefore arrived as "non-zero exit,
  no output", and a command that wrote ~2 MiB of stderr blocked on its next write. Both directions
  now forward stderr, and teardown waits (bounded at 2 s each) for the stderr copies to finish before
  `CloseWrite` so the last bytes and the exit status precede EOF. Covered in e2e as AC8.
- **The e2e gate now covers a same-name instance restart with a rotated host key** (#138). `k8s.sh`
  gained `AC6-same-name` (a stub `SandboxClaim` CRD plus a local sshd whose host key rotates under a
  fixed address: the same identity reconnects, the same claim is reused, and `known_hosts` carries
  only the new line) and `AC6-negative` became a real assertion instead of a skip (a
  hand-provisioned host whose key changes is still refused, and its `known_hosts` entry is not
  replaced). `test/e2e/sandbox.Dockerfile` now generates its host key at container start rather than
  baking one in, so the rotation check exercises something.
- **Documentation that contradicted the source** (#135, #136, #126): `lease.grace: 0s` is kept as
  written and is not replaced by the 60 s default; `lease.pool_size: 0` is honoured as written and
  means no warm capacity; the `workloads` readiness poll is 1 s, not 250 ms; `limits.md` no longer
  claims there is "no automated end-to-end gate" (the `e2e` job of `ci.yml` runs `test/e2e/k8s.sh` on
  `kind`, and reports a skip where there is no container runtime); `make` in an empty tree exits 2,
  not 0, which corrects both the jump-host comparison and the symptom page.
- **The docs site and its index pages**: absolute `hreflang` links, `sitemap` `lastmod` from git
  rather than the build clock, page titles and meta descriptions rewritten to say what each page
  answers, the site served from its own address on the standard ports, and a publishing gate
  asserting that internal decision records stay out of `docs_dir`.

## [1.0.0] - 2026-12-04

The first version that promises something, and the first one that can be checked against that promise by
something other than a person noticing that their terminal stopped working.

Three things had to be true before this number was honest, and each was missing a week ago:

- **It can be fetched.** `go.mod` said `module byre`, so `go get` stopped at "module declares its path
  as: byre but was required as: github.com/xiyuera/byre" and `pkg.go.dev` had never indexed the project.
  Fixed in 0.9.0; `go install github.com/xiyuera/byre/cmd/byre@v1.0.0` is the check.
- **It can be pulled.** Twenty-two tags existed and none was `latest`, so `docker pull
  ghcr.io/xiyuera/byre` was a 404. `latest` now follows the *highest* tag, so a patch after a higher
  minor cannot move it backwards.
- **It can be checked.** `test/e2e/k8s.sh` runs seven assertions against a real cluster, each named after
  the release whose defect it would have caught. It found two live bugs on its first run (below).

### Added

- **An end-to-end gate, on kind, in CI.** Same identity → same instance; two identities are isolated;
  `-L` reaches the instance; a deleted instance is replaced and the client reaches the new one; a
  gateway restart adopts the lease; a recreated pod with a new host key is accepted. The two checks it
  cannot make on a runner are reported N/A with their reason rather than passing silently.
- **`docs/stability.md` — what 1.0 promises.** The configuration keys, CLI surface, `ByreLease` fields
  and wire protocol a minor version may not break, and the things explicitly not promised (metric names,
  log line shapes, Go package layout, chart-only values).

### Fixed

- **`ssh.port` was ignored on the `workloads` path.** `waitForPod` and `instanceFromPod` formatted
  `podIP:22` literally and the container port was hardcoded too, while `config.ApplyDefaults` fills
  `ssh.port` and validation checks it — `KubernetesConfig` had no port field at all. A backend configured
  for any other port created a pod, waited for it, and then dialled the wrong port forever.
- **Waiting for a pod exhausted the API client.** `wait.PollUntilContextTimeout(..., 250ms, ...)` is four
  GETs a second against client-go's default 5 QPS, so the acquire after a create failed with
  `rate: Wait(n=1) would exceed context deadline` — a provisioning timeout that was really a
  self-inflicted rate limit. One second per poll leaves the rest of the quota for actual work.

### Documentation

- **`handbook/backends.md` now says what a `workloads` image has to be.** The pod runs with
  `runAsNonRoot` and ALL capabilities dropped, with no field to add any back, so a standard sshd cannot
  work: measured, `chroot("/var/empty"): Operation not permitted`, then `Failed to set euid`, then
  `Permission denied` reading a 0700 home as uid 0. The shape that works — sshd and the login user
  sharing one uid, on a port above 1024, `USER` given numerically — is written down, along with why
  `claims` has no such constraint.
- **Decision records left the published site.** An ADR records the alternatives rejected and the
  conditions that would reverse a decision; it is written for whoever changes that code, carries defect
  history and internal names, and `docs-internal/i18n.md` already listed it next to `acceptance/` as
  English-only on purpose. They live in `docs-internal/adr/` now, outside `docs_dir`. A publishing gate
  (`scripts/check-publishing.py`) asserts the boundary and that every published page is reachable — the
  latter having failed exactly once, when `navigation.indexes` swallowed the ADR index's nav label.

## [0.9.0] - 2026-12-03

The first release that can be fetched. Everything before this one was tagged, released, and unusable
from the two ecosystems that matter for a Go project.

### Fixed

- **The Go module path is `github.com/xiyuera/byre`.** `go.mod` declared the bare `module byre`, so every
  consumer path stopped at the same place:

  ```
  $ go get github.com/xiyuera/byre@v0.8.6
  go: github.com/xiyuera/byre@v0.8.6 requires github.com/xiyuera/byre@v0.8.6: parsing go.mod:
  	module declares its path as: byre
  	        but was required as: github.com/xiyuera/byre
  ```

  `pkg.go.dev` had never indexed the project, and no Go program could depend on it, while the tags and
  the proxy's `.mod` cache sat there looking published. One line.

  There is nothing to migrate: a path nobody could import has no importers. `go install
  github.com/xiyuera/byre/cmd/byre@v0.9.0` is the check.

### Added

- **The image also carries `latest`**, but only when the tag being built is the highest one. A patch
  released after a higher minor (0.8.8 after 0.9.0) is legitimate, and moving `latest` to it would
  silently downgrade everyone who pulls without a version. `docker pull ghcr.io/xiyuera/byre` returned
  404 before this, so the only way in was to already know a version number.

## [0.8.7] - 2026-12-03

### Fixed

- **A restarted sandbox no longer locks its profile out of its terminal.** byre dials its sandboxes
  with `ssh.host_key_policy: accept-new`, which is trust-on-first-use: an unknown host is recorded,
  but a host that is *already known* and now presents a **different** key is refused, exactly like
  `strict`. Sandbox pods restart — kubelet pressure, an OOM kill, a crash loop, a lease expiry that
  replaces the pod under the same name — and every restart regenerates the host key. byre's
  `known_hosts` still held the old one, so the next connection failed with
  `knownhosts: key mismatch` and **stayed failed**: the profile lost `terminal`, `read_file`,
  `write_file` and `browser_exec` until someone cleared `known_hosts` by hand (`designer` was down
  for ~16 minutes on 2026-12-03 before that manual step).

  The fix distinguishes ownership instead of weakening the check. `backend.Instance` gains
  `ManagedHostKey`, which the Kubernetes backend sets for pods it created and nothing else sets. On
  a managed instance a changed key means the pod was rebuilt, so the stale `known_hosts` lines are
  dropped and the new key recorded (atomic temp-file + rename, read back afterwards). On any host an
  operator provisioned by hand — a static host list, a command backend — a changed key is still a
  hard failure, because that is the event `known_hosts` exists to catch. `strict` is untouched, and
  `accept-new` keeps its old meaning for everything byre does not own.

## [0.8.6] - 2026-12-02

### Fixed

- **An identity label delivered through a claim has to be namespaced.** 0.8.5 wrote
  `identities[].labels` verbatim into `SandboxClaim.spec.additionalPodMetadata.labels`, so an operator's
  natural `hermes.profile: eng` reached the sandbox controller as a label with no domain prefix. The
  controller rejects that key **and the whole claim** (`Ready=False, reason=InvalidMetadata`), so the
  identity got no sandbox at all — the failure mode is "cannot connect", not "label is missing". The
  documented remedy was wrong too: adding `hermes` to `allowed-label-domains` cannot help, because the
  domain-prefix check returns before the allowlist is consulted. `-check-config` now validates every
  label key against the controller's rules (a domain prefix, and that domain on the allowlist — default
  `sandbox.users.io`, overridable per backend with `provider.allowed_label_domains`), so a config that
  would break every new claim fails at rollout. `identities[].annotations` is new: annotations face only
  the controller's three-domain blocklist, so the unqualified key can still be delivered there while the
  label carries the namespaced one. See `docs/identity-on-the-pod.md` and ADR-0018.

## [0.8.5] - 2026-12-02

### Changed

- **A lease with no durable idle clock now starts its clock at adoption, instead of from the
  instance's creation time.** 0.8.3 measured such a lease from the sandbox's creation timestamp,
  which is when the sandbox was made, not when it was last used: on the first deploy after the field
  existed every row would look older than the ttl at once, and the first sweep would delete sandboxes
  that had been in use minutes earlier — `/root` included, since there is no persistent home yet.
  "Unknown" now means "start counting now", written back by the first sweep; the cost is one ttl of
  grace for a row that predates the field (see `docs/adr/0017-the-idle-clock-is-durable.md`).

- **A phase change with no message clears the previous one.** `status` is merged rather than replaced
  since 0.8.3, so `SetPhase(…, "")` used to leave the old text behind and a lease that was Leased
  again still read "expired". The field is now removed.

## [0.8.4] - 2026-12-02

### Fixed

- **0.8.3 shipped a `status.lastSeen` field that the CRD schema did not declare, in two of its three
  copies.** `deploy/crd/byreleases.yaml` gained the field; `charts/byre/crds/byreleases.yaml` and the
  site's downloadable copy did not. With `preserveUnknownFields: false` (the v1 default) the API server
  prunes an undeclared field, so the controller's write would have been silently dropped and `adopt`
  would have read zero and fallen back to the instance's creation time — reaping live leases older than
  the ttl on the first deploy. It was caught in review before 0.8.3 was deployed, so no cluster ran it.
  All three copies are now byte-identical, `ci.yml` fails when they diverge, and the deploy steps in
  `docs/handbook/operations.md` apply the CRD as its own step before `kubectl apply -k`.

## [0.8.3] - 2026-12-02

### Fixed

- **A restart gave every lease a fresh ttl, so nothing was ever reaped on a gateway that redeployed.**
  The idle clock lived only in memory and recovery initialised it to "now", which made the ttl measure
  "time since the last rollout" rather than "time since use". Measured on a live cluster: a sandbox
  idle for 4.5 days against a 24h ttl, and `byre_oldest_idle_lease_age_seconds` equal to the process's
  own uptime. `ByreLease.status.lastSeen` now carries the clock, written at most once per identity per
  five minutes by the sweep, and recovery starts from it. A lease written before the field existed
  starts from its instance's creation time, which is the only honest bound available — see
  `docs/adr/0017-the-idle-clock-is-durable.md`.

- **A sandbox pod could not say whose it was.** The claim carried the identity annotation and, if
  configured, `identities[].labels`; the pod carried whatever constant the SandboxTemplate declared
  (`hermes.profile: default` for every identity). The gateway now also writes those labels to
  `spec.additionalPodMetadata.labels`, so the controller puts the real identity on the pod. The
  template must drop the constant and the controller's label-domain allowlist must admit the key's
  domain; `docs/identity-on-the-pod.md` names all three owners and the failure each one produces.
- **A chart installed without warm capacity declared a warm target anyway.** `values.yaml` had
  `lease.poolSize: null`, which renders as "key absent", and the binary's default for an absent key is 2
  (`config.DefaultPoolSize`). The gateway then declared a target of two instances, `sandbox.enabled=false`
  meant nothing could create them, `CanProvision()` stayed false, and `/readyz` answered 503 forever: the
  chart installed cleanly and never became ready, with the reason buried in a pool counter nobody reads.
  The default is now the explicit `0`, which the binary documents as "create on demand".

  Found by installing the chart into a scratch namespace and watching the pod restart. Everything else in
  the chart was fine; this was the difference between "works" and "looks like it worked".

## [0.8.2] - 2026-11-29

### Added

- **`image.digest` pins the image by content, not by name.** `image.tag` renders a mutable name: it can be
  re-pushed, and with `IfNotPresent` the node keeps running the old layers while the Deployment reports the
  new tag. `deploy/deployment.yaml` already pins digests for exactly this reason; the chart now can too, and
  the default `appVersion` moved to v0.8.2 so an install with no image overrides does not resolve to the
  arm64-broken v0.8.1 image.

- **`config.existingConfigMap` lets the chart mount a config it did not generate.** The chart renders
  `listen`/`lease`/`ha`/`backends`/`identities` from values, but it renders each identity as `fingerprint` +
  `backend` only. A config that also carries `name` and `aliases` per identity — which is what the running
  deployment has, one entry per profile — cannot be expressed through values today, so `helm install`
  against it would regenerate the ConfigMap and silently drop those fields. Setting this key skips the
  chart's ConfigMap entirely and mounts the named one, which is what makes adopting an existing deployment
  possible without rewriting its identity list. The ConfigMap must expose a `config.yaml` key.

- **`helm repo add` now works.** The docs had been giving `helm pull oci://…` and a local `./charts/byre`
  path, but anyone who wanted the conventional repository had nowhere to point at: the release attached a
  `.tgz` to the GitHub release and no index existed. `scripts/build-chart-repo.py` now runs during the
  documentation build, collects the chart from every release, writes `site/charts/index.yaml`, and ships the
  tarballs in the same Pages deployment — so
  `helm repo add byre https://xiyuera.github.io/byre/charts` lists every published version.

  Why the index is generated at deploy time rather than committed: `mirror.yml` publishes Gitea's `main` to
  github.com one way only, so writing to the GitHub side either gets overwritten by the next mirror run or
  forks the two histories; and the Gitea side is a protected branch that needs a reviewed PR. Generating it
  in the Pages job is the one place that runs on GitHub, already has the repository, and is the thing
  serving the URL.
- **The chart is published to an OCI registry.** The docs had been telling readers to run
  `helm pull oci://ghcr.io/xiyuera/byre` while the release only attached a `.tgz` — a file `helm repo add`
  cannot consume and which carries no version history. Each release now pushes
  `oci://ghcr.io/xiyuera/charts/byre:<version>` and reads the chart back out of the registry before the job
  finishes, so a push that returns 0 but leaves nothing pullable fails here rather than on a user's machine.

### Fixed

- **v0.8.1 shipped an image whose arm64 layer contained an x86-64 binary.** Every arm64 node failed with
  `exec /usr/local/bin/byre: exec format error`. `Dockerfile.release` read
  `COPY dist/byre-${VERSION}-linux-${TARGETARCH}`, and `COPY` expands its variables while the Dockerfile is
  parsed — before buildx substitutes the per-platform value — so both platforms copied the amd64 file. The
  build succeeded, the release published, and the failure only appeared when the image ran.

  The copy is now a `RUN` with `--mount=type=bind` (the binaries stay out of the image layer), and it reads
  the ELF header before installing: `e_machine` is 0x3e for amd64 and 0xb7 for arm64, so a wrong-architecture
  binary turns into a red build instead of a published image. `TARGETARCH` is declared without a default on
  purpose — if buildx ever fails to inject it, the path is malformed and the assertion fires.

  Found by trying to deploy the chart into a scratch namespace: the pod sat in `CrashLoopBackOff` with
  `exec format error`, and pulling the arm64 layer showed `e_machine=0x3e`. The same check on v0.8.0 returned
  0xb7, which is why the running deployment was never affected.

- **The chart's readiness probe was asking the wrong question.** `readinessProbe` pointed at `/healthz`,
  which answers "the process is alive" and stays 200 even when the gateway cannot provision anything —
  the exact state that must stop receiving traffic, which is why ADR-0011 splits the two endpoints. Pointed
  at `/healthz`, a shutting-down pod kept its Ready condition, the Service kept routing new connections to
  it for the whole shutdown delay, and the delay bought nothing. It now probes `/readyz`.

- **`-shutdown-delay` is now a value, and 25 s rather than 2 s.** A rolling update closes every session on
  the pod being replaced; at 2 seconds a client had no window to finish what it was doing. 25 s fits inside
  the 30 s `terminationGracePeriodSeconds`, leaving the process room to close listeners and exit rather
  than being SIGKILLed mid-drain. The flag is a flag and not a `preStop` hook because the image is
  `FROM scratch` and has no shell to `sleep` with.

- **`podDisruptionBudget.enabled` was dead configuration.** `pdb.yaml` gated on `ha.enabled` instead, so
  turning the values key off did nothing and turning HA on silently added a PDB. It is now the knob the
  name promises, still guarded on `replicaCount > 1` — with one replica `minAvailable: 1` blocks every
  drain forever.

- **`Chart.yaml` said 0.2.0 / v0.5.0** while the release was 0.8.1. The release job overrides both from the
  tag, so the published chart was never wrong, but every local `helm template` reported a version the
  project had not shipped in six releases.

- **A lowered `pool_size` now shrinks the pool.** Recorded here because 0.8.1 shipped the change without a
  changelog line: it arrived inside a commit titled for the image-build work, which is exactly the kind of
  hidden payload a changelog exists to prevent. `fill` used to only ever create, so `pool_size` could take
  effect only on a fresh process — a long-lived gateway kept every instance it had ever warmed. Reclaiming
  now happens before creating, from the front of the warm list (`take` hands out from the end), and a failed
  release puts the instance back: dropping the record would turn a failed destroy into an untracked pod.

## [0.8.1] - 2026-11-29

Two things a user notices: the release pipeline builds its image an order of magnitude faster, and the
Chinese pages got a sentence-by-sentence pass.

### Changed

- **The image is no longer compiled twice.** The release job already cross-compiles amd64 and arm64
  binaries with `GOOS/GOARCH`; the Dockerfile then ran `go build` again inside a `golang` image, and
  under `buildx --platform amd64,arm64` one of those compiles happens in QEMU. Measured on the
  `build and push image` step: 596 s at v0.7.0, 901 s at v0.8.0 — 80-90% of a 12-17 minute job whose
  every other step is under a minute. `Dockerfile.release` copies the binary the previous step already
  produced; copying needs no emulation, so what remains per platform is pulling alpine and `apk add`.
  A registry cache keeps those out of the next release too.

- **CI stops running twice on a branch push.** `push.branches: ["**"]` made every PR branch fire both
  `push` (refs/heads/…) and `pull_request` (refs/pull/…/head). The concurrency group is keyed on the ref,
  so the two runs never cancelled each other — they competed for the runner's four slots. The symptom:
  all five `pull_request` jobs green while the `push` side reported `Canceled after 3m23s`, which Gitea
  folded into `combined state = failure`. A PR that passed everything looked red. Now `[main]`.

### Fixed

- Four headings in the Chinese pages had swallowed the paragraph after them (rewriting `**X.** text` as
  `### X` without a blank line), rendering as one long bold line. `prose-metrics.py` now checks heading
  length on h2-h4, measured with code fences stripped first — otherwise a shell comment like
  `# 256 SHA256:…` reads as a 77-character heading.
- The Chinese landing page rewritten sentence by sentence. Every change was the same failure: an English
  sentence's shape kept under Chinese words — `Kubernetes 系 backend` for "-based", `空闲时间结束 lease`
  where idle time is the agent of a verb, `没有要记的 token，没有要保持打开的 control master` with two
  layers of 定语 before the noun.

### Notes

- `./Dockerfile` is unchanged; a local `docker build` still compiles from source, because there is no
  prebuilt binary to copy.
- The build speedup is not verified on the production pipeline yet: this workflow only runs on a tag, and
  0.8.1 is its first real test.


Closes the gap ADR-0007 recorded and left open: `workloads` instances could not be sized.

### Added

- **`provider.resources` for `provision: workloads`.** `requests` and `limits`, each with `cpu` and `memory`,
  overlaid one field at a time — `limits: {memory: 1Gi}` raises memory and leaves cpu alone, which is the
  difference between an override and a reset. Omitted fields keep the driver's defaults (10m/32Mi requests,
  500m/512Mi limits), which are sized for an sshd and nothing else.
- A quantity that does not parse refuses startup, naming the backend and the field. Deferring it to pod
  creation would report a config typo as "the first connection could not be provisioned" and send the operator
  to the cluster instead of the file.
- An empty `resources:` block is rejected: it reads as "sized" while the driver keeps its own numbers.

### Notes

- `claims` backends ignore `provider.resources` rather than rejecting it. The pod description belongs to the
  controller there, and a config file carrying both kinds is a normal shape.
- ADR-0013's capability table now says out loud what was already true: the instance-object watch
  (`backend.WatchDeletions`) is what closes its failure mode, and `crd.Store.Watch` — which watches
  `ByreLease` — has no consumer. The code comment says the same at the method.

## [0.7.2] - 2026-11-29

Everything here is about the difference between "the manifests render" and "the manifests mean what the
documentation says". Each item was a case where those two disagreed.

### Added

- **`overlays/ha/`** — two replicas as one overlay: `replicas: 2`, the host key mounted from a Secret, a config
  with `ha.enabled: true`, and the disruption budget. Shipping these as four separate steps was the actual
  defect: scaling to two replicas without the Secret gives the second pod a different host key (clients with
  strict `known_hosts` fail half their connections), and scaling without `ha.enabled` gives two writers. Both
  start cleanly.
- **`scripts/check-ha-overlay.sh`** — asserts what the overlay renders, not that it renders. Four properties,
  each of which has already been silently wrong once: replicas 2, host-key from a Secret, `ha.enabled: true`
  in the generated ConfigMap, and a PDB.

### Fixed

- **`hostKey.existingSecret` was declared in `values.yaml` and never read by the template.** A chart install
  that set it still got an `emptyDir`, so two replicas generated two host keys. `hostKey.secretKey` is now
  mapped through `items` to `id_ed25519`, the filename the generated `host_key` points at.
- **`$patch: replace` on a volume list item is not honoured by kustomize's merge.** The HA patch rendered
  successfully while keeping the ReadWriteOnce claim, so the second replica would have sat `Pending`. Replaced
  with the merge's `null` deletion.
- **The base ConfigMap kept `ha.enabled: false` in the overlay.** `configMapGenerator` with `behavior: merge`
  replaces it; without that the overlay was `replicas: 2` plus two writers, and nothing anywhere reported a
  problem.
- **`deploy/deployment.yaml` pointed at `deploy/ha/`, which did not exist.** The comment now names
  `overlays/ha/` and the one command that applies it.
- **`deploy/pdb.yaml` moved to `overlays/ha/pdb.yaml`.** It is only meaningful with two replicas, and leaving it
  in the base invited `kubectl apply -f deploy/` to install a budget that blocks every drain of a one-replica
  installation.
- **Makefile `render` now renders the overlay and asserts its meaning**; `make chart` renders the chart with
  `ha.enabled` and a shared host key and asserts the mount is a Secret rather than an `emptyDir`.

### Documentation

- `docs/handbook/operations.md` (and the Chinese page) replace "scale to 2 and apply the PDB" with the overlay,
  and say why a bare scale is the wrong instruction.
- `docs/examples/helm-chart.md` (and the Chinese page) replace "why the host key is an emptyDir" with how to
  supply one and why `replicaCount > 1` requires it.

## [0.7.1] - 2026-11-29

Fixes a defect in v0.7.0 that made the feature unusable in the configuration it exists for: with
`replicas: 2` both pods recovered the binding table, reaped expired leases and warmed the pool, so they
created and reclaimed instances on independent schedules. That is precisely the double-writer ADR-0010
describes, and it was visible in one scrape — the follower reported `byre_pool_warm 2` while holding no
lease.

### Fixed

- **Allocation belongs to the leader term, not the process.** Recovery, the deletion watch, the reaper,
  pool warming and the orphan-home reporter now start from `OnStartedLeading` and stop when that term's
  context is cancelled. A follower runs none of them, which is what makes it disposable rather than a
  second writer. Without leader election the same work still starts unconditionally, so a single replica
  behaves exactly as before.
- **`/readyz` reports the follower role.** A follower answers `ready: follower of <address>`, and answers
  not-ready when no leader has published one. Before this it reported the pool's state, which told an
  operator nothing about whether the pod could serve a connection.
- **A test asserts it.** `TestOnlyTheLeaderStartsAllocating` runs two electors against one fake API server
  and fails if the allocation callback fires more than once. Two electors are given the callback on
  purpose: the only thing that can keep it to one invocation is the election.

## [0.7.0] - 2026-11-29

More than one replica is safe now. Until this release the second replica was a documented trap: both
processes adopted the same object for the same identity, both believed they held it, and both handed the
same instance to a client — with every process's own log looking correct. ADR-0010 had recorded the gate
("leader election or CAS, and here is why") since 2026-11-17; this satisfies it with the election half.

### Added

- **Leader election over a `coordination.k8s.io` Lease (ADR-0016).** `ha.enabled: true` makes the holder of
  the Lease the only process that creates, binds or releases an instance. Timings are the control plane's
  own (15s lease / 10s renew / 2s retry), and are deliberately not tighter: a false failover costs two
  leaders for one renewal window, which is the failure ADR-0010 exists to prevent. Off by default, so a
  single replica behaves exactly as before.
- **A follower forwards the raw connection before the SSH handshake.** It parses no SSH, resolves no
  identity, and touches no lease, which is what makes it disposable: there is no per-connection state to
  lose when it is replaced. The leader's address travels in the Lease's `holderIdentity`
  (`"<pod>|<ip>:<port>"`), so no headless Service is needed. With no leader published yet, a follower
  refuses the connection rather than serving it — serving would make it a second writer.
- **`byre_leader_is_leader`, `byre_leader_elected_total`, `byre_leader_lost_total` and
  `byre_leader_address_info`.** An `elected_total` that climbs on both pods is a flapping lease, which is
  now visible instead of being inferred.
- **`/readyz` knows about the election.** A follower is ready when it knows where the leader is, and not
  ready when it does not; a `Ready` pod that would refuse every connection only moves the failure outward.
- **Chart support**: `ha.*`, `hostKey.existingSecret`, a `PodDisruptionBudget` guarded on `replicaCount > 1`,
  and RBAC for `leases`.
- **`deploy/hostkey-secret.example.yaml`** and **`deploy/pdb.yaml`**, because two replicas need one shared
  host key (a `ReadWriteOnce` PVC cannot be mounted twice) and a drain must not take both.

### Changed

- **ADR-0010 is superseded by ADR-0016.** The gate it recorded is met; it remains worth reading for why the
  failure it describes is silent.
- **Losing the lease does not stop the process.** It stops leading: open sessions keep working on the
  instances it still holds, and new connections are forwarded. Exiting would drop clients for a role change
  they cannot see, and a transient renewal blip is the common case.
- `deploy/deployment.yaml` and the chart now set `POD_NAME` and `POD_IP` from the downward API. They are
  only read when `ha.enabled` is set.

### Known limits

- Election coordinates allocation, not routing: an open SSH session stays on the pod that started it, so
  restarting the leader ends that session. The client reconnects and re-attaches to the same instance.
- During a leader change, connections are refused for up to one `lease_duration`.
- `Store.Watch` still has no caller (ADR-0015): deleting a `ByreLease` out of band releases the lease on the
  next sweep, not immediately.

## [0.6.0] - 2026-11-28

An instance that is replaced behind a stable claim no longer leaves the gateway dialling an address that
no longer answers. The claim is a stable handle on purpose — the sandbox behind it is allowed to be
replaced — but only the *name* was re-read on reuse, never the endpoint it now advertises, so every
reconnecting client was handed the old FQDN while `byre_lease_dead_instance_total` stayed at zero. Two
identities lost their terminals for 28 minutes on 2026-11-27 with every dashboard green.

The same incident exposed a second gap: leases adopted from their annotation alone were never written to
the store, so a process could hold two leases in memory against zero `ByreLease` objects and report
`byre_leases_unpersisted` as zero — the gauge only counted writes that failed, not writes that were never
attempted.

### Fixed

- **A claim's address is refreshed when the sandbox behind it is replaced.** `Acquire` now calls an
  optional `backend.Refresher` on the reuse path. For the claims backend it re-reads the claim and
  recomputes the endpoint from its current `status`, then updates the lease's address in place: same
  identity, same lease, same client files — the instance is simply the new one. A refresh that fails with
  an unknown error keeps the cached address (ADR-0008 semantics) rather than dropping a working lease.
  Dropping the lease instead was rejected: it would reset the per-identity `refs` count and drain state and
  force a pointless client teardown. See `docs/adr/0015-a-claim-is-a-stable-handle.md`.
- **Adopted leases are written to the store.** `adopt()` records every lease it takes over from an
  annotation alone, outside the table lock and after the rows are committed. A row written by another
  replica for the same instance is accepted; one that binds a different instance wins, as in ADR-0013.
  Without this, `byre_leases_unpersisted` could not distinguish "the store is fine" from "nothing was ever
  written", which is what made the 2026-11-27 incident look like an unexplained count.

### Added

- **The chart ships the `ByreLease` CRD and exposes the lease store.** `lease.store` and
  `lease.namespace` are values, and the CRD is installed by the chart so `store: crd` works without a
  separate `kubectl apply`. CI now lints and renders the chart.

### Documentation

- **A Chinese edition, and a site that reads as a usage manual.** handbook and examples are translated
  under `/zh/`; process records and release notes were moved out of the site. Every page has its own
  description, and links stay in-site instead of handing the reader to GitHub.

## [0.5.0] - 2026-11-24

The lease table can live in the cluster. Until now `byre` held every identity → instance binding in
memory, so a restart cold-started every identity and left whatever it had been using Running and
unreferenced. With `lease.store: crd` those bindings are `ByreLease` objects: a restart rebuilds the table,
an instance deleted behind the gateway's back is dropped as it happens, and an instance that answers the
handshake but refuses every session is replaced instead of kept forever.

### Added

- **The lease store can be the cluster's etcd (ADR-0013).** `lease.store: crd` keeps the binding table in
  `ByreLease` objects under `lease.namespace`. Opt-in: without it the table stays in memory and behaviour is
  unchanged. A store that cannot be written degrades to annotation recovery rather than failing startup,
  which is deliberate — the gateway is every profile's terminal, and a permissions mistake should not take
  it down. It does mean `lease store kind=crd` in the startup log is not proof the store works; the runbook
  lists what is. See `docs/adr/0013-lease-state-in-a-crd.done.md` and `docs/handbook/operations.md`.
- **A restart rebuilds the table instead of cold-starting.** Adoption consults the store first and only then
  what the instances say about themselves, so a row that disagrees with an annotation resolves in the
  store's favour. A row whose instance no longer exists is dropped; one held by an identity this process is
  not configured to serve is left alone.
- **Deletions are watched, not polled.** An instance removed out of band releases its lease within seconds,
  and the watch re-subscribes when the stream ends rather than quietly going deaf.
- **An instance that refuses every session is replaced.** Three consecutive refused session opens is a
  different failure from an unreachable TCP port: the handshake succeeds, so a liveness check says "fine"
  while no shell ever opens. The connection is now counted rather than swallowed, and the instance is
  recycled. The refusal is still returned to the caller — a client that cannot get a shell deserves a
  coherent error, not a timeout.
- **Adoption is limited to the identities this process serves.** A gateway pointed at a namespace it does
  not own no longer takes over its neighbours' leases, and no longer releases them when their ttl expires.
  This is a behaviour change: two deployments sharing a namespace and a warm pool used to be able to steal
  from each other.
- **`scripts/release.sh` cuts a release in one verified pass.** The first v0.4.0 attempt lost
  half an hour waiting for a GitHub run that could never start: the tag existed on Gitea and not
  on the mirror. Gitea's push mirror propagates a tag *deletion* but not a *re-creation*, and it
  reports no error because nothing failed — there was simply nothing to send. The script now
  pushes the tag to both forges, reads both tag objects back and compares them to the local one,
  waits on each side with a bound, and finishes by checking release assets on both forges and that
  the image manifest answers `200` to an anonymous pull. Tag creation is idempotent: the same
  commit reuses the tag, a different commit is refused instead of silently moved.
- **The mirror workflow can be re-run by hand.** A network blip between the runner and github.com used to
  leave the public repository behind until somebody happened to land another commit. `workflow_dispatch`
  makes that state recoverable; it takes no inputs because the source of truth is always `main`.
- **The identity is written as a label next to the annotation, and operators can add their own.**
  `byre.io/identity-ref` carries the fingerprint in a form a label can hold (the annotation keeps it
  exact), and `identities[].labels` is a new config block whose keys are written on every object that
  identity leases — `hermes.profile: eng` and the like. Without it a cluster could not say who held an
  instance: the SandboxTemplate put the same constant on every pod, which reads as an answer and is not
  one. See `docs/identity-on-the-pod.md`.
- **The reaper sweeps instances that belong to nobody.** Adoption only runs at startup; an object
  orphaned while the process runs (a create that lost its annotate step, a release that failed three
  times) used to survive until the next restart. The sweep runs every 5 minutes, only for drivers that
  promise anonymous instances are stale, only for objects older than 15 minutes, and never for one a
  lease row or the warm pool still references. `byre_instances_reclaimed` counts them separately from
  the startup decisions, because a non-zero value after a long uptime means the create/bind/release path
  is leaking, not that leftovers were tidied.
- **A release publishes the image digest its tag resolved to.** `images.txt` is written by the pipeline
  now, not by hand: `scripts/record-release-image.sh` asks the registry what `<tag>` resolves to, hashes
  the manifest it gets back, and the release uploads that file beside the binaries. A tag whose image was
  never pushed fails the release instead of publishing no digest — v0.3.1 and v0.3.2 were repaired by hand
  for exactly that — so the order is: push the image, then push the tag. The file is deliberately not
  covered by `SHA256SUMS`, which describes what a rebuild reproduces; `PUSHED_AT` is `unknown` because a
  registry manifest carries no push timestamp.

### Changed

- **`make image-verify` asserts the registry as well as the digest.** When the same blobs already exist
  under another registry name, containerd pulls nothing and `imageID` keeps reporting the old repository,
  so a digest-only comparison passes while the pod runs the other image. It exits 2 when it cannot
  qualify the check (a bare digest with no registry to compare against), because "could not check" must
  not read as "checked and fine". `make image-verify IMAGES=images.txt` takes the release's own asset.

### Fixed

- **The RBAC manifest names the subject's namespace.** A `ServiceAccount` subject with no namespace
  inherits the binding's, so `deploy/rbac.yaml` granted the right permissions only when applied to the
  namespace `byre` runs in — while its own comment tells you to apply it where the instances live. Applied
  there, the Role and binding were created, `kubectl get rolebinding` looked correct, and every
  `create byreleases` was denied. Combined with the deliberate degrade-to-annotations behaviour above, the
  gateway stayed healthy and logged one line.
- **`list` no longer drops an object it cannot address.** The claim path read only
  `status.sandbox.serviceFQDN` and skipped anything that did not have one, so an object that was ready by
  its pod IP was invisible to `Adopt` and to `Reap`: neither reused nor destroyed, just Running. Two
  claims in that state survived a restart on a live gateway while the log reported two *other* anonymous
  claims discarded. Every selected object is returned now, with the address resolved the way readiness
  resolves it, and one with no address at all is logged rather than hidden. ADR-0014.
- **An image whose binary reports the unstamped default can no longer be published.**
  `scripts/publish-image.sh` runs the image and refuses (`exit 2`) when it prints `dev (none, unknown)`,
  which is what a build without `--build-arg VERSION/COMMIT/BUILD_DATE` produces while every pipeline
  step succeeds. That is how v0.4.0 shipped `byre_build_info{version="dev",commit="none"}`. `make image`
  already supplies the arguments; nothing was checking the artifact.

## [0.4.0] — the sandbox backend ships with the gateway

A reader could previously build the gateway but had to invent the other half. Now both halves
are in the repository, and there is a chart for the Kubernetes shape.

### Added

- `examples/docker-sandbox/` — the complete deployment with no cluster: `command` provisioner,
  sandboxes are containers, `scripts/{keys,acquire,release,list}.sh` implement the three-program
  contract. Verified end to end on aarch64 docker: the same key lands on the same container
  while the lease holds, `byre.io/identity` is recorded so a restart can adopt it.
- `examples/kubernetes-sandbox/` — rewritten from a page of placeholders into applyable files:
  `SandboxTemplate`, `SandboxWarmPool`, the Role that grants only `sandboxclaims`, the gateway
  Deployment, its ServiceAccount, and `verify.sh`. Uses the real
  `extensions.agents.x-k8s.io/v1beta1` API.
- `charts/byre/` — Helm chart. Defaults install and start; `sandbox.enabled` renders the
  template and pool when you have an image to point them at. Every value is overrideable and
  documented inline.

### Changed

- Workflows live in `.github/workflows` only. Gitea's `WORKFLOW_DIRS` falls back to that
  directory when `.gitea/workflows` is absent, so one file serves both forges — which also
  keeps `.gitea/` out of anything mirrored to GitHub.
- The CI checkout is a plain `git clone` against `$GITHUB_SERVER_URL`, and the job token is
  `secrets.GITEA_TOKEN || github.token`, so no job has to fetch an action from the internet.

### Fixed

- The old kubernetes example named `templateRef`; the controller reads
  **`sandboxTemplateRef`**. The wrong field is accepted by the API server and silently
  ignored, leaving a pool with zero warm pods and no error.
- `release.sh` in the docker example reads `$BYRE_INSTANCE_ID`. It is an environment variable,
  not a positional argument (`internal/backend/command.go`).

## [0.3.3] - 2026-11-18

The release pipeline now records the image digest as an asset, so a reader can tell which
binary and which image belong to the same tag without trusting a registry UI.

### Added

- `release.yml` writes `images.txt` (image reference + digest) and attaches it to the release;
  the platform asserts the digest the pipeline recorded matches what the registry reports.
- `scripts/assert-image-digest.sh` fails when the digest is missing, when the registry prefix
  does not match the expected one, and when no credential is configured — three different
  states, three different exit codes.

### Certified

- `v0.3.3` image: `sha256:4af3606f7b5c5e31aa5ac9f8f49f42ee315483d709f536cd28c00d3260c2f86f`,
  matching the running pod in the reference deployment and the binary built from the tag.

## [0.3.2] - 2026-11-18

### Added

- **The contribution rules are in the repository, and `main` enforces them.** `CONTRIBUTING.md`
  now says how a change reaches `main` — branch naming, the four required checks, the
  `Signed-off-by` trailer and why a merge commit or a squash defeats it, who reviews, how a tag
  relates to `main`, and the two operations that cannot go through a pull request. The forge side
  is `enable_push: false` / `enable_force_push: false` with one required approval, which rejects a
  direct push from every account including the owner's. `docs/tag-map.md` records what each tag
  points at after the history rewrite and the two published `commit=` hashes that no longer
  resolve.
- **`make image-push` records the digest it pushed.** It goes through `scripts/publish-image.sh`, which
  writes `dist/images.txt` (`IMAGE_REF` / `IMAGE_TAG` / `IMAGE_DIGEST` / `PUSHED_AT`) and appends
  `IMAGE_DIGEST=` to `dist/build-info.txt`. `make image-verify` (`scripts/assert-image-digest.sh`) exits
  non-zero when the running pod's `imageID` is not that digest — the case a tag cannot catch, because with
  `imagePullPolicy: IfNotPresent` a re-pushed tag keeps the node's cached layers.

### Fixed

- **Release assets go to the release that was just created, not to an older one.**
  `release.yml` derived the release id with a greedy `sed` on the JSON response, which matched the
  *last* `"id"` rather than the release's own: on `POST /releases` that was `author.id` (so the
  v0.3.1 assets landed on the v0.2.0 release), and on a re-run it was the last asset id (so they
  pointed at no release at all). Every upload returned 200, so the job reported success. The pattern
  now anchors on `"id":N,"tag_name"`, which occurs exactly once in a release response, and the
  workflow compares the asset count after uploading instead of trusting per-request status codes.

## [0.3.1] - 2026-11-17

### Fixed

- **A slow backend call no longer freezes the gateway.** `Acquire` held the lease table's mutex across
  `drv.Acquire`/`Bind`; a 500ms creation for one identity blocked `Lookup`, `KeepAlive`, `ReleaseConn`,
  `Stats` and every other identity's `Acquire` for the same span (measured: 379ms). Backend calls now run
  with no lock held, a reconnect for an identity whose instance is being created waits on that row instead
  of on the whole table, and the liveness probe on the reuse path runs outside the lock too
  (`docs/adr/0012`).
- **A reaped instance can no longer be handed out while it is being destroyed.** `Reap` deleted the row
  before releasing the instance, so a reconnect in that window received the instance the reaper was
  about to destroy — and once it was released, a second identity could be given the same machine. The row
  is now marked `draining` until the backend has destroyed the instance, and a lease is only removed if
  the table still points at it.
- **A failed dial no longer leaves a dead lease in place.** A deleted instance used to be handed to every
  reconnect for `ttl`+`grace` (420s by default) while healthy capacity sat idle. The front end now asks
  the backend whether the object still exists: a confirmed gap drops the lease (`stale-binding`) and the
  same connection provisions a replacement, while an instance that still exists keeps its lease and is
  counted as unreachable.
- **Pod readiness means "port 22 answers", like the claim path.** `PodReady` is the kubelet's verdict on
  the container's readiness probe; images that start sshd from an entrypoint are Ready before they are
  dialable (ADR-0005).
- **Instances are no longer orphaned on error paths.** An instance that failed `Validate` is released
  (it was leaked), and adoption explicitly destroys instances it cannot own — no identity annotation, a
  duplicate identity annotation, or a description that cannot be dialled — instead of skipping them.
- **`Close()` closes live sessions.** Shutdown used to stop accepting and then wait for clients to hang
  up, so every rolling update reached the grace period and was killed. Sessions are now dropped after
  `-shutdown-delay` (2s by default), and the Deployment sets `terminationGracePeriodSeconds: 20`.
- **`host_key` is required.** An empty value only produced a warning; every restart then changed the
  fingerprint and every strict client stopped connecting. `-allow-ephemeral-hostkey` is the explicit
  opt-out for tests, and it is a flag rather than a config key.
- **An explicit `0` is a value, not a missing key.** `pool_size: 0` (the documented way to run a first
  smoke test without warm pods) silently became 2; `ttl: 0s` and `ssh.port: 0` silently became 360s and
  22. Explicit zeros are now kept where they mean something (`pool_size`, `grace`) and rejected where
  they cannot work (`ttl`, `ssh.port`, `provider.ready_timeout`).
- **A fingerprint must decode to 32 bytes.** A truncated SHA256 fingerprint passed `-check-config` and
  then matched no client.
- **The acceptance script no longer contains always-true assertions.** `check "$A" "$A"` passed when ssh
  failed entirely, and the AC5 line accepted any number. AC5 now reports `N/A` and fails the run unless
  `--allow-na` says the run is not claiming it.
- **`-R 0:host:port` can be requested twice.** The remote-forward listener set was keyed by the requested
  port, so the second request looked like a duplicate and `cancel-tcpip-forward` could never match.
- `known_hosts` appends are verified by reading the line back and serialised with a file lock.

### Added

- Lease and front-end tests that actually run concurrently (`-race` previously had no concurrent code
  path to look at), plus regressions for each item above.
- `byre_instances_discarded` metric; `reason` on the `lease released` log line.
- `docs/adr/0012`: lease-table locking and the `pending`/`leased`/`draining` phases.

### Changed

- `docs/architecture.md` and `docs/operations.md` moved to `docs/handbook/`, and the documentation index
  now separates the handbook from decisions and records. The runbook's log examples were rewritten to the
  lines the binary actually emits.

## [0.3.0] - 2026-11-17

The configuration schema now says what a backend *does*, instead of naming the product it happens to
be (ADR-0007). For an existing installation this is breaking: no 0.2.x configuration file loads
unchanged.

### Changed (breaking)

- `backend.type` is gone, replaced by `backend.provision` with four values: `claims` (a controller
  hands one over), `workloads` (we create the pod), `endpoints` (a fixed list of existing hosts) and
  `command` (a program does it). A file that still says `type` fails with a sentence rather than a
  schema error: `backend.type was replaced by backend.provision (claims|workloads|endpoints|command);
  the value "kubernetes" is not used`.
- `provider.kind` is gone, and so is `backend.type`. 0.2.x needed both: `type: kubernetes` +
  `provider.kind: sandbox-claim` → `provision: claims`; `type: kubernetes` + `provider.kind: pod` →
  `provision: workloads`; `type: static` (no `provider` block) → `provision: endpoints`.
- Two claim fields are renamed: `provider.claim_resource` → `provider.resource`, and
  `provider.claim_kind` → `provider.object_kind`.
- The `ssh` block now means the same thing under every provision, and readiness lives in one place
  (`provider.ready_timeout`) instead of being described per kind.

Old → new, whole backend:

```yaml
# 0.2.x
backends:
  - name: k8s-claims
    type: kubernetes
    namespace: "<namespace>"
    provider:
      kind: sandbox-claim
      template: "<template-name>"
      api_group: "<api-group>"
      api_version: "<api-version>"
      claim_resource: "<plural-resource>"
      claim_kind: "<Kind>"
    ssh: { port: 22, user: "<remote-user>", private_key: "/etc/byre/keys/id_key" }

# 0.3.0
backends:
  - name: k8s-claims
    provision: claims
    namespace: "<namespace>"
    provider:
      template: "<template-name>"
      api_group: "<api-group>"
      api_version: "<api-version>"
      resource: "<plural-resource>"
      object_kind: "<Kind>"
    ssh: { port: 22, user: "<remote-user>", private_key: "/etc/byre/keys/id_key" }
```

The `static` backend had no `provider` block at all, so its migration is a separate edit:

```yaml
# 0.2.x
backends:
  - name: lab
    type: static
    endpoints: ["192.0.2.11:22", "192.0.2.12:22"]
    ssh: { port: 22, user: "<remote-user>", private_key: "/etc/byre/keys/id_key" }

# 0.3.0
backends:
  - name: lab
    provision: endpoints
    endpoints: ["192.0.2.11:22", "192.0.2.12:22"]
    ssh: { port: 22, user: "<remote-user>", private_key: "/etc/byre/keys/id_key" }
```

The upgrade is the rename itself; nothing changed in what the gateway does at runtime. Run
`byre -check-config -config <file>` with the new binary before rolling it: the four provisions are
validated without contacting a cluster.

### Added

- `provision: command`, the escape hatch: an external program provisions the instance and prints one
  JSON object per acquire (`{"id","addr","user?","private_key?"}`). An optional `list` command lets a
  restarted gateway adopt what it left running; without it, orphans from that backend are the
  operator's to clean up, and `deploy/config.example.yaml` says so in a comment.
- `deploy/config.example.yaml` now shows all four provisions, each with only the fields it needs.
- `docs/handbook/backends.md`: field tables for the four provisions, the shared `ssh` block, the
  readiness rule per shape, failure behaviour, and the `command` contract with a worked script.
- `docs/handbook/troubleshooting.md`: each symptom with the log line that identifies it, the measured
  reclaim clock, and what `-check-config` exit 2 does and does not mean.
- Two facts that were previously discovered the hard way, now documented and measured: `endpoints` does
  not survive a gateway restart (its ownership is in memory, so the round-robin starts over), and `~` in
  `ssh.private_key` is not expanded — `-check-config` passes and the first dial fails.

### Changed

- The README now opens with what byre is, a five-minute Quick start that runs on one machine, and a table
  of where the SSH backends come from — the design argument that used to fill the file moved into
  `docs/handbook/architecture.md` §7. No code changed.
- `docs/architecture.md` and `docs/operations.md` moved to `docs/handbook/`, and the documentation index
  now separates the handbook from decisions and records.
- The maintenance rules in `CONTRIBUTING.md` point at the handbook, and so does the comment in
  `deploy/instances-rbac.example.yaml`.

### Fixed

- `-check-config` no longer needs cluster credentials. It validates the provisioning configuration and
  builds the drivers without API clients, so the shipped example returns 0 on a workstation that has
  never seen a cluster (it used to exit 2 with "unable to load in-cluster configuration", which made
  the documented pre-flight check unusable outside the cluster).
- The placeholder fingerprint in `deploy/config.example.yaml` was not valid base64, so the example the
  project ships failed its own validation.
- Error text and two tests still said `provider.kind` and `claim_resource`/`claim_kind`.
- Three files arrived unformatted; `make lint` (gofmt) is green again. (The commit that introduced
  them no longer exists after the history rewrite.)
- **The `command` backend adopts what it left running.** A gateway restart no longer
  destroys instances an agent is still using: the driver lists what it owns, and only what it
  can prove stale is removed.
- **A lease is invalid the moment its instance is gone** — no more forwarding to an address
  that no longer exists.
- **`/readyz` exists** and a truncated SSH banner is treated as a failure rather than a banner.

### Documentation

- `README.md` is rewritten to argue the design instead of announcing it: the connection pattern that
  breaks per-connection allocation, the four repairs that look obvious, the three invariants with the
  commands that check them, what the lease costs, and what is known to be wrong. `README.zh-CN.md`
  follows it section for section.
- `docs/architecture.md`, `docs/operations.md`, `docs/roadmap.md`, `docs-internal/release.md`,
  `docs/integrations/agent-runtime.md`, `examples/`, `deploy/rbac.yaml`, `.gitea/ISSUE_TEMPLATE/`
  and `CONTRIBUTING.md` use the provision vocabulary. The old words now appear only where they are
  deliberately kept: this file's migration notes, ADR-0003 (marked as superseded on the schema, with a
  pointer to ADR-0007), ADR-0007 itself, and the acceptance logs.
- README rewritten: what byre is, a five-minute Quick start, where the SSH backends come
  from, and the design argument moved to `docs/handbook/architecture.md`. Chinese translation
  follows section by section; `docs/handbook/` gains `backends.md` and `troubleshooting.md`.
- Documentation no longer carries this cluster's addresses; the registry section describes
  the two tiers without naming hosts.

### Build

- A release can now be rebuilt byte for byte from its own assets. The stamped date is the commit date in
  UTC, read once and shared by both architectures; it used to be `date -u` evaluated inside the
  per-architecture loop, so the arm64 and amd64 binaries of one tag were stamped seconds apart and the
  pair could not both match a rebuild.
- `build-info.txt` records what is needed to reproduce the bytes: version, full commit, tag, build date,
  the exact `ldflags` string, the `GOOS`/`GOARCH` of every asset, the Go toolchain, and the digest of the
  job image. It also carries a `reproduce=` line with the command to run.
- The release job names the toolchain it built with (`go1.23.12` in `library/ci-go:1.23`, digest
  `sha256:4066…`) and fails rather than publishing when the image's Go differs from that pin. The 0.2.0
  assets were built by go1.23.4 on a machine that was not this pipeline, which is why they cannot be
  reproduced from this source.
- `SHA256SUMS` now covers `build-info.txt` as well as the binaries. It cannot cover itself.
- The build lives in `make dist`, which the workflow calls: what the pipeline does and what a person runs
  locally are the same command.

## [0.2.0] - 2026-11-17

First release that is safe to publish. Two things make it breaking for existing installations, both
documented in `docs/rename-to-byre.md`:

### Changed (breaking)
- The project, module, binary, manifests, namespace and annotation prefix are **byre** (`byre.io/*`).
  An existing `keypod` deployment keeps running untouched; moving it is the cutover in the rename document.
- The gateway's own ServiceAccount now lives beside the cross-namespace Role the manifests always needed.

### Added
- `NOTICE`, `THIRD_PARTY_NOTICES.md`, DCO, `CHANGELOG.md`, `docs-internal/release.md`, `docs/README.md`, release pipeline.
- `docs/adr/0006`: the product owns host key persistence (PVC, generated on first start).


### Added
- `NOTICE` and `THIRD_PARTY_NOTICES.md` with the licence of every Go module and the digest of the licence
  file it was read from (Apache-2.0 §4(d) requires the `yaml.v2`/`yaml.v3` attribution to travel).
- Developer Certificate of Origin: `git commit -s`, a PR checkbox, and a CI check per commit.

### Changed
- The project is renamed **keypod → byre** (module path, manifests, docs). The rename is recorded with its
  collision evidence in `docs/rename-to-byre.md`; the running deployment keeps the old names until the
  cutover in that document is executed.
- Deployment manifests now carry the cross-namespace Role the gateway needs, and `fsGroup` matches the
  image's `USER` — a fresh `apply -k` used to produce a pod that could not read its own credentials.

### Fixed
- The host key is persisted on a PVC and generated on first start (`docs/adr/0006`), so a restart no longer
  changes the gateway's identity.
- `docs/operations.md` no longer claims `pool_size: 0` stops instance creation; it does not (the value is
  clamped to the default).

## [0.1.2] - 2026-11-17

### Fixed
- Host key persistence moved from a hand-made Secret to a PVC the product creates; first start generates and
  persists a key, restarts reuse it.
- Deployment pins the image by digest: a re-pushed tag left the node's cached image running while the
  Deployment reported the new tag.

## [0.1.1] - 2026-11-17

### Fixed
- `host_key` became configurable at all: without it the gateway minted a new key per process, so every
  client's `known_hosts` broke on restart.

## [0.1.0] - 2026-11-17

### Added
- First working gateway: publickey identity, session/exec, `-L`/`-R`, warm pool, declarative claim and pod
  backends, adoption after restart.
