---
title: "Concurrency: no queue, no retry, and a pool that sets the limit"
description: "byre queues nothing and retries nothing: what closes a connection under load, how to size the warm pool, and the Kubernetes API limit behind its readiness poll."
---

# Concurrency

byre allocates instances; it does not schedule work. This page gathers in one place what happens when
many clients arrive at once — no queue, no concurrency limit, no retry — and why the warm pool is the
only lever that changes the answer. [Limits](../limits.md) states the contract; this page explains the
behaviour behind it.

## Nothing waits: no queue, no limit, no retry {#semantics}

A connection is authenticated by its key, mapped to an identity, and handed to that identity's
backend. Nothing queued it first and nothing caps how many the gateway serves at once. When no
instance can be produced, the gateway logs `no instance for identity` and closes the connection
(`internal/sshfront/server.go:329-332`, `:369-374`). The client sees `Connection to <host> closed by
remote host`; `byre-cli` exits 125. The next attempt is the client's to make.

"No retry" is about the client's request: a failed acquire is not looped and not replayed. Two bounded
repairs inside the gateway are not exceptions to that. When an instance a lease already owns has
disappeared, `provisionReplacement` tries one fresh acquire and dial inside the same connection —
"One retry, not a loop" (`internal/sshfront/server.go:423-431`) — and a bind race against another
replica is retried a fixed number of times. Both repair a lease the gateway already holds; neither
runs a request twice. Two connections for the same identity do not race to create two instances
either: the second waits on the first one's in-flight acquire and then re-reads the table
(`internal/lease/manager.go:501-511`).

