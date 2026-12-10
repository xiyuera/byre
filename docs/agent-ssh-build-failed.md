---
title: "Agent SSH: build failed, then `no such file` — every command ran on a different machine"
description: "Four SSH commands upload, build and copy back. The build fails and scp reports no such file, because each connection was handed a different instance."
---

# The build failed and the artefact is missing: each SSH command ran on a different machine

An agent that syncs a tree, builds it and copies the artefact back does that with four commands, not one.
Against a gateway that allocates an instance per *connection*, those four commands are four unrelated
visits to a pool, and the failure surfaces at whichever step happens to need a file the previous step
left on another machine.

This page starts from the error, not from the architecture. It is written for the case where the build
you expected to work reported a failure you cannot reproduce.

## The four commands and what each one actually reported

```sh
tar -cz . | ssh agent@sandbox-gw 'mkdir -p /work && tar -xz -C /work'   # upload the tree
ssh agent@sandbox-gw 'cd /work && make -j4'                             # build it
ssh agent@sandbox-gw 'ls /work/out/'                                    # check the artefact
scp -P 2222 agent@sandbox-gw:/work/out/bin ./bin                        # copy it back
```

One measured run against a per-connection allocator:

| command | lands on | exit code | what that code describes |
|---|---|---|---|
| upload | instance A | 0 | a tree was unpacked into `/work` on A |
| build | instance B | 2, `No targets specified and no makefile found` | `/work` on B is empty |
| `ls` | instance A | 2, `No such file or directory` | A has the tree, and no `out/` |
| `scp` | instance C | 1, `No such file or directory` | C has neither |

Every code is correct about the machine that produced it. None of them is about your task. The last one is
the only line you see, and it is not saying "the build failed" — it is saying "that path does not exist on
the machine you are talking to now". `scp` opens its own SSH connection; nothing was carried over from the
build.

The usual next move makes it worse: the build "fails", so you re-run it, the retry lands on instance A, A
has the tree, the build succeeds, and the copy works. The task is flaky, not broken, and the second
success confirms the wrong theory. This is the shape a per-connection allocator gives you: a build that
passes about one time in three.

## Why the exit codes cannot tell you where you are

Each connection is authenticated and then handed to whatever instance is free. Nothing in the SSH
protocol carries the previous connection's instance, so a gateway that keys on the connection is not
buggy — it is doing what it was asked, and the client is the one that believes four commands share a
filesystem.

Three details make this expensive to diagnose.

### `make` in the wrong directory

`make` does not detect that it is in the wrong place. Measured on GNU Make 4.4.1:

| what is in `/work` on that instance | what `make -j4` prints | exit code |
|---|---|---|
| nothing | `make: *** No targets specified and no makefile found.  Stop.` | 2 |
| an empty `Makefile` | `make: *** No targets.  Stop.` | 2 |
| a Makefile cut short after its first target line | `make: Nothing to be done for 'all'.` | 0 |

The first row is what a clean instance reports. It reads like "the upload did not work" and points at the
wrong thing: the upload worked, on A. The third row is the one that produces a false success — a `tar`
stream that died mid-way leaves a truncated Makefile, the default target has no recipe, and `make` exits 0
with a single line of output that no build log warns about.

### The upload line lies even on one machine

```sh
tar -cz . | ssh agent@sandbox-gw 'mkdir -p /work && tar -xz -C /work'
```

The exit status of a pipeline is the status of its last command, which here is `ssh`. If `tar` cannot read
a file — a socket, a file being written, a permission — the local side fails and the line still returns 0.
Measured: `false | true` returns 0, and 1 under `set -o pipefail`. The tree that arrives is missing the
files `tar` skipped, so the build on the far side sees an incomplete tree and reports a compile error that
has nothing to do with the source.

### `ls` succeeding is the misleading case

`ls /work/out/` exiting 0 means one instance has that directory. It does not mean the build produced it,
and it says nothing about where `scp` will land. A check step that passes is weaker evidence than an error
that fails.

## Confirm it before changing anything

Three connections, same identity, same gateway:

```sh
for i in 1 2 3; do
  ssh -p 2222 agent@sandbox-gw 'printf "%s " "$(hostname)"; cat /etc/machine-id'
done
```

Three different `hostname` values mean the gateway is allocating per connection, and the four commands
above are running on three machines. Three identical values mean this page is not your bug; look at the
build itself.

Two ways this test lies:

- `ControlMaster` in `~/.ssh/config` merges the three connections into one, and a merged connection is one
  instance. Run the loop with `-o ControlMaster=no -o ControlPath=none`.
- A gateway that keys on identity also returns one hostname, so the test alone does not prove the
  allocator is per connection — but a lease that expires between commands produces the same symptom from
  the other direction, and `cat /etc/machine-id` distinguishes "same name, new machine" from "same
  machine".

## Three repairs, and what each one costs

Each keeps the gateway as it is and moves the bookkeeping to the client.

### Put the instance handle in every command

Ask for an instance once, then thread its address through every following command:

```sh
GW=agent@sandbox-gw
ID=$(ssh $GW 'cat ~/.instance-id')          # or an API call, depending on the gateway
ssh -p "$(ssh $GW "port-for $ID")" -i key "$ID@..." 'cd /work && make -j4'
scp -P "$(ssh $GW "port-for $ID")" ...
```

What it costs: every tool has to learn the handle. `scp -P` and `ssh -p` are separate flags on separate
programs, `rsync -e`, `git` over SSH, `docker context`, an IDE's remote settings and every SDK that
implements SSH itself each need the same value, and the one you forget falls back to the gateway and
succeeds on the wrong machine. The handle also has a lifetime the client now owns: an ID that expired
between two commands is either a connection error or, worse, a new instance with the same name and an
empty `/work`. And an ID that another client can guess or reuse is read access to someone else's tree,
which turns a convenience into an authorization problem.

### Keep one connection open

`tmux` on the far side:

```sh
ssh -t agent@sandbox-gw 'tmux new -A -s work'
ssh agent@sandbox-gw 'tmux send-keys -t work "cd /work && make -j4" Enter'
```

`ControlMaster` / `ControlPersist` on the near side does the same thing through connection reuse.

What it costs: only commands that go through the session are pinned. `scp`, `rsync`, `git push` and any
SDK that opens its own socket do not use `tmux`, and `ControlPersist` only merges the clients that read
`~/.ssh/config` — the reference `scp` does, a Go or Python SSH client does not. The session also holds the
instance for as long as it lives, which after an agent crash is until a human notices: a tmux session left
behind is a machine removed from the pool. Two parallel tool calls from one agent are serialized inside
one session, or they open two sessions and the problem returns. And correctness now depends on a client
configuration, so every client that has not been configured is silently wrong.

### Key the allocation on the identity

The gateway can do the bookkeeping instead, if it allocates on something that outlives a connection —
after authentication, the only such thing SSH carries is the public key the client proved it holds.
That is what byre does: the key is the lease, and the four commands above work unchanged.

```
$ ssh agent@sandbox-gw 'hostname'
byre-a4f2c1
```

What it costs: an instance stays held for `ttl + grace` even when the client vanished mid-task, so a
crashed agent keeps a machine out of the pool until the clock runs out. [Limits](limits.md) lists the rest
of what the gateway does not do, including the case where the lease expires between two commands and the
client does not notice.

## When none of this applies

If the task is one connection, or every command is idempotent and carries no local state, landing on any
instance is correct and a per-connection allocator is cheaper than a lease.
[Why not a plain jump host](why-not-a-jump-host.md) makes that argument in full, and lists the four
repairs that look obvious and fail for different reasons.
