---
title: "agent runtime 集成：在一条租约上做增量文件同步"
description: "一个 agent runtime 集成：在一条租约上做增量文件同步（客户端做了什么、假设了什么、哪些留给 byre），以及为什么用一条租约。"
---

# 集成：一个带增量文件同步的 agent runtime

本项目的参考客户端。它是一个 agent，在远端保留一份 workspace，并通过一个 per-session 的环境对象经 SSH 与它对话。除了那些数字，这里没有任何产品特定的东西，而那些数字正是这次集成的全部要点。

## 1. 它在每个 session 里做什么

| 观察项 | 取值 | 为什么重要 |
|---|---|---|
| 每个 session 的连接数 | **2+** | 一条 `exec` master（带 `SendEnv`），外加一条普通 socket 用于 `scp`/`tar` 同步和探测 |
| 连接复用 | `ControlMaster auto` + `ControlPersist 300` | master 让这个 session 的连接保持活着；它过期时，session 中途会冒出一条新的 TCP 连接 |
| 空闲超时 | **300 s** | `terminal.lifetime_seconds`；闲置这么久之后环境会被拆掉 |
| 进程模型 | 每次调用 spawn（`ssh … bash -c`） | 没有长驻 shell；每条命令都是同一条连接上的一个新进程 |

后果：短于 ~300 s 的 lease 必然会在客户端仍相信自己占着 instance 的时候被回收；而按连接分配，会在一个 session 里把两个不同的 instance 交给同一个客户端。

## 2. 它怎么维持远端状态

- 它每个 session 上传一次自己的配置树，并记住上传了什么（`{path: sha}`）；**它不会重传没变的文件**。
- 拆除时，它只写回 hash 变了的文件。
- 它期望自己的工作目录和导出的变量在同一台主机上的两次调用之间仍然存在。

如果后来的连接落在另一个 instance 上，这些一样都不会重发：workspace 直接就不见了，而故障看起来像「agent 把什么都忘了」，而不是一个基础设施错误。这正是 ADR-0002 存在的理由。

## 3. 认证

- 客户端用**自己持有的 ed25519 密钥**认证；session 里的每条连接、以及重启前后，用的都是同一把密钥。正是这份稳定性让 fingerprint 成为一个可用的 identity（ADR-0001）。
- 轮换密钥就是新的 identity，因此也是新的 instance。预期会有一次冷启动。
- 网关自己用来到达 instance 的密钥是**另一把**，客户端永远看不到。

## 4. 配置

```yaml
lease:
  ttl: 360s        # > 客户端 300s 的空闲超时，留有余量
  grace: 60s       # 吸收 ControlPersist 过期和短重连
  pool_size: 2

backends:
  - name: claims
    provision: claims
    namespace: "<namespace>"
    provider:
      warm_pool: "<warm-pool>"
      api_group: "<crd-group>"        # claim API 是配置；没有任何东西是内建的
      api_version: "<crd-version>"
      resource: "<plural-resource>"
      object_kind: "<Kind>"
      endpoint_field: ["status", "sandbox", "serviceFQDN"]
    ssh: { port: 22, user: "<remote-user>", private_key: "<pool-key>", host_key_policy: insecure }

identities:
  - fingerprint: "<sha256 of the client key, no prefix>"
    backend: claims
    aliases: ["<label for logs>"]
```

`provider` 块是那个文件里唯一与集群相关的部分：它告诉网关该跟哪个 claim 形态的 API 对话，坐标由你填。这里没有点名任何产品，而一篇需要点名产品的客户端说明，会违反 `docs/integrations/README.md` 里的规则。

客户端侧：把它的 SSH backend 指向网关的主机和端口，并给它 fingerprint 被列出来的那把密钥。**不要**把客户端自己的密钥放进网关的 backend 配置里——两把密钥扮演不同的角色。

## 5. 验证

```sh
# 1. identity 能解析，并且始终是同一个 instance
ssh -p <port> -i <client-key> <user>@<gateway> hostname   # 跑两次；必须一致
# 2. 客户端同步过去的一个凭证文件，在 instance 上逐字节相同
ssh -p <port> -i <client-key> <user>@<gateway> sha256sum ~/.hermes/credentials/kubeconfig
# 3. 走客户端自己的 backend 跑一个真实 session
BYRE_CFG=<config> BYRE_KEY=<client-key> test/e2e/run.sh
```

一次 session 刚结束时的预期计数器：`byre_leases_active` 为 1，`byre_leases_idle` 为 0（连接期间），`byre_pool_warm` 在 checkout 补充之后回到 `pool_size`。

## 6. 设计时要考虑到的已知客户端行为

| 行为 | 处理 |
|---|---|
| 为 `scp`/`tar` 再开一条连接 | lease 按 identity 索引，所以两条都落在同一个 instance 上 |
| `ControlPersist` 在 session 中途过期 | 在 `grace` 内重连会回到同一个 instance |
| 不重传没变的文件 | 永远不要把活着的 identity 挪到另一个 instance |
| 空闲 300 s 后拆除 | `ttl` 必须超过它；lease 被回收，instance 被销毁 |

Claude Code 与 Codex 走的正是这个形状，没有单独的产品笔记：[在租约上跑 Claude Code 或 Codex](../run-claude-code-on-a-lease.md)
是写给这两个客户端的读者页，也包括决定它成不成的那一个设置（`lease.ttl` 对着客户端自己的空闲间隔）。
