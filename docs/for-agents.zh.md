---
title: "交给你的 agent：一段提示词接入并体验 byre"
description: "复制一段提示词或安装一个技能，让编码 agent 自己装好、验证并清理 byre 本机演示。"
---

# 把 byre 交给你的 agent

想让 agent 帮你把 byre 装起来跑一遍，不必让它通读整站文档。把下面的提示词整段复制给它，或者给它装上
byre 技能。它会先看这台机器和自身已有的资源，把要问的事合并成一轮问你，只从公开 GitHub 仓库安装，
用两次连接证明落到同一台机器，最后按约定清理现场。

## 它遵守的边界

这段提示词把权限和数据边界写死在流程里：

- 先做只读自检：CPU 架构、`docker info` 是否可用、磁盘余量、端口 `2222` 是否被占用，以及现有
  docker context、kubectl context 和 SSH 主机别名的名称列表。只看名字，不读内容。
- 只用公开来源：代码和 release 只取自 `github.com/xiyuera/byre` 与其 GitHub Releases，不会改去别的
  镜像站，也不会用你文件里搜到的内部仓库地址。
- 不动你的凭据：不读取或打印私钥、云厂商密钥、kubeconfig 内容和 token 环境变量的值，也不会把这些
  东西传进沙箱。你自己的 `~/.ssh/known_hosts` 和 shell 启动文件不会被改动。
- 清理是任务的一部分：默认收尾是 `./run.sh down`（或 `clean`），同时把以后启动和关闭的命令留给你。
  想留着环境继续玩，在复制后补一句让它保留运行即可。

## 1. 复制这一段提示词

把代码块里的内容整段发给你的编码 agent。提示词正文用英文写，是为了让不同家的编码 agent 按同一套指令
稳定执行；它里面已经要求 agent 用你自己的语言向你提问和汇报。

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

## 2. 或者安装技能

仓库里附带了一个通用的 skill（目录 `skills/byre`），适合会加载 `SKILL.md` 的 agent。除了本机安装和
quickstart 体验，它还带了部署后的监控和排障说明。

克隆公开仓库后，把 `skills/byre` 复制到你所用 agent 的技能目录下即可（按你用的 agent 选路径）：

```sh
git clone --depth 1 https://github.com/xiyuera/byre.git /tmp/byre-skill-src
mkdir -p ~/.claude/skills ~/.hermes/skills
cp -R /tmp/byre-skill-src/skills/byre ~/.claude/skills/byre
# 如果用的是 Hermes profile：
# cp -R /tmp/byre-skill-src/skills/byre ~/.hermes/skills/byre
```

或者直接对你那个能自己管理技能的 agent 说一句话：

```text
Install the byre skill from https://github.com/xiyuera/byre (directory skills/byre) into your own
skills directory, then use it when I ask you to try or monitor byre.
```

## 3. 如果你是直接读到这一页的 agent

站点根的 `llms.txt`（`https://byre.xiyuera.site/llms.txt`）是给机器看的索引。最稳、验证成本最低的接入
路径是本机 Docker quickstart：

- 公开仓库地址是 `https://github.com/xiyuera/byre`，请直接从这里克隆，不要替换成内部 git 主机。
- 在本机快速开始页面看预期输出：[快速开始](getting-started/quickstart.md)。进入 `examples/quickstart`
  执行 `./run.sh up` 后会起两个容器，宿主机的 `2222` 端口映射到网关 SSH，网关的 HTTP `:8099` 默认只
  在容器网络里，不要直接去 curl `localhost:8099`。
- 客户端私钥在 `examples/quickstart/.work/` 下，以 `run.sh` 打印的连接提示里的 `-i` 路径为准。执行
  ssh 时把 `-o UserKnownHostsFile` 指到 `.work/known_hosts`，避免演示重建后在你个人的 `known_hosts`
  里留下失效 host key 记录。
- `run.sh` 打印的提示本身使用 `StrictHostKeyChecking=no` 且不带 `UserKnownHostsFile`，用上面带
  `accept-new` 的写法覆盖它。
- **`./run.sh clean` 会保留拉下来的网关镜像**：它删 `.work`、本地构建的 `byre-quickstart-sandbox` 和已拉取的
  `ghcr.io/xiyuera/byre-sandbox:latest`，但 `ghcr.io/xiyuera/byre:latest` 仍在。只有用户明确同意才
  `docker rmi` 删它，绝不做全局 `docker prune`，也不删用户的其它镜像或容器。
- `byre-cli` 从 GitHub Release 下载并用 `SHA256SUMS` 校验。用 `-g`、`-p`、`-i`、`-u` 显式传参，不要
  覆盖已有的 `~/.config/byre/config.toml`。本机一次性网关重建后 host key 会变，这里加 `--insecure`
  是合适的；接真实部署时不要关主机密钥检查。
- 四种 provision 形态怎么选见[选择后端](getting-started/backends.md)；退出码与复合命令引号规则见
  [byre exec](byre-exec.md)；把编码 agent 放进租约沙箱里跑见[集成](integrations/agent-runtime.md)；
  监控与排障指标见[运维](handbook/operations.md)。
