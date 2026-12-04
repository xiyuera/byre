# ADR-0016 — A Lease elects one writer; followers forward the connection

- Status: accepted
- Date: 2026-11-29
- Supersedes: ADR-0010 (which recorded "not yet, and here is the gate" — the gate is now met)

## Context

ADR-0010 established that two replicas without coordination are worse than one: both adopt the same object
for the same identity, both believe they hold it, and both hand the same instance to a client. Each
process's own log stays consistent, so the failure is invisible from the inside and only shows up as two
clients writing into one filesystem.

It named two acceptable mechanisms and left `replicas: 2` gated on either:

- **leader election** — only the leader creates, binds and releases; followers proxy or stand by;
- **CAS retry** — `annotate()` writes with a `resourceVersion` precondition, the acquire path retries, and
  the lease table becomes a cache of a decision the API server arbitrated.

Two things have changed since. The lease table is in etcd (`lease.store: crd`, ADR-0013) and, as of v0.6.0,
adoption actually writes those rows — before that fix the table was rebuilt from annotations on every
restart and `kubectl get byreleases` was empty, so the store could not have arbitrated anything. And the
host-kept `Store.Watch` gap (ADR-0015) means the store is a durable record rather than a live channel, which
makes it a good fit for *what is bound* and a poor fit for *who is doing it*.

## Decision

### 1. Leader election over a Lease object, not CAS

`coordination.k8s.io/v1` `Lease`, via the client-go election library, in the namespace `lease.namespace`
unless `ha.namespace` says otherwise.

CAS was rejected for three reasons. It needs a GET before every bind, which `annotate()` currently does not
do. It turns a silent double-claim into a conflict that one caller must then handle — a worse failure to
debug than "the follower forwarded". And it does not answer the question a second replica actually has:
*which process should this connection go to*. Election answers both.

The election timings are the control plane's own (15s/10s/2s). They are deliberately not tighter: the cost
of a false failover is two leaders for one renewal window, and ADR-0010 is about how quiet that is. The cost
of a slow failover is a few seconds of refused connections, which a client retries through.

### 2. The follower forwards the raw TCP stream, before the SSH handshake

The front end asks one question per accepted connection: serve it, or forward it. A follower dials the
leader and splices bytes. It never parses SSH, never resolves an identity, never touches the lease table.

This is what makes a follower disposable. It holds no lease, keeps no per-connection state beyond the copy
loop, and therefore has nothing to leak or recover when it dies. Forwarding at the SSH layer would require
terminating the handshake here, which means knowing the identity, which means consulting the lease table —
the thing a follower must not do.

When no leader has published an address yet the follower **refuses** the connection rather than serving it.
Serving would make it a second writer, and a refusal is a client retry, not a data hazard.

### 3. The leader's address travels in `holderIdentity`

`holderIdentity` is `"<pod>|<ip>:<port>"`. The election library treats it as an opaque string, and the
follower parses the address out of the same object it already reads to learn who leads. A value with no
`|` is a replica built before this feature: it may hold the lease, and this process says so in a warning
instead of dialling something arbitrary.

The alternative — a headless Service with per-pod DNS — was rejected because it adds an object whose
records must stay in sync with pod readiness, to carry one string that the leader already has.

### 4. The host key becomes shared infrastructure

Every replica must present the same host key, or clients with strict `known_hosts` fail on roughly half
their connections. The Single-replica deployment mounts a `ReadWriteOnce` PVC, which cannot be mounted by
two pods; multi-replica installs must put the key in a Secret (`deploy/hostkey-secret.example.yaml`).

This is a deployment requirement, not a code change: `host_key` still names a path.

### 5. Losing the lease does not stop the process

`OnStoppedLeading` flips this replica from leader to follower. It does not exit, and sessions already open
on it keep working: those sessions are on instances it still holds leases for, and killing them to enforce
a role change would drop a client for a reason invisible to that client.

New connections simply start being forwarded to whoever won. Exiting would be *more* disruptive for a
transient renewal failure, which is the common case.

`ReleaseOnCancel` stays false for the same reason: a graceful shutdown should drain its sessions, not hand
the election away while it does.

## Consequences

- `replicas: 2` is supported. `ha.enabled` is off by default, so a single replica is byte-for-byte the
  behaviour it had before.
- A follower is ready when it knows where the leader is, and not ready when it does not. A `Ready` pod that
  would refuse every connection is worse than an unready one, because the Service would keep routing to it.
- `/metrics` gains `byre_leader_is_leader`, `byre_leader_elected_total`, `byre_leader_lost_total` and
  `byre_leader_address_info`. An `elected_total` that climbs on both pods is the signature of a flapping
  lease, which is the thing this design most needs to make visible.
- During a leader change there is a window (up to one lease duration) where the old leader's `Ready`
  conditions have not yet been re-evaluated and the new leader has not published itself. Clients see
  refusals for that window; the window is bounded by `lease_duration`.
- The `Store.Watch` gap is unchanged: deleting a `ByreLease` out of band still does not release a lease
  until the sweep runs. That is a durable-record question, not an election one.
- Rolling a Deployment replaces the leader and the follower, in that order or the reverse; with
  `minAvailable: 1` in `deploy/pdb.yaml` a voluntary disruption cannot take both.

## Alternatives rejected

| alternative | why not |
|---|---|
| CAS with `resourceVersion` on the instance annotation | costs a GET per bind, converts a silent bug into a caller-visible conflict, and does not tell a replica where to send a connection |
| shard identities across replicas by fingerprint hash | a fingerprint is only known after authentication, so the front end would need a shared map — the thing being avoided (also rejected in ADR-0010) |
| a headless Service with per-pod DNS instead of an address in the Lease | one more object to keep consistent, to carry one string the leader already holds |
| have the follower serve as a read-only proxy that resolves identities itself | it would have to consult the lease table, which is exactly the state a follower must not own |
| exit on lost lease | a transient renewal blip would drop live sessions for a role change the client cannot see |

## See also

- `docs-internal/adr/0010-multi-replica-preconditions.md` — the gate this satisfies
- `docs-internal/adr/0013-lease-state-in-a-crd.done.md` — where the binding table lives
- `docs-internal/adr/0015-a-claim-is-a-stable-handle.md` — the address-refresh fix that made the store trustworthy
- `deploy/hostkey-secret.example.yaml`, `deploy/pdb.yaml`, `deploy/rbac.yaml`
