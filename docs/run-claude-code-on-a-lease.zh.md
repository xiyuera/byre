---
title: "Claude Code 与 Codex：重连后回到同一台机器"
description: "Claude Code Desktop 与 Codex 都通过 SSH 连远端主机。byre 就是另一端的那个 host，同一把 key 每次重连都回到同一个实例。"
---

# 给 Claude Code 或 Codex 一个不会换机器的 SSH 目标

你在本机跑 Claude Code 或 Codex，想让它在一台不是你本机的机器上干活：装了工具链的构建机、有依赖的
容器、带 GPU 的 VM。

两个客户端走到那里用的是同一条路，SSH，用的是它们从 `~/.ssh/config` 读到的 host 名。它们默认的
前提是：下一次连接到达的是同一台机器。按连接分配实例的网关不会在第一条连接上出错，它坏在第二条，
而且不出声。

byre 就是另一端的那个 host。客户端的公钥就是租约，一把 key 一直占着同一个实例直到租约到期，两个
客户端都不需要知道背后有什么特别。

## 为什么直接 ssh 一台机器不够

两个客户端里的一次会话都不是一条连接。它是一条命令、再一条命令、再写回一个文件，而写文件的
那个 shell 被期待还在原地。

面对按连接分配实例的网关，一个构建的四条命令全部以 0 退出，却跨了三台机器：上传落在 A，构建在 B
上报「找不到 makefile」，取回则向 C 要一个从来没有存在过的路径。每个退出码对产生它的那台机器都
正确，没有一个在描述你的任务。这条故障按命令逐条拆开在
[agent SSH 构建失败](agent-ssh-build-failed.md)里，设计上的论证在
[为什么不是跳板机](why-not-a-jump-host.md)里。

短的说法是：客户端没有东西能把实例身份带到下一条连接，认证之后 SSH 携带的只有它刚才验证的那把
key。所以分配的依据只能是 key。

## Claude Code：一个 SSH 环境

Claude Code Desktop 在一次会话里给远端机器跑命令的前提是先给它一个 SSH 环境。那个表单要 host、
port，以及可选的私钥路径；host 写成 `~/.ssh/config` 里的名字就够了，port 和 key 从那个文件里读。

把网关加进 `~/.ssh/config`：

```
Host byre
  HostName gateway.example.com
  Port 2222
  User agent
  IdentityFile ~/.ssh/id_ed25519_byre
  IdentitiesOnly yes
  ServerAliveInterval 30
```

然后在 Desktop 里打开环境选择器，选 SSH，填两栏：

| 字段 | 值 |
|---|---|
| SSH host | `byre` |
| SSH port | 留空，从 `~/.ssh/config` 读 |
| SSH key | 留空，从 `~/.ssh/config` 读 |

Desktop 每次连接或重连至少登录两次，每次登录是这条连接上的另一个 session。在 byre 后面，第二次登录
仍然落在同一个实例上，因为实例是按 key 选的，不是按连接选的。远端需要开着 SFTP 子系统的 sshd、
`MaxSessions` 大于 1、安装目录（`~/.claude/remote`）不是以 `noexec` 挂载的，并且能出网；Claude Code
是由 Desktop 在第一次连接时装到远端那台机器上的。

字段名与这些要求在 [Desktop 应用参考](https://code.claude.com/docs/en/desktop)的 SSH sessions 一节。
其中两条值得在给网关开 bug 之前先看，因为它们属于实例的 sshd 而不是租约：`sftp` 要能单独连上同一个
host 和端口（参考里给了那一行测法），而 `sshd_config` 设了 `MaxSessions 1` 的服务器需要一个足够新的
Desktop 版本才能配合。

## Codex：同一个 host 条目

Codex 从 `~/.ssh/config` 里读具体的 host alias，用 OpenSSH 解析；只有通配符的 host 会被忽略，所以
`byre` 必须是一个字面别名，上面那段配置就是客户端的全部配置。

在 app 能用它之前有三件事要成立：

1. 跑 app 的那台机器上 `ssh byre` 能连。
2. `codex` 装在远端机器上、已登录，并且在那个用户 login shell 的 PATH 里。app 通过 SSH 用这个
   login shell 启动远端的 codex app server。
3. 在 app 里 Settings、Connections、SSH 里加上 `byre`，然后选那个 host 上的项目目录。

[Codex 远程连接参考](https://developers.openai.com/codex/remote-connections) 讲了 host 侧设置与安全
边界；它没有记录「把本地 `codex` 指到远端 app server」的 CLI 参数，所以这里不给。

MCP server 配在跑客户端的那台机器上，于是遵循同一条规则：远端会话用的是远端那台机器的配置。byre
对这一层不做规定，[集成总览](integrations/README.md)写了产品相关的笔记要满足什么才能发在这里。

## 网关侧

identity 就是配置里列出的一串客户端 key 指纹，租约挂在它上面。两个条目加一个 lease 块就是全部：

```yaml
lease:
  ttl: 360s        # 要大于两次连接之间的空闲；360s 覆盖参考客户端的 300s
  grace: 60s       # 吸收 ControlPersist 过期或一次短重连
  pool_size: 2

identities:
  - fingerprint: "SHA256:<客户端 key sha256 的 base64>"
    backend: claims
    aliases: ["laptop"]
```

指纹用 `ssh-keygen -lf ~/.ssh/id_ed25519_byre.pub -E sha256` 打印。`SHA256:` 前缀可写可不写，
网关会归一化，因为同一把 key 的两种写法不能变成两个 identity。

`ttl` 是决定这件事成不成的那个数。租约靠连接续期，所以它的寿命必须大于客户端在两次连接之间留下的
最大间隔。[agent runtime](integrations/agent-runtime.md)里那个参考客户端实测的空闲超时是 300s，
360s 就是这么来的，同一节也解释了 `grace` 为什么存在。Claude Code 和 Codex 不是那个客户端，所以
间隔要自己量：如果你两次命令之间要看十分钟的 diff，`ttl` 就得长过十分钟。短了会怎样：租约在这个
间隔里过期，下一条连接拿到一台 home 是空的新实例，客户端去找它写在某台已经消失的机器上的文件。
这种故障的实测记录在[限制](limits.md#empty-home)里。

## 两次连接，一个 hostname

在一个已部署的网关上实测，记录在验收笔记的 AC1：连一次、读 `hostname`、断开 320 秒、再连一次。

```
$ ssh -p 2222 -i <client-key> root@byre.<gateway-ns>.svc.cluster.local hostname
byre-9ac151bc
# ……320 秒没有任何连接……
$ ssh -p 2222 -i <client-key> root@byre.<gateway-ns>.svc.cluster.local hostname
byre-9ac151bc
```

同一个实例，间隔长过客户端的空闲超时、短于 `ttl`。上面两种客户端形态依赖的三个性质在仓库里有断言，
在这棵树上都通过：`TestSecondConnectionReusesInstance`（三次连接一个实例）、
`TestSubsystemPassThrough`（`sftp` 子系统请求被转发，不只是 `exec`）、
`TestLocalForwardReachesTarget`（上面 CLI 形态用的那条 `-L` 通道）。

## 什么时候不需要它

任务只有一条连接，或者每条命令都幂等、不携带本地状态时，落在哪台都是对的，租约只会白占一份容量。
byre 其它刻意不做的事在[限制](limits.md)里。
