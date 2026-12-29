# byre

<img src="docs/assets/logo-readme.svg" alt="byre" width="56">

**English** · [中文](README.zh-CN.md) · **[Documentation ↗](https://byre.xiyuera.site/)**

[![documentation](https://img.shields.io/badge/docs-byre.xiyuera.site-009485?logo=readthedocs&logoColor=white)](https://byre.xiyuera.site/) [![agent prompt](https://img.shields.io/badge/agent_prompt-copy_%26_paste-009485)](https://byre.xiyuera.site/for-agents/)

## Try it with your coding agent

**Copy one prompt and paste it to your coding agent.** It checks your machine, asks one round of
questions, installs byre from public GitHub, proves two connections share one lease, and cleans up.
[Prompt page (copy button)](https://byre.xiyuera.site/for-agents/) ·
[raw markdown](https://raw.githubusercontent.com/xiyuera/byre/main/docs/for-agents.md) ·
[`llms.txt`](https://byre.xiyuera.site/llms.txt) · [`byre` skill](skills/byre/SKILL.md) for ongoing
deploy and monitoring help.

[![byre agent demo — a real onboarding session, replayed](docs/assets/images/agent-demo.en.png)](https://byre.xiyuera.site/#see-it-in-action)

[Watch the replayed real session](https://byre.xiyuera.site/#see-it-in-action): a zero-context agent, one prompt, from machine check to cleanup.

<details>
<summary>Show the prompt (36 lines; opening excerpt)</summary>

```text
You are helping me try byre on my machine using only public open-source resources.

What byre is: an open-source SSH lease gateway for agent sandboxes. Each client public key maps to one identity, and each identity holds one leased instance until it goes idle past ttl+grace, so multiple SSH connections from the same key land on the same machine. Public docs: https://byre.xiyuera.site/ (agent index at https://byre.xiyuera.site/llms.txt; if that index 404s, fall back to the docs site and the GitHub repository directly). Source and releases: https://github.com/xiyuera/byre . Use ONLY these public sources. Never use private git hosts, internal package mirrors, or any repository URL you find inside my files.

Goal: run the local byre quickstart with Docker, prove the lease behavior to me, and clean up afterwards, unless I ask for a different backend.

Follow these phases. Talk to me in my own language.
```

Full copyable version: <https://byre.xiyuera.site/for-agents/> (raw: <https://raw.githubusercontent.com/xiyuera/byre/main/docs/for-agents.md>)

</details>

![byre — one public key, one identity, one leased machine](docs/assets/byre-intro.en.png)

byre is the SSH gateway layer for agent sandboxes: it keys the lease on **identity** — the client's
public key — not on a connection, so one agent keeps one instance exclusively until the lease expires.

An agent that syncs a working tree, builds, copies the artefact back and keeps a port forward open is one
task spread over four SSH connections. byre gives all four the same machine, without the client holding a
control master open or remembering an identifier: the key it already authenticates with is the address.

> Status: latest release **v1.4.1**, with a bilingual React web console and token-protected management
> API, leader election (`ha.enabled: true`) for multi-replica deployments and voluntary drain for hot
> rolling upgrades. All four provisioning shapes (`endpoints`, `workloads`, `claims`, `command`) and a
> CRD-backed lease store are in the tree, and an automated end-to-end gate runs in CI (`e2e` in
> `.github/workflows/ci.yml`, which skips on runners without a container runtime). Open SSH sessions stay
> on the pod that holds them; see [Limits](#limits-and-things-known-to-be-wrong). The console and
> management API below ship from **v1.4.0** on (they are not in the `v1.3.0` image).

> Renamed from `keypod` (see `docs/rename-to-byre.md`). Not affiliated with, endorsed by, or derived from
> any same-named project; the name is a cowshed, and the licence grants no trademark rights.

## What it is

```mermaid
flowchart LR
    agent["agent<br/>identity = the lease"]
    byre["byre :2222<br/>SSH front end"]
    lease["lease table<br/>a ByreLease per identity<br/>ttl + grace · warm pool"]
    inst["instance :22<br/>a container, a VM, a lab machine —<br/>anything that runs sshd"]

    agent -->|"ssh (pubkey)"| byre
    byre -->|"ssh (pool key)"| inst
    byre -.->|"looks up"| lease
```

The gateway authenticates the client with a public key and nothing else. From that key it derives an
identity, and the identity holds exactly one instance for as long as it keeps connecting. Idle time ends a
lease: after `ttl` (600s by default) plus `grace` (60s) the instance goes back to the pool. The grace
window is what makes a client's own idle timeout — 300s for `ssh` with `ControlPersist` — invisible; the
reconnect lands inside it and finds the same instance.

byre creates no containers itself. It asks a **backend** for an instance and gets back an `{id, addr,
user, key}` record. Four provision shapes — `endpoints`, `workloads`, `claims`, `command` — decide where
the instance comes from ([Configuration](#configuration-where-do-the-ssh-backends-come-from)). Two
listeners, no database, no sidecar: SSH on `:2222`, HTTP on `:8099` (`/healthz`, `/readyz`, `/metrics`,
`/status`, `/ui/`). With `lease.store: crd` (the Helm and example-config default) the lease table lives in
`ByreLease` objects and a restart re-adopts live leases before warming anything; unset, it lives in memory
and a restart rebuilds from the identity annotation the Kubernetes backends write onto each instance.

Three consequences worth knowing up front. A shared private key is a shared instance, so key distribution
*is* access control and aliases in the config only change log labels. Idle is measured with the wall clock,
so an agent that thinks longer than `ttl` + `grace` comes back to a fresh instance. And instances are not
storage: anything that must outlive a lease goes somewhere else.

The same pages are published as a site — easier to read than a wall of markdown:

[![the byre documentation site](docs/assets/images/landing.png)](https://byre.xiyuera.site/)

## Why not a plain jump host

A jump host hands each connection to whatever is free, so one task spread over four SSH connections can
land on three machines while every individual command exits 0. The fix is to key allocation on something
that outlives a connection, and after authentication SSH carries exactly one such thing — the public key
the client proved possession of. That is the identity, and the lease hangs off it. The worked four-command
example: [Why not a jump host](https://byre.xiyuera.site/why-not-a-jump-host/). The four obvious repairs —
source address, session id, per-connection containers, `ControlMaster` — and why each fails:
[Architecture](https://byre.xiyuera.site/handbook/architecture/#7-why-the-obvious-alternatives-do-not-work).

## Quick start

**Your coding agent can run this quickstart for you: [copy one prompt](https://byre.xiyuera.site/for-agents/).**

**Thirty seconds, with Docker.** Nothing to edit, no Go, no cluster:

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

It generates the keys, renders the config, builds a sandbox image, starts both containers and prints
the one `ssh` command you need. Connect twice and you get the same instance; wait out the 120s ttl and
it is released. [`examples/quickstart/`](examples/quickstart/README.md) explains what you are looking
at and how to move from it to a real deployment.

**Without Docker**, five minutes and one machine you can already reach over SSH. The simplest backend is
`provision: endpoints`: nothing is created, the gateway only decides who gets which host. For the five
minutes below that host can be any Linux box with `sshd`, including the one you are sitting at.

**1. Build.**

```sh
go build -o byre ./cmd/byre
./byre -version          # dev (none, unknown)
```

**2. Write a config.** Two endpoints, one client identity. Replace `<remote-user>`, the hostnames and the
key path; leave everything else alone for now.

```yaml
listen: ":2222"
host_key: /var/lib/byre/hostkey/id_ed25519

lease:
  ttl: 600s
  grace: 60s

backends:
  - name: lab
    provision: endpoints
    endpoints: ["instance-1.example.com:22", "instance-2.example.com:22"]
    ssh:
      user: "<remote-user>"
      private_key: /etc/byre/keys/id_key
      host_key_policy: strict

identities:
  - fingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    backend: lab
```

The fingerprint is the client's, not the gateway's, and `host_key` is the gateway's own key — the one
clients pin. Point `host_key` at durable storage: it is created on first start if the file is absent, and
leaving the field empty gives an ephemeral key that changes on every restart.

```sh
ssh-keygen -lf ~/.ssh/id_ed25519.pub -E sha256
# 256 SHA256:ihSSTfidE8FBRGaLem2sknNk2tDW5LM67WReyPggABU you@laptop (ED25519)
```

**3. Validate before starting.** This reads the file, applies defaults, builds every driver without
touching a cluster, and exits 2 on any violation — listing all of them at once:

```sh
./byre -check-config -config config.yaml; echo "rc=$?"
```

`rc=0` means the file is self-consistent, and nothing more: a `<placeholder>` where a value belongs and
the all-zero fingerprint shipped in `deploy/config.example.yaml` both pass, because only the shape is
checked. It says nothing about the cluster, the instances, or whether the keys exist.

**4. Start it.**

```sh
./byre -config config.yaml
```

```
{"level":"WARN","msg":"generated a new host key and persisted it","path":"/var/lib/byre/hostkey/id_ed25519","fingerprint":"SHA256:VdUlcld0d1sqsRaX5qTtINtES2iIIFsLiYBxVmAuzC0","note":"clients that pinned a previous key must be updated"}
{"level":"INFO","msg":"ssh front end listening","addr":"[::]:2222","identities":1}
{"level":"INFO","msg":"health endpoint listening","addr":":8099"}
```

The `WARN` appears once, on the first start, and never again: the key is written to `host_key` and
reused. These listings drop the `time` field, which every line carries. `-listen 127.0.0.1:2223`
overrides the address from the file for one run.

**5. Connect.** The username is ignored — the key decides everything — so `anything` is as good as
anything else. Connect twice and watch the gateway's log: both lines name the same `instance`.

```sh
ssh -p 2222 -i ~/.ssh/id_ed25519 \
    -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new \
    anything@127.0.0.1 'hostname; ls'
```

```
{"level":"INFO","msg":"session open","identity":"ihSSTfidE8FBRGaL","backend":"lab","instance":"instance-1.example.com:22"}
{"level":"INFO","msg":"session open","identity":"ihSSTfidE8FBRGaL","backend":"lab","instance":"instance-1.example.com:22"}
```

A second identity — another key under `identities` — gets the other endpoint. A key nobody registered is
refused during authentication: `Permission denied (publickey)`.

**6. Check health and metrics on the HTTP listener.** It also serves `/status` and `/ui/`:

```sh
curl -s localhost:8099/healthz                  # ok dev (none, unknown)
curl -s localhost:8099/readyz                    # ready: pool target map[l:2] warm map[l:2]
curl -s localhost:8099/metrics | grep '^byre_'  # byre_up 1, byre_leases_idle 1, byre_pool_target{backend="lab"} 0
```

`/healthz` answers "the process is up"; `/readyz` answers "can this process provision an instance" and
stays 503 while a configured pool is empty and the last fill failed (ADR-0011). `pool_size` is a no-op for
`endpoints`, which creates nothing to pre-warm. The health port `:8099` is compiled in, not configurable: a
second gateway on the same host logs `health endpoint failed: listen tcp :8099: bind: address already in use`
and shuts down.

## Web console

byre serves a bilingual React console on the existing `:8099` listener at **`http://<gateway>:8099/ui/`**
(`kubectl port-forward -n byre-system svc/byre 8099:8099`, then open `http://localhost:8099/ui/`): three
views — Overview, Leases, Backends — a risk-ordered attention list, 10s auto-refresh and a lease details
drawer. The read side has no login of its own; reach it over the pod network, ClusterIP or a port-forward,
not an open public LoadBalancer.

![byre web console overview](docs/assets/web-console-overview.en.png)

Management mode is opt-in via `BYRE_ADMIN_TOKEN` (valid UTF-8, at least 32 bytes) on `byred`: renew,
release, rebuild, drain and warm-pool writes, each guarded by revision checks, typed confirmations and
`Idempotency-Key`. Without the token every write endpoint — `POST /drain` included — returns
`503 admin_disabled`; since v1.4.0 drain requires the Bearer token where v1.3.0 accepted anonymous calls.
`byre status` (alias `byre ls`) is the read-only CLI. Views, management API, `/status` fields, drain
semantics and upgrade steps: [Operations](https://byre.xiyuera.site/handbook/operations/#web-console).

## Configuration: where do the SSH backends come from

A backend answers two questions: how an instance comes into existence (`provision`, four values, none of
them a product name) and how it is reached over SSH. Pick from what you already have:

| `provision` | what it gives you | details |
|---|---|---|
| `endpoints` | hosts that already exist; nothing is created, the gateway only decides who gets which | [field reference](https://byre.xiyuera.site/handbook/backends/#endpoints) |
| `workloads` | a fresh Pod per lease in your Kubernetes namespace, deleted on release | [field reference](https://byre.xiyuera.site/handbook/backends/#workloads) |
| `claims` | an object from your claim-shaped controller (the GVK is configuration), with a warm pool | [field reference](https://byre.xiyuera.site/handbook/backends/#claims) |
| `command` | your own program provisions — cloud VMs, Incus/LXD, a CMDB | [field reference](https://byre.xiyuera.site/handbook/backends/#command) |

Shared by all four: the `ssh` block (user, the gateway's own `private_key`, `host_key_policy`) — the
instance must trust the gateway's public key, and byre never installs it for you. `ssh.port` parses but no
driver reads it; the port comes from `addr` or the `endpoints` entries. Field tables, readiness rules,
failure behaviour and the full `command` contract: [Backends in detail](https://byre.xiyuera.site/handbook/backends/).
Which shape fits: [Choose a backend](https://byre.xiyuera.site/getting-started/backends/).

## Deploy: Docker and Kubernetes

A container image and a kustomize overlay live in the repo; neither is needed to try the gateway. Push the
image, pin it by digest in `deploy/` (the checked-in reference is a placeholder kustomize matches
literally), create the `byre-pool-key` Secret, `kubectl apply -k deploy/`, then apply the cross-namespace
grant separately — skipping it leaves `/healthz` green while every checkout returns 403. Install, rotation,
RBAC and symptoms: [Operations](https://byre.xiyuera.site/handbook/operations/). The end-to-end cluster
recipe: [Kubernetes](https://byre.xiyuera.site/getting-started/kubernetes/).

## How it compares

| category | examples | where it differs from byre |
|---|---|---|
| Enterprise access proxies | Teleport, HashiCorp Boundary | the unit is a person and a host that already exists; nothing allocates or recycles instances |
| SSH reverse proxies | [sshpiper](https://github.com/tg123/sshpiper) | routing is a static map; nothing is leased, and the same client may land on a different upstream next time |
| microVM lease gateways | [spoond](https://github.com/jrimmer/spoond) | closest in spirit, but the client must remember and present a lease id or tag, and the substrate is its own orchestrator |
| agent-sandbox SSH examples | [Containarium SSH Sandbox](https://agent-sandbox.sigs.k8s.io/docs/use-cases/examples/containarium-ssh-sandbox/) | the session is pinned by a forced command; no identity lease, no TTL |

The gap all four leave is the same: a client that comes back three minutes later is either not recognised
at all, or recognised only because it repeats an identifier it was handed earlier. byre takes the one
identifier SSH already verifies — the public key — and hangs the lease on it. The price is in
[Limits](#limits-and-things-known-to-be-wrong).

## Limits and things known to be wrong

Written down rather than discovered in production. The full list, with measurements:
[Limits](https://byre.xiyuera.site/limits/).

- **Session ownership is per pod.** Leader election and `lease.store: crd` make multi-replica allocation
  safe and voluntary drain keeps live sessions across a hot upgrade, but an established SSH connection
  still terminates on the process that holds it: a plain SIGTERM or undrained rollout cuts its sessions.
- **`/healthz` does not mean "I can hand out an instance".** A gateway missing its cross-namespace grant is
  green, never warms its pool, and refuses every checkout with a 403.
- **`provision: command` adopts only what it can attribute.** A restart adopts the instances `list` reports
  with `annotations.byre.io/identity` and keeps the rest with a warning — a deliberate leak in place of a
  destructive cleanup.
- **`endpoints` does not survive a restart.** Ownership lives in memory, so a reconnect after a restart
  lands on whichever endpoint is next — measured, not inferred. `claims` and `workloads` do survive.
- **The automated e2e gate stops in places.** CI runs the Kubernetes variant on `kind`; adoption and the
  unmanaged-host negative are N/A there, a runner without a container runtime reports a skip, and an
  instance killed mid-session and clock-jump injection remain untested.
- **Explicit zeros are kept as written.** `grace: 0s` means no reconnect window; `pool_size: 0` means no
  warm capacity. Out of scope: dynamic backend balancing, cross-instance state beyond configured volumes,
  multi-tenancy.

## Documentation

| document | what it answers |
|---|---|
| [For your agent — copy one prompt](https://byre.xiyuera.site/for-agents/) | your coding agent installs from public GitHub, proves the lease, cleans up |
| [handbook/architecture](https://byre.xiyuera.site/handbook/architecture/) | identity, lease, pool, backends, readiness — how the pieces fit, and why the obvious repairs fail |
| [handbook/backends](https://byre.xiyuera.site/handbook/backends/) | the four provisions in detail: field tables, readiness, failure behaviour, the `command` contract |
| [handbook/operations](https://byre.xiyuera.site/handbook/operations/) | install, RBAC, host-key rotation, metrics, the web console and management API, upgrading, symptoms |
| [handbook/troubleshooting](https://byre.xiyuera.site/handbook/troubleshooting/) | what each failure looks like from the client and from the gateway log |
| [handbook/concurrency](https://byre.xiyuera.site/handbook/concurrency/) | what happens under load: no queue, no retry, the warm-pool knobs and the poll each wait loop does |
| [byre-exec](https://byre.xiyuera.site/byre-exec/) | the optional `byre-cli` wrapper: one command per lease, exit codes that separate the command from the connection |
| [examples/](examples/) | one runnable configuration per shape, plus `examples/local-quickstart/` — the Quick start above as a file you can copy |
| [examples/docker-sandbox/](examples/docker-sandbox/README.md) · [examples/kubernetes-sandbox/](examples/kubernetes-sandbox/README.md) | the two starter kits: a complete gateway + sandbox deployment on plain docker, and the same on Kubernetes with a claim-based controller |
| [charts/byre/](charts/byre/README.md) | the same Kubernetes shape as a Helm chart — defaults install and start, `sandbox.enabled` adds the template and pool |
| [roadmap](https://byre.xiyuera.site/roadmap/) · [adr/](docs-internal/adr/) | what is absent from v1 and in what order it would arrive; the decisions, with the conditions that would reverse them |
| [acceptance/](docs-internal/acceptance/) · [documentation index](https://byre.xiyuera.site/documentation-index/) | what was verified on a real cluster; the index of everything else |

Some of it is English only, and saying so beats a reader discovering it: `docs-internal/` (release, i18n,
ADRs, acceptance), `deploy/gitea-runner/`, `charts/byre/` and the shape and starter-kit READMEs under
`examples/`. Every page of the docs site has a Chinese edition. `scripts/check-i18n.sh` prints the pages it
tracks as `UNTRANSLATED` instead of skipping them; the rest are English only by the rule in
[`docs-internal/i18n.md`](docs-internal/i18n.md), not by omission.

## Dependencies

`golang.org/x/crypto/ssh` for the protocol; `k8s.io/client-go` with `api` and `apimachinery` for the
`claims` and `workloads` backends (the other two need none of it at runtime); `gopkg.in/yaml.v3` for the
configuration file. Five direct modules, no gateway, proxy, cache or sidecar — one static binary with two
listeners. Licences: [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

## Contributing

`main` is protected: direct pushes are rejected for every account, the owner's
included. Changes go through a pull request with four green checks and one
approval. The rules, and the two operations that are exempt from them, are in
[CONTRIBUTING.md](CONTRIBUTING.md).

Participation is covered by [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md), adapted from the Contributor
Covenant 2.1.

## License

Apache-2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).
