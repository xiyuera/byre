---
name: byre
description: Use when installing, trying, deploying or monitoring byre, an SSH lease gateway for agent sandboxes.
---

# byre: install, try, deploy and monitor

byre is an open-source SSH gateway that leases sandbox instances by client public-key identity. One
public key equals one identity; one identity holds one leased instance until it goes idle past `ttl`
+ `grace`. Reconnects inside `grace` land on the same instance, so an agent's sync, build, copy and
port-forward connections all see one machine.

Public sources (use only these unless the user explicitly points you elsewhere):

- Repository: `https://github.com/xiyuera/byre`
- Documentation and agent index: `https://byre.xiyuera.site/` and
  `https://byre.xiyuera.site/llms.txt`
- Latest release metadata: `https://api.github.com/repos/xiyuera/byre/releases/latest`
- Container images: `ghcr.io/xiyuera/byre` (gateway) and `ghcr.io/xiyuera/byre-sandbox` (sandbox
  base)

## 1. Choose the mode with the user (at most two rounds of questions)

Do a read-only inventory first, then ask one combined round of at most two short questions with
recommended defaults. Never ask about things the user already told you.

Inventory (read-only):
- `uname -s -m`, `docker info` (daemon reachable, runtime kind), `ssh`, `ssh-keygen`, `curl`,
  `sha256sum`, free disk (`df -h`), listening TCP ports (`ss -ltn`), especially `2222`.
- Existing backends you may already be able to reach, **names only**: docker contexts, kubectl
  context names (never `cat` kubeconfig), SSH `Host` alias names and hostnames in `~/.ssh/config`.

Match intent to a backend shape:
- Try byre locally -> **Local Docker quickstart** (`examples/quickstart`, provision `endpoints` with
  one pre-created sandbox container).
- Any Linux box with `sshd` you can already SSH to -> `provision: endpoints` (byre creates nothing;
  it only hands out existing machines).
- Per-identity containers on Docker -> the Docker starter (`examples/docker-sandbox`,
  `workloads`/`command` style backends).
- Per-identity pods/VMs on Kubernetes -> `claims` or `workloads` via the Helm chart (`charts/byre`),
  with a `ByreLease` CRD lease store (`lease.store: crd` in the chart) and optional `ha.enabled:
  true`.

Confirm one safety point in the same round: nothing personal (private keys, API keys, home
directories) is mounted or forwarded into sandboxes unless the user explicitly names it.

## 2. Local Docker quickstart (fastest verified path)

Run in a fresh directory you create (never over an existing project tree):

```sh
git clone --depth 1 https://github.com/xiyuera/byre.git
cd byre/examples/quickstart
./run.sh up
```

Facts that save debugging time:
- `./run.sh` with no argument is the same as `up`. Subcommands: `up`, `status` (also `ps`), `ssh`,
  `down` (also `stop`), `clean` (also `rm`).
- `up` creates `.work/` (generated client key, pool key, rendered `config.yaml`), builds a small
  sandbox image, pulls the gateway image, starts two containers on a dedicated docker network, and
  publishes gateway SSH on host port `2222`. A host port `2222` conflict is fatal to `docker run`:
  check `ss -ltn` first.
- Gateway HTTP `:8099` is not published to host localhost by quickstart; inspect it with `./run.sh
  status` or from inside the container network (`docker exec` / container IP).
- Connect twice and verify the lease (do not write to the user's `~/.ssh/known_hosts`):

```sh
KEY="$(pwd)/.work/client/byre_client"   # confirm exact -i path from run.sh's connect hint
ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$(pwd)/.work/known_hosts" \
    -o IdentitiesOnly=yes -p 2222 -i "$KEY" sandbox@127.0.0.1 hostname
ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$(pwd)/.work/known_hosts" \
    -o IdentitiesOnly=yes -p 2222 -i "$KEY" sandbox@127.0.0.1 hostname
```

Both hostnames must match while `ttl` (120s) + `grace` (30s) has not elapsed. A client key whose
SHA256 fingerprint is not listed under `identities:` in the rendered config is refused during SSH
authentication.

## 3. byre-cli (optional convenience client)

Download the right asset from the GitHub `latest` release API (`browser_download_url`) for your OS
and CPU arch, plus `SHA256SUMS`. Use `curl -fLO` so the local filename matches the checksum file,
then verify:

```sh
grep " $(basename "$BIN")$" SHA256SUMS | sha256sum -c -
chmod +x "$BIN"
```

Prefer explicit flags over writing `~/.config/byre/config.toml` (precedence is flags > env
`BYRE_GATEWAY`, `BYRE_PORT`, `BYRE_KEY`, `BYRE_USER` > config file):

```sh
byre-cli exec --insecure -g 127.0.0.1 -p 2222 -i "$KEY" -u sandbox -- hostname
byre-cli exec --insecure -g 127.0.0.1 -p 2222 -i "$KEY" -u sandbox -- sh -c "'exit 3'"
```

- `--insecure` only for throwaway local gateways: without it, `byre-cli` records the host key in
  `~/.ssh/known_hosts` (accept-new) and refuses a rebuilt gateway whose key changed. For real
  deployments, keep checking — if a host was legitimately reinstalled, remove the single stale entry
  instead.
- `byre-cli` joins remote arguments with single spaces before handing them to SSH. Always wrap a
  compound command in inner single quotes as a single argument, as shown above. Exit code is the
  remote command's own status; `255` means the transport itself failed.

## 4. Non-negotiable privacy and footprint rules

- Never print, copy or forward private keys, cloud credentials, kubeconfig contents or token
  environment variables (`*_API_KEY`, `*_TOKEN`, passwords) into sandboxes or byre containers.
- Never mount the user's home or personal folders unless the user explicitly names the folder.
- Never edit global SSH config, shell rc files, docker daemon settings, firewall rules or system
  packages.
- Never create public tunnels, reverse proxies or wide port-forwards exposing the gateway to the
  internet. On a cloud VM, warn the user that quickstart publishes `2222` on all interfaces
  (allowlisted public keys only, but still a public listener).

## 5. Cleanup

Unless the user asked to keep the demo running, finish with `cd examples/quickstart && ./run.sh
down` (or `./run.sh clean` to also delete `.work` and the built and pulled sandbox images; the
gateway image `ghcr.io/xiyuera/byre:latest` is kept for next time unless removed). Verify with
`docker ps` that no demo containers remain, and give the user the exact up/down commands.

## 6. Monitoring and troubleshooting a running deployment

When working on an already-deployed byre (a Helm release, a docker deployment or a bare process)
rather than the throwaway quickstart, read [references/monitoring.md](references/monitoring.md).
