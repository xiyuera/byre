---
title: "限制：byre 刻意不做的事"
description: "byre 刻意不做的事和已知边界：多副本会话归属、healthz 不代表能发出 instance、endpoints 扛不住重启、换实例后 home 是空的。"
---

# 限制，以及已知不成立的地方

写在这里，而不是等你在生产里发现。如果其中任何一条挡到了你，那值得开一个 issue。

这一页列的是坏着的地方；[1.0 承诺什么](stability.md)列的是不打 major 版本不会变的东西。两个问题不同，答案也分开维护。

## 多副本与会话归属

开启 leader election（`ha.enabled: true`）后可以跑多个副本。选出的 leader 是唯一分配新 lease 的进程，follower 会把新连接按公布的 leader 地址转给 leader。再配合 `lease.store: crd`，把 `ByreLease` 绑定放进 etcd，重启或同伴副本读到的都是同一份租约表。

仍然存在的边界是会话归属：一条已建立的 SSH 连接由接收它的那个 pod 服务，没法迁移到另一个进程。不排空直接重启该 pod 会结束上面的存活会话；先执行自愿排空（`POST /drain`，v1.3.0）则能让同伴在约两秒内接管新分配，同时让已有会话继续运行到自然关闭或 `-drain-timeout` 到期。

## `/healthz` 不代表「我能发出一个 instance」

它回答的是「进程活着」，并打印编译进二进制的版本。一个缺了跨命名空间授权的网关是绿的、永远不会预热它的池、对每次 checkout 都回 403。这是这个项目里最具误导性的故障，也是[运维](handbook/operations.md)把授权检查放在一切之前的原因。

## `provision: command` 只接管它能归因的东西

重启时，它接管 `list` 报告里带 `annotations.byre.io/identity` 的 instance，其余的带着一条警告保留下来——这是刻意选择泄漏而不是做破坏性清理，这样没写 annotation 的 lister 会留下热容量，而不是销毁存活的 lease。在 `acquire` 里打印了 annotation 但 `list` 里没有（或者反过来），会得到一个被列出来却永远匹配不上重连 identity 的 instance。

## 自动化的端到端闸门，以及它停在哪

harness 是 `BYRE_CFG=config.yaml BYRE_KEY=<客户端密钥> test/e2e/run.sh [--ttl-ok]`；它对着一个已经在跑的
网关断言，缺这两个变量时以退出码 2 结束。`.github/workflows/ci.yml` 的 `e2e` job 在 `kind` 上跑
Kubernetes 变体（`test/e2e/k8s.sh`）：通过 `workloads` backend 创建 pod，并在一个活租约下删掉其中一个。
有两项检查在那里标 N/A（adoption 需要重启过的网关；非托管主机的反例需要手工供给的 sshd）。

没有容器运行时的 runner 上这个 job 报 skip（Gitea runner 是 job pod，没有 docker daemon），所以
Gitea 上绿了不代表集群那一半跑过。会话进行中实例被杀、时钟跳变注入仍未测（自 v0.2 起挂着）。

## `endpoints` 扛不住重启

那个 driver 把归属放在内存里，所以重启后的网关重新轮询，重连的客户端会落在下一台 endpoint 上。`claims` 和 `workloads` 扛得住，因为 identity 写在对象本身上。

## 换了新实例，home 是空的——而客户端不一定知道 {#empty-home}

lease 只在被续期期间保证是同一个实例。`ttl` 加 `grace` 过去而期间没有连接，实例就被回收；同一个
identity 的下一次连接拿到的是新实例，home 目录是空的。在真实部署上实测过：一个自以为早已把文件推上去
的客户端，发现 `~/.hermes` 少了 1104 个文件（含 kubeconfig）、`shell` 以 126 退出、sandbox 的名字在对话
中途从 `sandbox-rckbl` 变成 `sgkkb` 再变成 `lnp8g`。

byre 没法从自己这一侧解决：过期就是机制按设计工作，而「告诉客户端这是另一个实例」的 banner 或环境变量，
只对会去读它的客户端有用。修法在客户端——每次连接都无条件重推，或者先核对一个实例令牌再信任远端。
没察觉的客户端会让构建跑进一个空目录：[构建失败、命令落在不同机器上](agent-ssh-build-failed.md)那一页就是从这个报错写起，再回到租约。

在那之前，诚实的说法是：网关只在 lease 窗口内保证实例的连续性。`ttl` 决定这个窗口多久被测一次。
把它调到 `24h` 是拿容量换连续性的有意取舍，不是修复。

