---
title: "Limits: what byre deliberately does not do"
description: What byre deliberately does not do — single replica, no automated end-to-end gate, no multi-tenant isolation — and what is known to be broken.
---

# Limits and things known to be wrong

This page lists what is broken; [What 1.0 promises](stability.md) lists what will not change without a
major version. They are different questions and the answers are maintained separately.

Written down rather than discovered in production. If one of these blocks you, that is worth an issue.

## Single replica

One process holds the lease table, so a second replica would give one identity two instances. The
multi-replica designs are written down in the [roadmap](roadmap.md); neither is implemented.

The lease table can be moved out of the process — `lease.store: crd` keeps it in a `ByreLease` object in
etcd, which is what makes a restart re-adopt live leases instead of starting clean. That is durability, not
concurrency: it is still one writer. The preconditions a second replica would have to satisfy are in
ADR-0010.

## `/healthz` does not mean "I can hand out an instance"

It answers "the process is up" and prints the version stamped into the binary. A gateway missing its
cross-namespace grant is green, never warms its pool, and refuses every checkout with a 403. This is the
single most misleading failure in the project, and it is why
[Operations](handbook/operations.md) puts the grant check before everything else.

## `provision: command` adopts only what it can attribute

A restart adopts the instances that `list` reports with `annotations.byre.io/identity` and keeps the rest
with a warning — a deliberate leak in place of a destructive cleanup, so an un-annotated lister leaves warm
capacity behind rather than destroying live leases. Printing the annotation in `acquire` but not in `list`
(or the reverse) gives an instance that is listed but never matched to the identity that reconnects.

## The automated end-to-end gate, and where it stops

The harness is `BYRE_CFG=config.yaml BYRE_KEY=<client key> test/e2e/run.sh [--ttl-ok]`; it asserts
against a gateway that is already running, and without those two variables it exits 2. The `e2e` job of
`.github/workflows/ci.yml` runs the Kubernetes variant (`test/e2e/k8s.sh`) on `kind`: it creates pods
through the `workloads` backend and deletes one under a live lease. Two checks are marked N/A there
(adoption needs a restarted gateway; the unmanaged-host negative needs a hand-provisioned sshd).

The job reports a skip on a runner without a container runtime — the Gitea runner is job pods with no
docker daemon — so a green Gitea run does not mean the cluster half ran. An instance killed mid-session
and clock-jump injection remain untested (carried since v0.2).

## `endpoints` does not survive a restart

That driver keeps ownership in memory, so a restarted gateway round-robins again and a client that
reconnects lands on whichever endpoint is next. `claims` and `workloads` do survive, because the identity is
written onto the object itself.

## In a new instance, the home directory is empty — and the client may not notice {#empty-home}

A lease guarantees the same instance only while it is being renewed. Once `ttl` plus `grace` passes
with no connection, the instance is reaped; the next connection from the same identity gets a new one
with an empty home. Measured on a real deployment: a client that believed it had already pushed its files
found `~/.hermes` missing 1104 files including the kubeconfig, `shell` exiting 126, and a sandbox whose
name changed mid-conversation.

byre cannot close this from its side: the expiry is the mechanism working as designed, and a banner or
environment variable telling the client "this is a different instance" is only useful to a client that
reads it. The fix belongs in the client — re-sync unconditionally on every connection, or verify an
instance token before trusting the remote side. A client that does not notice is how a build ends up running
in an empty directory: [the four-command walkthrough](agent-ssh-build-failed.md) starts from that error and
works back to the lease.

Until then the honest statement is: the gateway guarantees instance continuity only inside the lease
window. `ttl` decides how often that window is tested. Raising it to `24h` is a deliberate trade of
capacity for continuity, not a repair.

**Files can survive it; processes cannot.** `volumes:` gives each identity a claim named after its stable
name, so the next instance from the same identity reattaches the same directory instead of an empty one —
rotating a key keeps the home. Two costs, both real: that backend loses the warm pool (a pooled pod is
created before its identity is known, and a pod's volumes are fixed at creation time), and nothing outside
the mounted path is kept. Memory, running processes, and anything written to `/tmp` are gone on every
expiry. [The roadmap](roadmap.md) records when this landed and what it replaced.

## Why the instance is destroyed instead of suspended

The section above describes destruction as the design working. Readers arriving from e2b or from
`kubernetes-sigs/agent-sandbox` ask the obvious follow-up: why destroy it when you could suspend it?

Three implementations, and what each can actually preserve:

| approach | survives | cost |
|---|---|---|
| cgroup freeze (the pod is suspended in place) | processes and memory — but only while the node keeps the pod | collides with the scheduler: one eviction, node drain or memory-pressure kill ends it; the instance is pinned to that node |
| volume persistence (`volumes:`, implemented) | files under the mounted path | processes and memory are gone; the warm pool is unavailable for that backend |
| CRIU checkpoint / VM snapshot | everything | needs a particular runtime (CRIU, Firecracker) and an order of magnitude more operations |

byre implements the middle row and stops there. The first row looks cheap until a node is drained. The
third belongs to whoever operates the runtime, not to a gateway that speaks SSH.

**This is not an argument that the middle row is enough.** e2b's issue #2056 and `agent-sandbox`'s
PR #2587 both document their own `Suspend`/`Resume` terminating and recreating the pod, so what they call
"suspend" loses everything in memory. If byre ever implements suspend it has to name which row it is in
those words — and the row that keeps a process alive has to state the node-affinity cost in the same
sentence, not in a footnote.

## An explicit `grace: 0s` is kept as written {#grace-zero}

Omitting `lease.grace` gives the 60 s default; writing `grace: 0s` keeps a zero reconnect window, so a
disconnect ends the lease share. `lease.pool_size: 0` works the same way: it means no warm capacity.
[Concurrency](handbook/concurrency.md#time-bounds) has every default in one table.

## First connections can lose a race with an empty pool {#first-connections-race}

With `claims` and a warm pool that has been drained, several identities connecting at once can outrun the
controller: the claim exists before the pod is `Ready`, and a connection arriving in that window is closed
(`Connection ... closed by remote host`). The lease is created anyway, so retrying a second later succeeds.
Raising `SandboxWarmPool.replicas` above your expected concurrent first connections avoids it.
[Concurrency](handbook/concurrency.md#warm-pool) is the full page: what else closes a connection under
load, how the two pool knobs differ, and how `ready_timeout` bounds an attempt that cannot get one.

## Node choice is not byre's decision

If your cluster has nodes of very different speed, an identity can land on a slow one and stay there for the
whole lease — byre does not reschedule. Measured on a mixed cluster: the same workload took 1.7 s on the
fast nodes and 10.5 s on the slow ones. Use `nodeSelector` or `affinity` on the `SandboxTemplate` if that
matters to you.

## Not in v1

Multi-replica consistency, dynamic backend balancing, multi-tenancy, a UI.
Anything specific to one product belongs in an integration example, not in the gateway.
Per-identity quotas and billing are not here either: they belong to a scheduler, not a transport
([Concurrency](handbook/concurrency.md#semantics)).

**A per-identity home directory is implemented, with a cost.** `volumes:` gives each identity a claim
named after its stable name, so rotating a key reattaches the same home rather than losing it. It rules
out the warm pool for that backend, because a pooled pod is created before its identity is known and a
pod's volumes are fixed at creation time. Losing the warm pool is the trade; see
[the roadmap](roadmap.md).

Nothing persists *inside* a running instance beyond that home: memory, running processes and anything
written outside the mounted path go away when the lease ends. That is the lease contract, not an
oversight.
