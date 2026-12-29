---
title: "For your agent: install and try byre from one prompt"
description: "Copy one prompt or one skill and let your coding agent set up, prove and clean up a byre demo safely."
---

# Hand byre to your agent

You do not have to read every page on this site to try byre. Give your AI coding agent the prompt
below (or install the skill further down). It checks what your machine and your agent already have,
asks you one combined question round instead of ten small ones, installs byre from the public GitHub
repository, proves that two connections from the same key land on the same machine, and cleans up
after itself unless you ask to keep the demo running.

## What it promises your machine

The prompt is deliberately strict about boundaries:

- Read-only inspection first: CPU architecture, whether `docker info` works, free disk, whether port
  `2222` is free, and names only of existing docker/kubectl contexts or SSH host aliases.
- Public sources only: `github.com/xiyuera/byre` and its GitHub releases. Never an internal mirror or a
  URL scraped out of your files.
- Your secrets stay yours: no reading or printing private keys, cloud credentials, kubeconfig contents
  or token environment variables, and none of them are forwarded into the sandbox. Personal `known_hosts`
  and shell rc files are left untouched.
- Cleanup is part of the task: the default finish is `./run.sh down` (or `clean`), plus the exact
  start and stop commands for when you want to run it yourself.

## 1. Copy one prompt

Copy everything inside the block and paste it to your coding agent (Claude Code, Codex, Hermes, or any
other agent with a shell and the ability to talk back to you). The prompt is written in English so
different coding agents execute it the same way; it tells the agent to speak to you in your language.