文件可以活下来，进程不行。`volumes:` 给每个 identity 一个以它稳定名字命名的 claim，所以同一个
identity 的下一个 instance 重新挂上的是同一个目录，而不是空的——换密钥也保得住 home。两个代价都是真的：
那个 backend 失去热池（池里的 pod 在身份已知之前就建好了，而 pod 的卷在创建时固定），以及挂在路径
之外的东西一概不留。内存、跑着的进程、写进 `/tmp` 的东西，每次过期都会没。[路线图](roadmap.md)
记着这个是什么时候落地的、换掉了什么。

## 为什么销毁而不是挂起

上面那节把销毁讲成设计在正常工作。从 e2b 或 `kubernetes-sigs/agent-sandbox` 过来的人会问下一个问题：
既然能挂起，为什么销毁？

三种实现，各自到底能保住什么：

| 做法 | 能活下来 | 代价 |
|---|---|---|
| cgroup 冻结（pod 原地挂起） | 进程与内存——但只在节点还留着这个 pod 时 | 和调度器冲突：一次驱逐、节点 drain 或内存压力就结束了；实例被钉在那台节点上 |
| 卷持久化（`volumes:`，已实现） | 挂载路径下的文件 | 进程和内存没了；那个 backend 用不上热池 |
| CRIU checkpoint / VM 快照 | 全部 | 需要特定 runtime（CRIU、Firecracker），运维复杂度高一个量级 |

byre 实现的是中间那行，就停在这里。第一行看起来便宜，直到有节点被 drain。第三行属于跑 runtime 的
那个人，不属于一个只说 SSH 的网关。

这不是在说中间那行就够了。e2b 的 issue #2056 和 `agent-sandbox` 的 PR #2587 都记录了他们自己的
`Suspend`/`Resume` 是销毁重建，也就是他们叫「挂起」的东西会丢掉内存里的一切。如果 byre 以后真做挂起，
它必须用这些词说清自己是哪一行——而那一行如果能让进程活着，就必须在同一句话里说出节点亲和性的代价，
不能塞进脚注。

## 显式写 `grace: 0s` 就按 0 处理 {#grace-zero}

不写 `lease.grace` 才有 60 秒默认值；写了 `grace: 0s` 就是零重连窗口，断开即结束 lease 共享。`lease.pool_size: 0` 同理：它表示没有热容量。所有默认值收在[并发](handbook/concurrency.md#time-bounds)那一页的表里。

## 池空时首次连接可能抢跑 {#first-connections-race}

用 `claims` 且热池被抽干时，几个 identity 同时连接可能跑在 controller 前面：claim 已存在但 pod 还没 `Ready`，落在这个窗口里的连接会被关掉（`Connection ... closed by remote host`）。lease 照样会被创建，所以一秒后重试就成功。把 `SandboxWarmPool.replicas` 提到你预期的并发首次连接数之上可以避免这件事。[并发](handbook/concurrency.md#warm-pool)是完整的一页：还有哪些情况会在负载下关闭连接、两个池旋钮分别归谁管，以及拿不到 instance 时 `ready_timeout` 怎么给这次尝试收尾。

## 落在哪个节点不是 byre 的决定

如果你的集群里有速度差别很大的节点，一个 identity 可能落在慢节点上，并整个 lease 都待在那儿——byre 不会重新调度。在一个混合集群上实测：同一个负载在快节点上用了 1.7 秒，在慢节点上用了 10.5 秒。如果这件事对你在意，在 `SandboxTemplate` 上用 `nodeSelector` 或 `affinity`。

## 刻意不做的范围

动态 backend 均衡和多租户。任何特定于某个产品的东西属于一个集成示例，不属于网关。管理租约与后端的 Web 控制台见[运维手册](handbook/operations.md#human-status-views)；在浏览器里重新实现 SSH 仍然不做。
按 identity 计配额和计费也不在这里：那属于调度器，不属于传输层（见[并发](handbook/concurrency.md#semantics)）。

每个 identity 一个 home 目录是实现了的，但有代价。`volumes:` 给每个 identity 一个以它稳定名字命名的 claim，所以换密钥之后重新挂上的是同一个 home，而不是丢掉。它会让那个 backend 用不上热池：池里的 pod 在身份已知之前就建好了，而 pod 的卷在创建时就固定了。失去热池就是这个代价，见[路线图](roadmap.md)。

运行中的 instance 里，除这个 home 之外什么都不持久：内存、跑着的进程、挂在路径之外写的任何东西，租约结束就没了。这是租约的约定，不是疏忽。
