---
title: "交给你的 agent：一段提示词接入并体验 byre"
description: "复制一段提示词或安装一个技能，让编码 agent 自己装好、验证并清理 byre 本机演示。"
---

# 把 byre 交给你的 agent

把下面的提示词整段复制给你的编码 agent，或者给它装上 byre 技能。

## 1. 复制这一段提示词

把代码块里的内容整段发给你的编码agent。提示词正文用英文写，让不同家的编码agent按同
一套指令稳定执行；里面已经要求agent用你自己的语言向你提问和汇报。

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

### 看一次真实会话

下面是一段盲测接入的完整回放：2026年12月，一台干净的Ubuntu 24.04
机器，第三方agent零上下文，只拿到上面这段提示词，自己完成自检、一轮
合并提问、从公开GitHub安装、验证租约行为并清理现场。

<iframe src="/assets/agent-demo.html" width="100%" height="660" loading="lazy" title="byre 真实接入会话的动画回放" style="border:0;border-radius:8px"></iframe>

回放录制于提示词个别措辞微调之前，粘贴的文本可能与当前版本略有出入。
静态海报：<a href="/assets/images/agent-demo.zh.png">中文</a> ·
<a href="/assets/images/agent-demo.en.png">English</a>。

## 2. 它会做什么、不会做什么

它会先盘点这台机器和自身已有的资源，把要问的事合并成一轮问你，只从公开
GitHub 仓库安装 byre，证明两条连接落在同一台机器，最后按约定清理现场。
这段提示词把权限和数据边界写死在流程里：

- 先做只读自检：CPU 架构、`docker info` 是否可用、磁盘余量、端口
  `2222` 是否被占用，以及现有 docker context、kubectl context 和
  SSH 主机别名的名称。只看名字，不读内容。
- 只用公开来源：代码和 release 只取自
  `github.com/xiyuera/byre` 与其 GitHub Releases，绝不用
  内部镜像站，也不用你文件里搜到的内部仓库地址。
- 不动你的凭据：不读取、不打印私钥、云厂商密钥、kubeconfig 内容和
  token 环境变量的值，也不把这些东西传进沙箱。你自己的
  `~/.ssh/known_hosts` 和 shell 启动文件保持不动。
- 清理是任务的一部分：默认收尾是 `./run.sh down`（或 `clean`），同时把
  以后启动和关闭的命令留给你。想留着环境继续用，在复制后补一句让它保留运行即可。

## 3. 或者安装技能

仓库附带一个通用skill（目录`skills/byre`），适合会加载`SKILL.md`
的agent。除了本机安装和quickstart体验，它还带了部署后的监控和排障说明。

克隆公开仓库后，把`skills/byre`复制到你所用agent的技能目录下即可（按你用的
agent选路径）：

```sh
git clone --depth 1 https://github.com/xiyuera/byre.git /tmp/byre-skill-src
mkdir -p ~/.claude/skills ~/.hermes/skills
cp -R /tmp/byre-skill-src/skills/byre ~/.claude/skills/byre
# 如果用的是 Hermes profile：
# cp -R /tmp/byre-skill-src/skills/byre ~/.hermes/skills/byre
```

或者直接对能自己管理技能的agent说一句话：

```text
Install the byre skill from https://github.com/xiyuera/byre (directory skills/byre) into your own
skills directory, then use it when I ask you to try or monitor byre.
```

## 4. 如果你是直接读到这一页的 agent

站点根的`llms.txt`（
`https://byre.xiyuera.site/llms.txt`）是给机器读的索引。
最稳、验证成本最低的接入路径是本机Dockerquickstart：

- 公开仓库地址是`https://github.com/xiyuera/byre`，请直接
  从这里克隆，不要替换成内部git主机。
- 在本机快速开始页面看预期输出：
  [快速开始](getting-started/quickstart.md)。进入
  `examples/quickstart`执行`./run.sh up`后会起两个容器，
  宿主机的`2222`端口映射到网关SSH；网关的HTTP`:8099`默认只在容器网络里
  ，不要直接curl`localhost:8099`。
- 客户端私钥在`examples/quickstart/.work/`下，以
  `run.sh`打印的连接提示里的`-i`路径为准。执行ssh时把
  `-o UserKnownHostsFile`指到`.work/known_hosts`
  ，避免演示重建后在你个人的`known_hosts`里留下失效hostkey记录。
- `run.sh`打印的提示本身使用`StrictHostKeyChecking=no`且
  不带`UserKnownHostsFile`，用上面带`accept-new`的写法覆盖
  它。
- **`./run.sh clean`会保留拉下来的网关镜像**：它删`.work`、本地
  构建的`byre-quickstart-sandbox`和已拉取的
  `ghcr.io/xiyuera/byre-sandbox:latest`，但
  `ghcr.io/xiyuera/byre:latest`仍在。只有用户明确同意才
  `docker rmi`删它，绝不做全局`docker prune`，也不删用户的其它镜
  像或容器。
- `byre-cli`从GitHubRelease下载并用`SHA256SUMS`校验。用
  `-g`、`-p`、`-i`、`-u`显式传参，不要覆盖已有的
  `~/.config/byre/config.toml`。本机一次性网关重建后hostk
  ey会变，这里加`--insecure`是合适的；接真实部署时不要关主机密钥检查。
- 四种provision形态怎么选见
  [选择后端](getting-started/backends.md)；退出码与复合命令
  引号规则见[byre exec](byre-exec.md)；把编码agent放进租约沙
  箱里跑见[集成](integrations/agent-runtime.md)；监控与排
  障指标见[运维](handbook/operations.md)。
