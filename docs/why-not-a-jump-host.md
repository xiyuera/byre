---
title: "Agent sandbox SSH: why a jump host is not enough"
description: A plain jump host hands each SSH connection to a free instance; byre binds the whole session to an identity. What that changes, and what it costs.
---

# Why not a plain jump host

A jump host forwards a connection to a target. Handing out an instance per *connection* looks like the same
thing and fails in three places:

| what happens | what the client sees | what actually broke |
|---|---|---|
| connection 2 lands on instance B | every command succeeded | its uploaded tree is on A |
| the lease expires between two commands | `cd: no such file or directory` | the instance was recycled mid-task |
| two agents share a key | one sees the other's files | key distribution, not the gateway |

**The middle case is the expensive one**, because every individual command succeeds. The client's
bookkeeping describes *a* filesystem and the gateway quietly handed it three. There is no error to catch:
the failure surfaces later as a missing file in a build, or as a test that passes locally and not here.

### The same task, four connections

An agent syncing a tree, building, and pulling the artefact back is not one command. Written out, it is
this — and every line of it exits 0 against a plain jump host:

```sh
tar -cz . | ssh agent@sandbox-gw 'mkdir -p /work && tar -xz -C /work'   # upload the tree
ssh agent@sandbox-gw 'cd /work && make -j4'                             # build it
ssh agent@sandbox-gw 'ls /work/out/'                                     # check the artefact
scp -P 2222 agent@sandbox-gw:/work/out/bin ./bin                         # copy it back
```

Under a per-connection allocator those four land wherever was free at the moment:

| command | lands on | exit code | what that code is about |
|---|---|---|---|
| upload | instance A | 0 | a tree was unpacked on A |
| build | instance B | **2** — `No targets specified and no makefile found` | `/work` on B is empty |
| `ls` | instance A | 0 | A has the tree |
| `scp` | instance C | **1** — no such file | C has neither |

Every code is correct about the machine that produced it, and none of them is about your task. The build
says "no Makefile" when the Makefile is on A; `ls` succeeds because A is the machine that got the tree.

The usual next move makes it worse: the build failed, so you re-run it, the retry lands on A, A has the
tree, the build succeeds, and the copy works. The task is **flaky, not broken** — and the second success
confirms the wrong theory. That is the shape a per-connection allocator gives you: a build that passes
about one time in three.

[Agent SSH: build failed, then `no such file`](agent-ssh-build-failed.md) works through this error by
error, including the two cases where the exit codes are actively misleading (a truncated Makefile makes
`make` exit 0, and a `tar` that dies mid-stream leaves the pipeline at 0).

The same four commands under byre need no changes — the key is the identity, so all four land on the
same instance for as long as the lease holds:

```
$ ssh agent@sandbox-gw 'hostname; ls /work/out/'
byre-a4f2c1                                  # same instance every time
bin/
```

That is the whole difference. Nothing in the client changed; the gateway stopped guessing.

If you arrived here from a failed build rather than from a design question, the walkthrough in
[build failed on a different machine](agent-ssh-build-failed.md) goes the other way round: it starts at
those four commands and their exit codes, and ends at the reason they ran on three machines.


The fix is to key allocation on something that outlives a connection. After authentication SSH carries
exactly one such thing — the public key the client proved possession of. That is the identity, and the lease
hangs off it. No token to pass, no identifier to remember, no `ControlMaster` to keep alive.

## Four repairs that look obvious

Each of these seems to solve it without changing the model, and each fails for a different reason.

**Key on the source address.** An address identifies a network, not a client. Behind NAT every agent on one
laptop shares it, so two agents become one identity; a NAT may also renumber its port mapping after an idle
period, so the address that identified the client at t+0s identifies nobody at t+5min. Deciding "same
client?" from the address means guessing at a value the client's network rewrites.

**Key on the SSH session.** There is no session to key on: a session identifier is created by the connection
that carries it. The gateway terminates SSH, so the only session it can observe is the one it just created —
exactly the object destroyed on disconnect. Reconnects, `scp` and every `-L` forward are new connections with
new sessions, by protocol design.

**Destroy the instance when the connection drops.** This is coherent — the instance's lifetime is the
connection's lifetime — and it leaves the state with nowhere to live between connections, which is the whole
problem. It suits an interactive shell; it does not suit a task that is a sequence of connections.

**Require the client to hold one connection open (`ControlMaster`).** This works until `ControlPersist`
expires, which is exactly the reconnect the design has to survive. It also turns correctness into a client
configuration: any client that does not do it, or that opens a plain socket for `scp` the way the reference
client does, is silently broken.

The full argument, including what keying on the public key costs in exchange, is in
[Architecture](handbook/architecture.md#7-why-the-obvious-alternatives-do-not-work).

## When a jump host is enough

Nothing above says a jump host is always the wrong tool. Three cases where it is simply cheaper, and
where byre is overkill:

- **The task is one connection.** An interactive shell — a human, or an agent that opens one session and
  works inside it — has no cross-connection state to lose. There is nothing to key a lease on because
  there is nothing that spans connections.
- **Instances are interchangeable.** If every command is idempotent and carries no local state, landing on
  any instance is *correct*, not lucky. Many CI-style workloads are exactly this.
- **The client already tracks the instance.** If the agent has an API that says "your sandbox is X" and it
  passes X to every command, the client is doing the bookkeeping already. byre moves that bookkeeping into
  the gateway so it cannot be forgotten; if your client already cannot forget it, you gain less than the
  page above implies.

The cost is real and worth stating: byre holds an instance for `ttl + grace` even if the client vanished
mid-task, so a crashed agent keeps a machine out of the pool until the clock runs out. A jump host has no
such problem because it has no such promise. [Limits](limits.md) lists the rest.

If you keep the plain `ssh` client but want the protocol to tell "the command exited 255" apart from
"the connection failed", [byre exec](byre-exec.md) is the optional wrapper. A full runtime integration —
incremental file sync over one lease — is in [the agent-runtime example](integrations/agent-runtime.md).

