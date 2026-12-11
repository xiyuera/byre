---
title: "byre exec: run one command in a lease, with exit codes that mean something"
description: "byre-cli wraps ssh. One connection, one lease, one command; exit codes forwarded, and 255 means the command failed rather than the transport."
---

# One command, one lease, one exit code you can trust

`byre-cli` is a small client for a byre gateway. It opens one SSH connection, is handed a lease, runs the
command you name on the leased instance, streams its output back, and exits with the command's own status.

```sh
byre-cli exec -- uname -a
```

That is the whole interface. There is no queue, no concurrency limit, no retry, no ttl negotiation and no
background mode — if you are looking for those, this is the wrong page and deliberately so.

## Why not just ssh

A bare `ssh` works, and the rest of this site shows it:

```sh
ssh -o StrictHostKeyChecking=no -o IdentitiesOnly=yes -p 2222 -i key sandbox@gateway hostname
```

Three things have to be understood before the first command runs: the port, the key, and the user name.
`byre-cli` keeps one place for those instead of one line, which matters when the same invocation is
pasted into a CI job, a Makefile and a colleague's terminal.

The larger difference is exit codes. OpenSSH reports its own failures as 255, and the remote command's
status travels through the same channel, so this:

```sh
ssh -p 2222 -i key sandbox@gateway -- make
```

cannot say whether `make` exited 255 or the connection failed. A build script that branches on 255 is
guessing. `byre-cli` separates the two, because it reads the exit status from the SSH protocol itself
rather than from the ssh process's own exit code.

## Exit codes

| exit | meaning |
|---|---|
| 0–255 | the command's own status, forwarded unchanged. `255` here is a command that exited 255. |
| 125 | byre-cli could not run the command: unreadable or passphrase-protected key, DNS/dial/handshake/authentication failure, session refused, or the connection closed before a status arrived. |
| 2 | bad usage: unknown flag, no command, or an unusable config file (including "no gateway configured"). |

125 sits where the shell convention for "the wrapper itself failed" is, and is documented here rather than
invented per release. It is not 126/127 — those mean "found but not executable" and "not found", which a
shell uses for the command; forwarding a command that exits 127 must still produce 127.

## Output, stdin and quoting

stdout and stderr are the command's own, byte for byte, in separate streams. stdin is forwarded too, so a
pipe works:

```sh
cat payload.tar.gz | byre-cli exec -- sha256sum
```

No pty is requested, the same as `ssh -T`. Programs do not colourise, page, or echo input, which is what a
build log wants. An interactive session is a different job — use ssh for it.

Arguments are joined with single spaces and handed to the remote shell, exactly as ssh does. Quoting
therefore happens in the shell on your side and does not survive as structure:

```sh
byre-cli exec -- sh -c "'cd /work && make -j4'"   # one argument, quotes preserved inside it
```

### stderr, measured through a gateway

stderr arrives as its own stream, not folded into stdout, and the exit status arrives with it:

| command | stdout | stderr | exit |
|---|---|---|---|
| `ssh … 'echo e 1>&2'` | empty | `e` | 0 |
| `byre-cli exec -- sh -c "'echo e 1>&2'"` | empty | `e` | 0 |
| `byre-cli exec -- sh -c "'echo out; echo err 1>&2; exit 3'"` | `out` | `err` | 3 |

This is the stream that carries a compiler's errors, a test framework's failures and a traceback, so a
failing `make`, `go test` or Python script reads through the gateway exactly as it does on the instance.
Nothing has to be merged with `2>&1`.

Both streams are forwarded. A gateway built before that was true dropped the command's stderr whole, and
a failing build showed up as "non-zero exit, no output"; `ssh … 'echo e 1>&2'` tells you which gateway
you have, and `2>&1` is the workaround on that one.

## Configuration

Flags win over environment variables, which win over `~/.config/byre/config.toml`. The file holds four
values and nothing else:

```toml
gateway = "127.0.0.1"
port    = 2222
key     = "~/.ssh/byre_client"
user    = "sandbox"
```

| value | flag | environment | default |
|---|---|---|---|
| gateway | `-g`, `--gateway` | `BYRE_GATEWAY` | none — required |
| port | `-p`, `--port` | `BYRE_PORT` | 2222 |
| key | `-i`, `--key` | `BYRE_KEY` | `~/.ssh/id_ed25519` |
| user | `-u`, `--user` | `BYRE_USER` | `sandbox` |

The gateway authorises by public key and ignores the SSH user name, so the default is a formality; any
value works.

Host keys are checked. On first contact the key is recorded in `~/.ssh/known_hosts`, and a gateway whose
key later changes is refused — the same policy as `ssh -o StrictHostKeyChecking=accept-new`. For a
throwaway local instance, `--insecure` skips the check; it is not a flag to put in a script that talks to
anything you care about.

## When to use ssh instead

`byre-cli` is a wrapper, not a replacement. Use plain `ssh` when you need:

- **Connection reuse.** `ControlMaster` keeps one TCP connection for many commands. Every `exec` here is a
  fresh connection and a fresh lease, by design.
- **An interactive shell.** No pty is allocated, so `top`, `vim` and a shell prompt belong in ssh.
- **Port forwarding.** `-L` and `-R` are not implemented, and would be a second feature set.
- **Your ssh-agent, or a passphrase-protected key.** byre-cli reads one key file and cannot prompt. It
  says so instead of hanging.
- **`scp` or `rsync`.** They are their own clients; pipe through `exec` if a stream is enough.

## What it deliberately does not do

A queue would raise "how long is my job waiting", priority, and cancellation — that is a job scheduler,
not a lease. Concurrency control would duplicate what the gateway already does with leases. Retries would
mean running `make` twice on your behalf. A negotiated ttl would tie the client to a gateway version. Each
of those is a product decision that belongs in a separate program, not a flag here.
