# ADR-0017 — The idle clock is durable, because a restart is not a use

- Status: accepted, 2026-12-02
- Amends: ADR-0013 (which kept `lastSeen` in memory)
- Found by: a lease that had been idle for 4.5 days was still running while the ttl was 24h

## The decision

`status.lastSeen` on a `ByreLease` is the durable half of the idle clock. A recovery starts a row's
clock from it; a sweep writes it back, at most once per identity per `defaultTouchInterval` (5
minutes). A row without a value — an object written before the field existed — starts from the
instance's own creation time, which is the only honest upper bound the process has.

## Why

ADR-0013 kept the idle clock in memory on purpose: persisting it looked like "an API write per
keystroke". That was right about the hot path and wrong about restarts. `Recover`/`adopt` initialised
`LastSeen` to `now`, so every gateway restart granted every lease a fresh ttl.

Measured on the live cluster (2026-12-02, `t_a1c85966`):

- the leader reported `byre_leases_idle 6` and `byre_oldest_idle_lease_age_seconds 2741` — 45.7
  minutes, exactly the age of the process, not the age of the leases;
- one sandbox had been running for 4.5 days against a 24h ttl, and its claim belonged to an identity
  with no session in the router's 48h log;
- two sandbox pods had no claim at all.

The reaper was running every 30 seconds. It was not broken; its only input was reset by every
rolling update, leader handover, or crash. A gateway that restarts more often than its ttl reaps
nothing, and at 24h that is every gateway with a release cadence.

## Why not the alternatives

**Recover with `now` and rely on clients reconnecting.** That is the defect, not a fix. It also means
the ttl measures "time since deploy" rather than "time since use", which is the number an operator
actually budgets.

**Recover from the instance's creation time always.** It is close, but wrong for a lease that is in
active use: after a restart it would look as old as the sandbox, so a long-lived session could be
reaped at the next sweep. It is only used when the clock was never persisted.

**Persist on every connection close / keepalive.** Correct but expensive: an API write per SSH
session at the rate agents reconnect. The sweep already runs on a fixed cadence, so it is the natural
write point; the interval bounds the loss to five minutes, far below any ttl worth configuring.

**Write an absolute `expiresAt` instead of `lastSeen`.** Equivalent information, but it bakes the
ttl into the objects: changing the ttl would leave old rows on the old value with no way to tell
whether that was intended. `lastSeen` is an observation; the ttl stays configuration.

## Cost

- One `UpdateStatus` per identity per five minutes, per live lease. Bounded by the number of
  identities, not by the number of connections.
- A crash loses at most five minutes of "last used"; the lease is reaped up to five minutes later
  than it strictly could be. Nothing is reaped early.
- The first sweep after an upgrade writes a value for every existing row, using the instance's age
  where the field was missing. That is a one-time transition, and it is what finally lets the
  pre-existing 4.5-day sandbox expire.

## When to revisit

If the write rate shows up in apiserver metrics, raise `defaultTouchInterval` — the invariant is
"much smaller than the ttl", not "five minutes". If a lease must survive arbitrarily long restarts
without any writes, the design would need a different lapse model (for example, a client heartbeat
that is itself persisted), and that is a larger decision than this one.