Per-identity quotas and billing belong to a scheduler, not to a transport
([roadmap](../roadmap.md#deliberately-not-planned)); the gateway hands out one instance per identity
and counts nothing per identity beyond the lease table.

```mermaid
flowchart TD
    A["client connects, key is known"] --> C{"a lease for this identity?"}
    C -->|"yes"| D["dial the instance"]
    C -->|"no"| E{"warm instance in the pool?"}
    E -->|"yes"| F["bind it to the identity"]
    E -->|"no"| G["ask the backend for one now"]
    F --> D
    G -->|"got one"| D
    G -->|"error, or ready_timeout"| X["connection closed"]
    D -->|"answers"| H["session open"]
    D -->|"error"| X
```

## The warm pool is the only capacity control {#warm-pool}

With `claims` or `workloads`, every instance is a real pod, and the warm pool is the one place where
capacity exists before a client asks for it. Two knobs live at two layers:

| knob | whose | what it holds |
|---|---|---|
| `lease.pool_size` (default `2`) | the gateway | warm instances its own pool keeps per backend that implements `Create` — `claims` and `workloads` only. `endpoints` and `command` have no pool; `pool_size: 0` means no warm capacity, and is honoured as written (`internal/config/config.go:207-212`, `internal/lease/pool.go:45-48`). |
| `SandboxWarmPool.replicas` | the sandbox controller | pods pre-built for claims to bind to. byre only names the pool: `provider.warm_pool` is sent as `warmPoolRef` on every claim it creates (`internal/backend/kubernetes.go:1064-1068`). |

A gateway-side checkout takes from the warm list; if the list is empty, acquire is not queued — the
driver is asked to create one on demand (a new pod, or a new claim against the warm pool), which pays
the cold-start cost up to `provider.ready_timeout`. After a checkout the pool refills in the
background, never during the checkout (`internal/lease/manager.go:608-610`), and the warmer ticks
every 15 s.

Size `SandboxWarmPool.replicas` above the number of concurrent first connections you expect. A
drained pool means concurrent first connections race the controller: the claim exists before its pod
is `Ready`, a connection landing in that window is closed, the lease is created anyway, and a retry
a second later succeeds. [Limits](../limits.md#first-connections-race) records that race; warm pods
exist in addition to leased ones, so size the total, not just the steady state
([Kubernetes](../getting-started/kubernetes.md#sizing)).

## The Kubernetes API budget behind the poll {#api-budget}

client-go's default client-side limiter is 5 QPS with a burst of 10, and byre does not override it.
Every readiness poll is one GET against the API server and spends from that budget. That is the
reason the two Kubernetes polls do not share an interval:

| poll | interval | where |
|---|---|---|
| `waitForPod` (`workloads`) | 1 s | `internal/backend/kubernetes.go:975-979` |
| `waitForClaim` (`claims`) | 250 ms | `internal/backend/kubernetes.go:1151-1153` |

`waitForPod` polls at 1 s, not 250 ms: at four polls a second, the acquire that follows a create had
no quota left and failed with `rate: Wait(n=1) would exceed context deadline` — a provisioning
timeout that was really a self-inflicted rate limit (`internal/backend/kubernetes.go:975-978`). Both
polls stop at `provider.ready_timeout`. The budget is spent by the gateway process across concurrent
acquires: several cold starts at once poll more in aggregate than one does. Warm capacity is what
keeps acquires off the create-and-poll path.

## Time bounds {#time-bounds}

Each number below bounds one stage. An acquire can spend at most `ready_timeout` waiting for its
instance, not the sum of every row.

| setting | default | what it bounds | source |
|---|---|---|---|
| `provider.ready_timeout` | 120 s | one acquire's wait for its pod or claim to answer; on timeout the object is deleted and the acquire fails | `internal/config/config.go:44`, `:493-495`; `internal/backend/kubernetes.go:769-773`, `:1052-1056` |
| `lease.ttl` | 360 s | idle time before a lease is reclaimed | `internal/config/config.go:39`, `:456-458` |
| `lease.grace` | 60 s | extra window after disconnect; an explicit `grace: 0s` is kept as 0 | `internal/config/config.go:40`, `:459-461` |
| `lease.pool_size` | 2 | warm instances held per pool-enabled backend (`0` = none) | `internal/config/config.go:41`, `:481-484` |
| `command.timeout` | 120 s | one run of a `command` provisioner | `internal/config/config.go:43`, `:496-498` |
| reaper interval | 30 s | how often expired leases are collected, so an idle lease can outlive `ttl + grace` by up to one tick | `cmd/byre/main.go:182` |
| pool warmer interval | 15 s | how often a short pool is refilled without a checkout | `cmd/byre/main.go:185`, `internal/lease/pool.go:83` |
| dial and SSH handshake to an instance | 15 s | each of the two, per dial attempt | `internal/sshfront/server.go:522-524` |
| SSH banner probe | 2 s | dial timeout and banner read inside `probeAddr` | `internal/backend/kubernetes.go:1114-1118` |

With the defaults an idle lease is reclaimed after `ttl` + `grace` = 420 s, plus up to one 30 s reaper
tick; [Operations](operations.md#tunables) keeps the tunables table this one is derived from.

## Symptoms and what to do {#symptoms}

| what you see | what happened | what to do |
|---|---|---|
| `no capacity` in the gateway log | a fixed-capacity backend had nothing left to hand out: `endpoints` when every host is leased (`internal/backend/static.go:87`), or any driver returning `ErrNoCapacity` (`internal/backend/backend.go:179-180`). The connection is closed; `byre-cli` exits 125. | add hosts to the list, or move to `claims`/`workloads` where acquire can create on demand; or wait for a lease to idle out (`ttl` + `grace`). |
| `Connection to … closed by remote host` (rc 255) | the gateway accepted the key, then closed the connection: acquire failed (any cause above or below), or the dial failed (`cannot reach instance`). This is also what the race with a drained warm pool looks like. | read the gateway log line just before it — `no instance for identity` carries the acquire error, `cannot reach instance` means the instance did not answer. If a pool was just drained, retry a second later. |
| connections hang for `ready_timeout`, then close | the backend could not produce a ready instance in time; the claim or pod created for the attempt is deleted (`internal/backend/kubernetes.go:769-773`, `:1052-1056`) and the next attempt starts over. | `kubectl get pods,sandboxclaims -n <ns>`: `ImagePullBackOff`, a missing template or a quota shows here. A 403 from the identity patch is in the gateway log. A cold image can need more than 120 s — raise `provider.ready_timeout` (the starter kit uses 180s). |
| `rate: Wait(n=1) would exceed context deadline` | the client-go limiter (5 QPS / burst 10) had no token left before the poll's context deadline; in the log it wraps `wait for pod <name>:` or `wait for <resource> <name> (endpoint field …):`. | this is the gateway's own API budget, not a slow image. Fewer simultaneous cold provisions, or warm capacity that covers the concurrency so acquires start from the pool instead of creating and polling. |

The failure table in [Backends](backends.md#failure-behaviour-by-shape) covers the per-shape cases,
and [Troubleshooting](troubleshooting.md) the client-side ones; neither repeats this table's numbers.

## If you need queueing {#queueing}

byre will not grow a queue. [byre exec](../byre-exec.md) gives the reason for the client: a queue
raises "how long is my job waiting", priority and cancellation, which is a job scheduler rather than a
lease. Put retries, back-pressure and priority in the program that opens the connections, or size
the warm pool so that, in practice, nobody has to wait.
