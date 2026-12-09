---
title: "后端：给 agent 一个沙箱的四种方式"
description: byre 支持的四种 provision 形态——endpoints、workloads、claims 和 command——以及怎么判断你的主机适合哪一种。
---

# 选一个 backend

byre 从不自己创建 instance。它向一个 **backend** 要一个 instance，拿回一条 `{id, addr, user, key}` 记录，所以*通过 SSH 到达*一个 instance 的所有环节都是共用的。backend 拿到一个 instance 有四种方式。

```mermaid
flowchart LR
    B[byre] --> E["endpoints<br/>一张固定列表"]
    B --> W["workloads<br/>从镜像起 pod"]
    B --> C["claims<br/>CRD 热池"]
    B --> K["command<br/>你自己的程序"]
    E --> I["{id, addr, user, key}"]
    W --> I
    C --> I
    K --> I
    I --> S["ssh 到 instance"]
```

| 形态 | instance 是…… | 扛得住网关重启 | 需要集群 | 在集群上验过 |
|---|---|---|---|---|
| `endpoints` | 你写的一张列表里的一条 | **否**——分配关系在内存里 | 否 | 否 |
| `workloads` | 从镜像建出的一个 pod | 是（identity 写在 pod 上） | 是 | 否 |
| `claims` | 针对 `SandboxTemplate` + `SandboxWarmPool` 的一条 claim | 是（identity 写在 claim 上） | 是 | **是** |
| `command` | 你的程序返回什么就是什么 | 取决于你 `list` 的输出 | 否 | 否 |

**已经有机器的话，就从 `endpoints` 开始。** 这是通向一个能用的网关最短的路，也不需要集群。代价是重启会忘掉哪个 identity 占着哪台主机，于是重连的客户端可能落到别处——而这恰恰是这个项目存在的唯一理由。实验室里无所谓，对做多步工作的 agent 就是错的。

**`claims` 是这个项目为之而生的形态。** 它也是唯一有集群实跑记录的。热容量意味着第一条连接很快，而 identity 活在 claim 上，所以重启后的网关会重新接管存活的 lease，而不是发出新的 sandbox。端到端的配方见 [Kubernetes](kubernetes.md)。

**`command` 是逃生口。** 四个程序——`acquire`、`release`、`list`，以及可选的 `env`——任何语言都行。只要能把一个 endpoint 打印出来，就能当 backend，Docker 那个变体就是这么在没有集群的情况下工作的：`examples/docker-sandbox/` 用 shell 脚本驱动容器。

有一条会咬人的规则：**`acquire` 和 `list` 必须对 identity annotation 的说法一致。** `acquire` 把 identity 打印到 instance 上；`list` 必须把它报回来，否则重启时什么都接管不到，instance 被列出来却永远匹配不上重连的客户端。一边打印、另一边不打，是做出一个「能用，直到第一次重启」的 backend 最常见的方式。

## 完整字段参考

每种形态的每个字段、各自使用的 readiness 规则，以及 `command` 的精确约定，都在 [Backend 详解](../handbook/backends.md) 里。这一页只讲「我该选哪个」。
