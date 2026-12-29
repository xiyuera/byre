---
jsonld: true
title: "SSH gateway for AI agents — lease-based sandboxes"
description: A lease-based SSH gateway for AI agent sandboxes. The client's public key is the lease, so one agent keeps one instance. ./run.sh starts it in a minute.
---

<style>
.hero-actions{display:flex;flex-wrap:wrap;gap:.6rem;align-items:center}.hero-actions p{margin:0}.hero-actions .md-button{margin:0}
</style>

<div class="hero" markdown>

<p class="hero__kicker">Open source · Apache-2.0</p>

<h1>byre</h1>

<p class="hero__lead">
The SSH gateway for agent sandboxes.
<span>The client's public key <em>is</em> the lease: one agent keeps one instance exclusively until the lease expires.</span>
</p>

<div class="hero__actions hero-actions" markdown="block">

[Start in 30 seconds](getting-started/quickstart.md){ .md-button .md-button--primary }

[Read the design](handbook/architecture.md){ .md-button }

[Operations](handbook/operations.md){ .md-button }

[Copy a prompt to your agent](#agent-prompt){ .md-button }

</div>

</div>

---

<!-- agent-prompt-box -->

## See it in action

The replay below is a verbatim recording of a blind onboarding run: a third-party agent with no
prior context, given only the [copy-paste prompt](#agent-prompt), on a clean Ubuntu 24.04 machine
in December 2026. It inspects the machine, asks one combined round of questions, installs from
public GitHub, proves that two SSH connections from the same key land on the same instance, and
cleans up. The demo follows the page language; switch it with the site's language selector. Its
pasted prompt predates minor later wording tweaks, so it may differ slightly from the current
copy. Static posters: <a href="/assets/images/agent-demo.en.png">English</a> ·
<a href="/assets/images/agent-demo.zh.png">中文</a>.

<iframe src="/assets/agent-demo.html?lang=en" width="100%" height="660" loading="lazy" title="Animated replay of a real byre onboarding session" style="border:0;border-radius:8px"></iframe>

## The problem it solves

An agent that syncs a working tree, builds, copies the artefact back and holds a port forward is one task
spread across four SSH connections. A plain jump host hands each connection to whatever instance is free,
so the second command lands somewhere else and every individual command *succeeds* — the agent's bookkeeping
describes one filesystem while it has actually been given four.

byre keys allocation on the one identifier SSH already verifies: the public key the client proved it holds.
That is the identity, and the lease hangs off it.

```mermaid
flowchart LR
    agent["agent<br/>identity = the lease"]
    byre["byre :2222<br/>SSH front end"]
    lease["lease table<br/>ttl + grace · warm pool"]
    inst["instance :22<br/>a container, a VM,<br/>a lab machine — anything with sshd"]

    agent -->|"ssh (pubkey)"| byre
    byre -->|"ssh (pool key)"| inst
    byre -.->|"looks up"| lease
```

## What you get

| | |
|---|---|
| **Identity is the key** | No token to remember, no control master to hold open. The key the client already authenticates with is the address. |
| **Leases, not connections** | Idle time ends the lease: after `ttl` plus `grace` the instance returns to the pool. Reconnects inside the grace window find the same machine. |
| **Four provisioning shapes** | `endpoints` (a fixed list), `workloads` (pods from an image), `claims` (a CRD warm pool), `command` (your own acquire/release/list programs). Pick per backend. |
| **Survives a restart** | The Kubernetes backends write the identity onto each instance as an annotation, so a new process re-adopts live leases before it warms anything. Lease state can optionally live in a CRD instead of memory. |

## Thirty seconds, with Docker

No Go, no cluster, nothing to edit:

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

It generates the keys, renders the config, builds a sandbox image, starts both containers and prints the
one `ssh` command you need. Connect twice and you get the same instance; wait out the 120s ttl and it is
released.

## Pick your path

| you want | start here | cluster needed |
|---|---|---|
| To see it work in 30 seconds | [Quick start](getting-started/quickstart.md) | no |
| Let my coding agent set it up | [Agent prompt](#agent-prompt) | no |
| A gateway in front of machines you already have | [Choose a backend](getting-started/backends.md) | no |
| Sandboxes created on demand in Kubernetes | [Kubernetes](getting-started/kubernetes.md) | yes |
| To read the design before trusting it | [Architecture](handbook/architecture.md) | — |
| To see what a plain jump host gets wrong | [Why not a jump host](why-not-a-jump-host.md) | no |
| To run one command per lease from a script | [byre exec](byre-exec.md) | no |
| What load looks like: no queue, no retry, pool sizing | [Concurrency](handbook/concurrency.md) | — |
| A runnable example per provisioning shape | [Examples](examples/index.md) | no |
| To see everything at once | [Documentation index](documentation-index.md) | — |

## Web console

Since **v1.4.0**, the gateway serves a bilingual English/Chinese console at `/ui/` on port `8099`: Overview, Leases and
Backends views, risk-ordered lease triage, read-only by default, and an optional token-protected
management mode for renewing, releasing, rebuilding, draining and adjusting warm pools.

<img src="/assets/web-console-overview.en.png" alt="byre web console overview">

See [Operations](handbook/operations.md#human-status-views) for access, screenshots of the detail drawer,
and management API examples.

## Status

Latest release: **v1.4.1**, a patch on top of **v1.4.0** — the version that added the bilingual React
web console and Bearer-protected management API on top of leader election, multi-replica forwarding and
voluntary drain for hot rolling upgrades. 1.4.1 aligns the default idle reclaim window with the Helm
chart's 10 minutes and fixes the console's warm-pool count.
Identity, lease, warm pool and adoption across restarts have been
verified on a real cluster, and an automated end-to-end gate runs in CI on changes that touch code (it
skips on runners without a container runtime). Multi-replica deployment is supported, while an open SSH
session stays bound to the pod that holds it. [Limits](limits.md) explains that boundary and what is
deliberately out of scope. The web console and Bearer-protected management API above ship in **v1.4.0**
and later; the older v1.3.0 image does not include them. What a 1.x minor version will not break is in
[stability](stability.md).

Apache-2.0. Renamed from `keypod` — not affiliated with any same-named project, and the licence grants no
trademark rights.

Agents: [llms.txt](https://byre.xiyuera.site/llms.txt) is the site index;
[llms-full.txt](https://byre.xiyuera.site/llms-full.txt) holds every page in one generated file.
