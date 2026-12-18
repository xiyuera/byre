---
title: "Quick start: install byre and hold one lease across a reconnect"
description: Install byre as one binary or a container, point it at localhost:22, and watch a lease survive a reconnect. The smallest working gateway, in about five minutes.
---

# Quick start

Two ways in. The first needs nothing but Docker; the second needs nothing but a machine you can already
`ssh` to.

## Before the first run: the sandbox image is already built

A first run used to spend most of its minutes inside `apk add openssh-server` and `ssh-keygen -A`, in a
`docker build` on your own machine. That step needs a base-image registry it can reach, which is the
most likely place for a first run to stop, and none of it is about byre.

The image is built once by CI and published, so you can watch it come up without cloning anything:

```sh
docker run --rm -p 2222:22 ghcr.io/xiyuera/byre-sandbox:latest
```

It prints an sshd banner and then refuses every connection. That is the image working: it carries no key
of yours, so nobody logs in until the quickstart adds your pool key. Releases publish it from
`.github/workflows/quickstart-image.yml`, which also runs on `workflow_dispatch` when you want the base
fresher than the last tag.

What that takes off a first run, and what it cannot take off:

| a first run has to | before | now |
|---|---|---|
| clone the repository | clone | still clone: `run.sh` and the config template live in the repo |
| pull alpine, `apk add openssh-server`, `ssh-keygen -A` | on your machine, minutes, needs a reachable registry | one `docker pull` |
| generate the pool key and your client key | on your machine | unchanged, and it has to stay there |
| put the pool key into the sandbox `authorized_keys` | at the end of that build | one `COPY` layer, seconds |
| render the config, start the gateway and the sandbox | two containers | unchanged: still two |

Two facts fix that shape. A sandbox may only accept the pool key, and the pool key is generated on your
machine on the first run; an image that already contained it would ship the private half to everybody.
And the demo is two containers — a gateway that holds the lease and a sandbox that is leased — so there
is no single process that one image could hold.

If the pull fails, `run.sh` falls back to the build it always did: offline, a mirror without the tag, or
a tag nobody published yet all behave the way they used to, so a first run cannot get worse than before.

## Thirty seconds, with Docker

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

The script generates a client key and a pool key, renders a config, pulls the prebuilt sandbox base and
copies your pool key into it, starts the gateway and the sandbox as two containers, and prints the one
`ssh` command you need. Then:

```sh
# run the printed command twice
ssh -o StrictHostKeyChecking=no -p 2222 -i .work/client/byre_client sandbox@127.0.0.1 hostname
ssh -o StrictHostKeyChecking=no -p 2222 -i .work/client/byre_client sandbox@127.0.0.1 hostname
```

Both print the same hostname. That is the product. Wait out the 120-second ttl and the instance is
released — connect again and you get a different one, which is the lease ending rather than a bug.

What that directory contains and how to move from it to a real deployment is in
[`examples/quickstart/README.md`](../examples/quickstart.md).

## Five minutes, without Docker

The simplest backend is `provision: endpoints`: nothing is created, the gateway only decides who gets
which host. For this you need one Linux box with `sshd` — it can be the machine you are sitting at.

**1. Build.**

```sh
go build -o byre ./cmd/byre
./byre -version          # dev (none, unknown)
```

**2. Write a config.**

```yaml
listen: ":2222"
host_key: /var/lib/byre/hostkey/id_ed25519

lease:
  ttl: 360s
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

Replace the user, the hostnames and the key path. Leave everything else alone for now.

The fingerprint is **the client's**, not the gateway's, and `host_key` is the gateway's own key — the one
clients pin. Point `host_key` at durable storage: it is created on first start if absent, and leaving the
field empty gives an ephemeral key that changes on every restart (which breaks pinning).

```sh
ssh-keygen -lf ~/.ssh/id_ed25519.pub -E sha256
# 256 SHA256:ihSSTfidE8FBRGaLem2sknNk2tDW5LM67WReyPggABU you@laptop (ED25519)
```

**3. Validate before starting.** A bad config is worth catching before it is a failed connection:

```sh
./byre -check-config -config ./config.yaml
```

**4. Run, then connect twice.**

```sh
./byre -config ./config.yaml &
ssh -p 2222 -i ~/.ssh/id_ed25519 you@127.0.0.1 hostname
ssh -p 2222 -i ~/.ssh/id_ed25519 you@127.0.0.1 hostname
```

Same hostname twice. With `provision: endpoints` the assignment is stable only while the process lives —
see [Limits](../limits.md).

## Where to go next

| you want | page |
|---|---|
| The four provisioning shapes, and which to pick | [Choose a backend](backends.md) |
| Sandboxes created on demand in a cluster | [Kubernetes](kubernetes.md) |
| How identity, lease, pool and readiness actually fit together | [Architecture](../handbook/architecture.md) |
| It is running and does not work | [Troubleshooting](../handbook/troubleshooting.md) |
| Driving it from Claude Code or Codex | [Run Claude Code or Codex on a lease](../run-claude-code-on-a-lease.md) |
| One command per lease, from a script | [byre exec](../byre-exec.md) |
| Load: no queue, no retry, pool sizing | [Concurrency](../handbook/concurrency.md) |
| The build failed and the artefact is missing | [Agent SSH: build failed](../agent-ssh-build-failed.md) |
