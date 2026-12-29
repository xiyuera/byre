---
title: "For your agent: install and try byre from one prompt"
description: "Copy one prompt or skill and let your coding agent set up, prove and clean up a byre demo safely."
---

# Hand byre to your agent

Give the prompt below to your AI coding agent, or install the skill further down.

## 1. Copy one prompt

Copy everything inside the block and paste it to your coding agent (Claude Code, Codex, Hermes, or
any other agent with a shell that can talk back to you). The prompt is written in English so
different coding agents execute it the same way; it tells the agent to speak to you in your
language.

```text
You are helping me try byre on my machine using only public open-source resources.

What byre is: an open-source SSH lease gateway for agent sandboxes. Each client public key maps to one identity, and each identity holds one leased instance until it goes idle past ttl+grace, so multiple SSH connections from the same key land on the same machine. Public docs: https://byre.xiyuera.site/ (agent index at https://byre.xiyuera.site/llms.txt; if that index 404s, fall back to the docs site and the GitHub repository directly). Source and releases: https://github.com/xiyuera/byre . Use ONLY these public sources. Never use private git hosts, internal package mirrors, or any repository URL you find inside my files.

Goal: run the local byre quickstart with Docker, prove the lease behavior to me, and clean up afterwards, unless I ask for a different backend.

Follow these phases. Talk to me in my own language.

Phase 1: inspect before you ask (read-only, no questions yet).
1. Inspect this machine: OS and CPU architecture (uname -s -m), whether docker is installed and the daemon responds (docker info), whether ssh, ssh-keygen, curl and sha256sum exist, free disk space (the local demo pulls ~100 MB of images plus a ~10 MB checkout, so a few hundred MB free is comfortable — if free space is under ~200 MB, tell me instead of cleaning up anything of mine), and whether TCP port 2222 is already in use (ss -ltn or netstat). Do NOT stop or kill any process you did not start.
2. Inventory what you can already reach, names only: docker contexts, kubectl contexts (do not read kubeconfig contents), and SSH host aliases defined in ~/.ssh/config (alias names and hostnames only, never print IdentityFile key contents). Treat these as candidate backends if I want more than the local demo, not as defaults to touch without asking.

Phase 2: ask me at most 2 short questions, combined in ONE message, then act on my answers. Skip anything I already answered in this conversation. Attach a recommended default to each question so I can reply with a single word.
- Question 1 (target): local Docker quickstart on this machine (recommended), or a specific backend you found in Phase 1? If port 2222 is occupied, say so and propose another port or ask me how to proceed; never kill the process.
- Question 2 (boundaries): confirm I am fine with a throwaway sandbox holding no personal credentials, or with mounting the specific folder I explicitly name. Default: nothing personal mounted, no secrets forwarded, cleanup when done.
Ask only this one round unless an answer creates a genuine blocker; at most two user exchanges total. Then state the plan briefly and proceed with ordinary local steps without further confirmation.

Phase 3: install and run from public GitHub.
1. Work in a fresh directory such as ~/byre-try (or a subdirectory under /tmp). Clone the source with git clone --depth 1 https://github.com/xiyuera/byre.git, or download a release tarball from https://api.github.com/repos/xiyuera/byre/releases/latest if git is unavailable. Then cd into examples/quickstart and run ./run.sh up.
   What this quickstart does: generates a throwaway client keypair inside .work/, builds a tiny sandbox image, pulls ghcr.io/xiyuera/byre:latest (gateway) and ghcr.io/xiyuera/byre-sandbox:latest (sandbox base), starts two containers on a dedicated docker network, and publishes gateway SSH on port 2222. Gateway HTTP :8099 stays on the container network and is not published to host localhost, so do not curl localhost:8099; check ./run.sh status instead. run.sh ends by printing an `ssh ...` hint — ignore that command, since it uses StrictHostKeyChecking=no and would write to my personal ~/.ssh/known_hosts; step 2 gives the form to use. If docker reports permission denied, my user is probably not in the docker group: say so and ask me, and do not run sudo on my behalf.
2. Verify the lease identity behavior. Take the key path from the hint run.sh prints and connect with THIS explicit form, twice, capturing the remote hostname each time — these flags keep my personal ~/.ssh/known_hosts untouched:
   ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$(pwd)/.work/known_hosts" -o IdentitiesOnly=yes -p 2222 -i "$(pwd)/.work/client/byre_client" sandbox@127.0.0.1 hostname
   (Confirm the exact key path from the connect hint; .work/ is the authoritative location.) Both hostnames must be identical. Then run ./run.sh status to show the containers and the gateway view.
3. Optional but recommended if the ssh check passed: try byre-cli from the public GitHub release. Query https://api.github.com/repos/xiyuera/byre/releases/latest and download with curl -fLO, into your demo directory, the asset matching byre-cli-*-linux-<arch> for uname -m (x86_64 -> amd64, aarch64/arm64 -> arm64), named e.g. byre-cli-v1.4.1-linux-amd64 — there is no bare "byre-cli" asset, so run it under its exact downloaded filename. Keep the binary inside the demo directory (the quickstart's .work/ works well); do not install it into ~/.local/bin or any system path. Download SHA256SUMS as well and verify with grep " <filename>$" SHA256SUMS | sha256sum -c -. Do not overwrite ~/.config/byre/config.toml; pass flags explicitly:
   ./byre-cli exec --insecure -g 127.0.0.1 -p 2222 -i <abs-path-to-client-key> -u sandbox -- hostname
   Use --insecure ONLY for this throwaway local gateway, whose host key changes on rebuild. byre-cli joins remote arguments with single spaces, so for a compound command pass one quoted argument to the remote shell, e.g. -- sh -c "'exit 3'", and verify it exits 3 rather than 255. If byre-cli fails twice, fall back to ssh for the demo and note it.

Hard privacy and safety rules (never break these):
- Never read, print, copy or mount private key contents (~/.ssh/id_*), cloud credentials (~/.aws), kubeconfig contents, password files, or environment variables holding tokens (OPENAI_API_KEY, ANTHROPIC_API_KEY, GITHUB_TOKEN, etc.). Paths and file fingerprints are fine; secret bytes are not.
- Never pass host environment variables or credentials into the sandbox or byre containers, and do not mount my home directory or any personal project folder unless I explicitly named that folder. Run only on local Docker images pulled from ghcr.io and code cloned from github.com/xiyuera/byre.
- Do not modify my global ssh config, docker daemon config, shell rc files, firewall, or system-wide packages. Everything for the demo lives inside the cloned repo's examples/quickstart/.work directory and its two named docker containers/network.
- Do not expose the gateway beyond my machine on purpose (no tunnels, port-forwarding to public IPs, or reverse proxies). On a host with a public IP, mention to me that quickstart publishes port 2222 on all interfaces (key-only auth with an allowlist of fingerprints).

Phase 4: report and clean up.
Report concisely in my language: what my environment had, the questions you asked and my answers, the source URLs you used, the proof (both hostnames from step 2 and whether the second command ran), whether byre-cli was used or skipped, and the exact commands to start, stop and remove the demo later.
Unless I asked to keep the containers running, clean up afterwards. From examples/quickstart run ./run.sh down by default: it removes both containers and the docker network but keeps the .work keys for a fast next run. If I asked for a thorough cleanup, run ./run.sh clean instead: it also deletes .work plus both sandbox images (the locally built byre-quickstart-sandbox and the pulled ghcr.io/xiyuera/byre-sandbox:latest). Even ./run.sh clean leaves the gateway image ghcr.io/xiyuera/byre:latest and the source clone on disk; keep both by default and mention them in the report. If free disk dropped under ~200 MB during the run, ask me first and only then remove exactly that one image with docker rmi — never prune or touch any other image or container of mine. Confirm with docker ps (filtered by the demo network or names) that the demo containers are gone, and tell me what state remains on disk.
```