```text
You are helping me try byre on my machine, starting from public open-source resources only.

What byre is: an open-source SSH lease gateway for agent sandboxes. A client's public key maps to one identity, and one identity holds one leased instance until it goes idle past ttl+grace, so several SSH connections from the same key land on the same machine. Public docs: https://byre.xiyuera.site/ (an index for agents is at https://byre.xiyuera.site/llms.txt; if that index 404s, fall back to the docs site and the GitHub repository directly). Public source and releases: https://github.com/xiyuera/byre . Use ONLY these public sources. Never use private git hosts, internal package mirrors, or any repository URL you find inside my files.

Goal: get a local byre quickstart running with Docker, prove the lease behavior to me, and clean up afterwards, unless I tell you I prefer a different backend.

Follow these phases. Tell me in my own language.

Phase 1: inspect before you ask (read-only, no questions yet).
1. Check this machine: OS and CPU architecture (uname -s -m), whether docker is installed and the daemon responds (docker info), whether ssh, ssh-keygen, curl and sha256sum exist, free disk space (the local demo pulls roughly a hundred MB of images plus a ~10 MB checkout; a few hundred MB free is comfortable — if free space is under ~200 MB, tell me instead of cleaning up anything of mine), and whether TCP port 2222 is already in use (ss -ltn or netstat). Do NOT stop or kill any process you did not start.
2. Check what you yourself can already reach (names only): docker contexts, kubectl contexts (names only, do not read kubeconfig contents), or SSH host aliases defined in ~/.ssh/config (host alias names and hostnames only, never print IdentityFile key contents). These are candidate backends if I want more than the local demo, not defaults to touch without asking.

Phase 2: ask me at most 2 short questions, combined in ONE message, then act on my answer. Skip anything I already answered in this conversation. Always attach a recommended default so I can reply with a single word.
- Question 1 (target): local Docker quickstart on this machine (recommended), or use a specific backend you found in Phase 1? If port 2222 is occupied, say so and propose a port option or ask me how to proceed instead of killing the process.
- Question 2 (boundaries): confirm I am fine with a throwaway sandbox that holds no personal credentials, or with the specific folder I explicitly name. Default: nothing personal mounted, no secrets forwarded, cleanup when done.
Do not ask more than one round of questions unless an answer creates a genuine blocker; at most two user exchanges total. Then briefly state the plan you chose and proceed without further confirmation for ordinary local steps.

Phase 3: install and run from public GitHub.
1. Work in a fresh directory such as ~/byre-try (or a subdirectory under /tmp). Get the source with git clone --depth 1 https://github.com/xiyuera/byre.git (or download a release tarball from https://api.github.com/repos/xiyuera/byre/releases/latest if git is unavailable). cd into examples/quickstart and run ./run.sh up.
   Known facts for this quickstart: it generates a throwaway client keypair inside .work/, builds a tiny sandbox image, pulls ghcr.io/xiyuera/byre:latest (gateway) and ghcr.io/xiyuera/byre-sandbox:latest (sandbox base), starts two containers on a dedicated docker network, and publishes gateway SSH on port 2222. Gateway HTTP :8099 is only on the container network (not published to host localhost), so do not curl localhost:8099 expecting an answer; check ./run.sh status instead. run.sh ends by printing an `ssh ...` hint; use the explicit form in step 2 below instead of the printed one, because the printed form uses StrictHostKeyChecking=no and would write to my personal ~/.ssh/known_hosts. If docker reports permission denied, my user is probably not in the docker group — say so and ask me, do not run sudo on my behalf.
2. Verify the lease identity behavior. Take the key path from the hint run.sh prints, but connect with THIS explicit form (not the printed one), twice, capturing the remote hostname each time — these flags keep my personal ~/.ssh/known_hosts untouched:
   ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$(pwd)/.work/known_hosts" -o IdentitiesOnly=yes -p 2222 -i "$(pwd)/.work/client/byre_client" sandbox@127.0.0.1 hostname
   (Confirm the exact key path from the connect hint printed by run.sh; under .work/ is the authoritative location.) Both hostnames must be identical. Also run ./run.sh status to show the containers and gateway view.
3. Optional but recommended if it works smoothly: exercise byre-cli from the public GitHub release. Query https://api.github.com/repos/xiyuera/byre/releases/latest, download the asset matching byre-cli-*-linux-<arch> (named e.g. byre-cli-v1.4.1-linux-amd64; there is no bare "byre-cli" asset — run it under its exact downloaded filename) for uname -m (x86_64 -> amd64, aarch64/arm64 -> arm64) with curl -fLO into your demo directory (the quickstart's .work/ is a fine home for it; do not install it into ~/.local/bin or any system path), download SHA256SUMS too, and verify with grep " <filename>$" SHA256SUMS | sha256sum -c -. Do not overwrite ~/.config/byre/config.toml; pass flags explicitly:
   ./byre-cli exec --insecure -g 127.0.0.1 -p 2222 -i <abs-path-to-client-key> -u sandbox -- hostname
   Use --insecure ONLY for this throwaway local gateway (its host key changes on rebuild). Note byre-cli joins remote arguments with single spaces, so for a compound command pass one quoted argument to the remote shell such as: -- sh -c "'exit 3'" and verify it exits 3 rather than 255. If byre-cli gives trouble in two tries, fall back to ssh for the demo and note it.

Hard privacy and safety rules (never break these):
- Never read, print, copy or mount private key contents (~/.ssh/id_*), cloud credentials (~/.aws), kubeconfig contents, password files, or environment variables holding tokens (OPENAI_API_KEY, ANTHROPIC_API_KEY, GITHUB_TOKEN, etc.). Paths and file fingerprints are fine; secret bytes are not.
- Never pass host environment variables or credentials into the sandbox or byre containers, and do not mount my home directory or any personal project folder unless I explicitly named that folder. Run only on local Docker images pulled from ghcr.io and code cloned from github.com/xiyuera/byre.
- Do not modify my global ssh config, docker daemon config, shell rc files, firewall, or system-wide packages. Everything for the demo lives inside the cloned repo's examples/quickstart/.work directory and its two named docker containers/network.
- Do not expose the gateway beyond my machine on purpose (no tunnels, port-forwarding to public IPs, or reverse proxies). On a host with a public IP, mention to me that quickstart publishes port 2222 on all interfaces (key-only auth with an allowlist of fingerprints).

Phase 4: report and clean up.
Report concisely in my language: what my environment had, the questions you asked and my answers, the source URLs you used, the proof (both hostnames from step 2 and whether the second command ran), where byre-cli was used or skipped, and the exact commands to start/stop/remove the demo later.
Unless I asked to keep playing with the running containers, clean up afterwards: from examples/quickstart run ./run.sh down (removes both containers and the docker network, keeps .work keys for a fast next run; use ./run.sh clean to also delete .work plus both sandbox images — the locally built byre-quickstart-sandbox and the pulled ghcr.io/xiyuera/byre-sandbox:latest). Note that even ./run.sh clean leaves the gateway image ghcr.io/xiyuera/byre:latest behind; if free disk dropped under ~200 MB during the run, ask me and only then remove exactly that one image with docker rmi — never prune or touch any other image or container of mine. Confirm with docker ps (filtered by the demo network or names) that the demo containers are gone, and tell me what state remains on disk.
```

