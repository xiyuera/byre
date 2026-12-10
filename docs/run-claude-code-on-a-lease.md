---
title: "Claude Code or Codex over SSH: one host entry, one leased instance"
description: "Claude Code Desktop and Codex reach a remote host over SSH. byre is the other end, and one key gets the same instance back on every reconnect."
---

# Give Claude Code or Codex an SSH target that stays put

You run Claude Code or Codex on your laptop and want it to work on a machine that is not your laptop: a
build box with the toolchain, a container with the dependency, a VM with the GPU.

Both clients already get there the same way, over SSH, through a host name they read from
`~/.ssh/config`. What they assume is that the machine at the other end is the same machine on the next
connection. A gateway that allocates per connection does not break the *first* connection; it breaks the
second one, quietly.

byre is the host at the other end. The client's public key is the lease, so one key keeps one instance
until the lease expires, and neither client needs to know that anything unusual is happening.

## Why plain SSH to one box is not enough

A session in either client is not one connection. It is a command, then another, then a file written
back, and the shell that wrote it is expected to still be there.

Under a gateway that hands out an instance per connection, the four commands of a build all exit 0 and
still span three machines: the upload lands on A, the build on B reports "no makefile found", and the
copy back asks C for a path that never existed there. Every exit code is correct about the machine that
produced it, and none of them is about your task. That failure is worked through command by command in
[Agent SSH: each command ran on a different machine](agent-ssh-build-failed.md); the design argument is
in [Why not a plain jump host](why-not-a-jump-host.md).

The short version: a client cannot carry an instance identity across connections, because SSH carries
nothing between them except the key it just authenticated. So the gateway has to key on the key.

## Claude Code: one SSH environment

Claude Code Desktop runs a session on a remote machine when you give it an SSH environment. The form
takes a host, a port and, optionally, a key path; a host that is a name in `~/.ssh/config` is enough,
and then the port and the key come from that file.

Add the gateway to `~/.ssh/config`:

```
Host byre
  HostName gateway.example.com
  Port 2222
  User agent
  IdentityFile ~/.ssh/id_ed25519_byre
  IdentitiesOnly yes
  ServerAliveInterval 30
```

Then, in Desktop, open the environment selector, choose SSH, and fill in:

| field | value |
|---|---|
| SSH host | `byre` |
| SSH port | empty (read from `~/.ssh/config`) |
| SSH key | empty (read from `~/.ssh/config`) |

Desktop logs in at least twice per connect or reconnect, and each login is another session on that
connection. Under byre that second session lands on the same instance, because the instance is chosen by
the key rather than by the connection. The remote machine needs an SSH server with the SFTP subsystem,
`MaxSessions` above 1, an install folder (`~/.claude/remote`) that is not mounted `noexec`, and network
access; Desktop installs Claude Code on the remote side the first time it connects.

Those requirements and the exact field labels are in the SSH sessions section of the
[Desktop application reference](https://code.claude.com/docs/en/desktop). Two of them are worth
checking before you file a bug against the gateway, because they belong to the instance's sshd rather
than to the lease: `sftp` has to connect to the same host and port on its own — the reference gives the
one-line test — and a server whose `sshd_config` sets `MaxSessions 1` needs a Desktop build new enough
to work with it.

## Codex: the same host entry, read by the app

Codex reads concrete host aliases from `~/.ssh/config` and resolves them with OpenSSH. The host entry
above is the whole client-side configuration; a pattern-only host is ignored, so `byre` has to be a
literal alias.

Three things have to be true before the app can use it:

1. `ssh byre` works from the machine running the app.
2. `codex` is installed and signed in **on the remote machine**, on the PATH of that user's login shell.
   The app starts the remote Codex app server over SSH, using that login shell.
3. In the app, Settings, Connections, SSH: add `byre`, then pick a project folder on that host.

The [Codex remote connections reference](https://developers.openai.com/codex/remote-connections) covers
the host setup and the security boundary; it does not document a CLI-side flag for pointing a local
`codex` at a remote app server, so none is given here.

MCP servers are configured on whichever machine runs the client, so they follow the same rule: on the
remote side they come from the remote host's configuration. byre takes no position on that layer, and
the [integrations overview](integrations/README.md) lists what a client-specific note has to contain
before it is published here.

## The gateway side

An identity is a fingerprint of the client key that the config file lists, and the lease hangs off it.
Two entries and a lease block are the whole configuration:

```yaml
lease:
  ttl: 360s        # must exceed the idle gap between two connections; 360s covers the 300s reference client
  grace: 60s       # absorbs a ControlPersist expiry or a short reconnect
  pool_size: 2

identities:
  - fingerprint: "SHA256:<base64 of the client key's sha256>"
    backend: claims
    aliases: ["laptop"]
```

Print the fingerprint with `ssh-keygen -lf ~/.ssh/id_ed25519_byre.pub -E sha256`. The `SHA256:` prefix
is optional; the gateway normalises it, because two spellings of one key must not become two identities.

The `ttl` is the number that decides whether any of this works. A lease is renewed by connections, so
its lifetime has to be longer than the longest gap the client leaves between two of them. The reference
client in [Agent runtime](integrations/agent-runtime.md) was measured at a 300 s idle timeout, and that
is where 360 s comes from; the note also explains why `grace` exists. Claude Code and Codex are not that
client, so measure your own gap: if you read a diff for ten minutes between two commands, `ttl` has to
be longer than ten minutes. When it is shorter, the lease expires in the gap, the next connection gets a
new instance with an empty home, and the client goes looking for files it wrote to a machine that is
gone. [Limits](limits.md#empty-home) describes that failure as it was measured.

## Two connections, one hostname

Measured on a deployed gateway, recorded as AC1 in the acceptance notes: connect, read `hostname`, wait
320 s with no connection, connect again.

```
$ ssh -p 2222 -i <client-key> root@byre.<gateway-ns>.svc.cluster.local hostname
byre-9ac151bc
# ... 320 s with no connection open ...
$ ssh -p 2222 -i <client-key> root@byre.<gateway-ns>.svc.cluster.local hostname
byre-9ac151bc
```

The same instance, after a gap longer than the client's idle timeout and shorter than `ttl`. Three
properties the two clients depend on are asserted in the repository and pass on this tree:
`TestSecondConnectionReusesInstance` (three connections, one instance), `TestSubsystemPassThrough` (an
`sftp` subsystem request is forwarded, not just `exec`) and `TestLocalForwardReachesTarget` (the `-L`
channel used by the CLI shape above).

## When you do not need this

If the work fits in one connection, or every command is idempotent and carries no local state, landing
on any instance is correct and a lease costs you capacity for no benefit. [Limits](limits.md) lists the
rest of what byre deliberately does not do.