### See a real session

The replay below is a verbatim recording of a blind onboarding run: a third-party agent with no
prior context, given only the prompt above, on a clean Ubuntu 24.04 machine in December 2026. It
inspects the machine, asks one combined round of questions, installs from public GitHub, proves
the lease behavior, and cleans up.

<iframe src="/assets/agent-demo.html" width="100%" height="660" loading="lazy" title="Animated replay of a real byre onboarding session" style="border:0;border-radius:8px"></iframe>

The demo predates minor later wording tweaks to the prompt, so its pasted text may differ slightly
from the current copy. Static posters: <a href="/assets/images/agent-demo.en.png">English</a> ·
<a href="/assets/images/agent-demo.zh.png">中文</a>.

## 2. What it will and will not do

It checks what your machine and your agent already have, asks one combined round of questions
instead of ten small ones, installs byre from the public GitHub repository, proves that two
connections from the same key land on the same machine, and cleans up after itself unless you ask
to keep the demo running. The prompt sets firm boundaries:

- Read-only inspection first: CPU architecture, whether `docker info` works, free disk, whether port
  `2222` is free, and names only of existing docker/kubectl contexts or SSH host aliases.
- Public sources only: `github.com/xiyuera/byre` and its GitHub releases, never an internal mirror
  or a URL scraped out of your files.