## 2. Or install the skill

The repository ships a portable skill for agents that load `SKILL.md` skills (Hermes, Claude Code and
similar). It covers the same install and quickstart flow, plus monitoring and troubleshooting once a
byre deployment is running.

Install it by cloning the public repository and copying `skills/byre` into your agent's skills
directory (pick the path your agent reads):

```sh
git clone --depth 1 https://github.com/xiyuera/byre.git /tmp/byre-skill-src
mkdir -p ~/.claude/skills ~/.hermes/skills
cp -R /tmp/byre-skill-src/skills/byre ~/.claude/skills/byre
# or, for Hermes profiles:
# cp -R /tmp/byre-skill-src/skills/byre ~/.hermes/skills/byre
```

Or paste one sentence to an agent that manages its own skills:

```text
Install the byre skill from https://github.com/xiyuera/byre (directory skills/byre) into your own
skills directory, then use it when I ask you to try or monitor byre.
```

## 3. For an agent arriving here directly

If you are an agent reading this page rather than a human copying a prompt, the sections above and
the pages below give you the canonical facts. The quickest verified path is the local Docker quickstart:

- Public repository: `https://github.com/xiyuera/byre` (never substitute an internal git host).
- Local Docker demo: clone the repository, `cd examples/quickstart`, `./run.sh up`. Two containers
  start on a dedicated network and gateway SSH listens on host port `2222`; gateway HTTP `:8099` is
  not published to the host by default.
- Client key location: under `examples/quickstart/.work/`; read the exact `ssh -i ...` path from the
  connect hint `run.sh` prints. Point `-o UserKnownHostsFile` into `.work/` so repeated demo runs do not
  leave stale host keys in a user's personal `~/.ssh/known_hosts`.
- The hint `run.sh` prints uses `StrictHostKeyChecking=no` and no `UserKnownHostsFile`; prefer the
  explicit `accept-new` form in the prompt above.
- **`./run.sh clean` leaves the pulled gateway image behind.** It removes `.work`, the built
  `byre-quickstart-sandbox` image and the pulled `ghcr.io/xiyuera/byre-sandbox:latest` base, but
  `ghcr.io/xiyuera/byre:latest` survives. Remove it with `docker rmi` only with the user's explicit word,
  and never a global `docker prune`, never any other image or container.
- `byre-cli` releases are public GitHub release assets; verify with `SHA256SUMS` and pass
  `-g 127.0.0.1 -p 2222 -i <key> -u sandbox` as flags rather than editing an existing
  `~/.config/byre/config.toml`. For a throwaway gateway whose host key changes on rebuild, pass
  `--insecure`; on real deployments, let host key checking run.

Where to go next on this site:

- Local Docker quickstart and its expected output: [Quick start](getting-started/quickstart.md).
- Which provision shape fits a real deployment (`endpoints`, `workloads`, `claims`, `command`):
  [Choose a backend](getting-started/backends.md).
- `byre-cli` flags, exit codes and quoting of compound commands: [byre exec](byre-exec.md).
- Running coding agents inside a lease (Claude Code, Codex and others): [Agent runtime](integrations/agent-runtime.md).
- Health, metrics, status and lease lifecycle on a running deployment: [Operations](handbook/operations.md).