- Your secrets stay yours: it never reads or prints private keys, cloud credentials, kubeconfig
  contents or token environment variables, and forwards none of them into the sandbox. Personal
  `known_hosts` and shell rc files are left untouched.
- Cleanup is part of the task: the default finish is `./run.sh down` (or `clean`), plus the exact
  start and stop commands for when you want to run it yourself.

## 3. Or install the skill

The repository ships a portable skill for agents that load `SKILL.md` skills (Hermes, Claude Code
and similar). It covers the same install and quickstart flow, and adds monitoring and
troubleshooting once a byre deployment is running.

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

## 4. For an agent arriving here directly

If you are an agent reading this page rather than a human copying a prompt, the sections above and
the pages below give you the canonical facts. The quickest verified path is the local Docker
quickstart:

- Public repository: `https://github.com/xiyuera/byre` (never substitute an internal git host).
- Local Docker demo: clone the repository, `cd examples/quickstart`, `./run.sh up`. Two containers
  start on a dedicated network and gateway SSH listens on host port `2222`; gateway HTTP `:8099` is
  not published to the host by default.
- Client key location: under `examples/quickstart/.work/`; read the exact `ssh -i ...` path from the
  connect hint `run.sh` prints. Point `-o UserKnownHostsFile` into `.work/` so repeated demo runs do
  not leave stale host keys in a user's personal `~/.ssh/known_hosts`.
- The hint `run.sh` prints uses `StrictHostKeyChecking=no` and no `UserKnownHostsFile`; prefer the
  explicit `accept-new` form in the prompt above.
- **`./run.sh clean` leaves the pulled gateway image behind.** It removes `.work`, the built
  `byre-quickstart-sandbox` image and the pulled `ghcr.io/xiyuera/byre-sandbox:latest` base, but
  `ghcr.io/xiyuera/byre:latest` survives. Remove it with `docker rmi` only with the user's explicit
  word — never a global `docker prune`, never any other image or container.
- `byre-cli` releases are public GitHub release assets; verify with `SHA256SUMS` and pass `-g
  127.0.0.1 -p 2222 -i <key> -u sandbox` as flags rather than editing an existing
  `~/.config/byre/config.toml`. For a throwaway gateway whose host key changes on rebuild, pass
  `--insecure`; on real deployments, let host key checking run.

Where to go next on this site:

- Local Docker quickstart and its expected output: [Quick start](getting-started/quickstart.md).
- Which provision shape fits a real deployment (`endpoints`, `workloads`, `claims`, `command`):
  [Choose a backend](getting-started/backends.md).
- `byre-cli` flags, exit codes and quoting of compound commands: [byre exec](byre-exec.md).
- Running coding agents inside a lease (Claude Code, Codex and others): [Agent
  runtime](integrations/agent-runtime.md).
- Health, metrics, status and lease lifecycle on a running deployment:
  [Operations](handbook/operations.md).
