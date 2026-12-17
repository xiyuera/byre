---
title: "并发与容量：没有队列，只有热池在管"
description: "byre 不排队也不重试：拥塞时连接为什么被关掉、热池该怎么设大小、轮询就绪背后的 Kubernetes API 配额，附按症状查的对照表。"
---

# 并发

byre 只负责分配，不负责调度。这一页把「很多客户端同时来」时会发生的事收在一起：没有队列、没有并发上限、没有重试，以及为什么只有热池能改变结果。[限制](../limits.md)写的是承诺，这一页讲承诺背后的行为。

## 没人排队：无队列、无并发上限、无重试 {#semantics}

一条连接按公钥完成认证，映射到 identity，然后交给这个 identity 的 backend。前面没有队列，网关也不限制同时服务多少条连接。造不出 instance 时，网关记一行 `no instance for identity` 就把连接关掉（`internal/sshfront/server.go:329-332`、`:369-374`）。客户端看到的是 `Connection to <host> closed by remote host`，`byre-cli` 退出码 125。下一次尝试由客户端发起。

「不重试」说的是客户端的那次请求：acquire 失败不会重放，也不会循环。网关内部有两处有界的修补，不算例外：lease 已经持有的 instance 消失时，`provisionReplacement` 会在同一条连接里重试「获取并拨号」一次——注释写的是「One retry, not a loop」（`internal/sshfront/server.go:423-431`）；与另一个 replica 抢绑定也会重试固定次数。这两处修的都是网关已经持着的 lease，没有把哪个请求跑两遍。同一个 identity 的两条连接也不会抢着建出两个 instance：第二条会等第一条的 acquire 结束，再重新读表（`internal/lease/manager.go:501-511`）。

按 identity 计配额和计费属于调度器，不属于传输层（见[路线图](../roadmap.md#deliberately-not-planned)）；网关每个 identity 给一个 instance，除了 lease 表之外不按 identity 记别的账。

```mermaid
flowchart TD
    A["客户端连上来，公钥已认出"] --> C{"这个 identity 有 lease 吗？"}
    C -->|"有"| D["拨号到 instance"]
    C -->|"没有"| E{"热池里有 instance 吗？"}
    E -->|"有"| F["把它绑定到这个 identity"]
    E -->|"没有"| G["让 backend 现场建一个"]
    F --> D
    G -->|"拿到了"| D
    G -->|"出错，或 ready_timeout"| X["连接被关闭"]
    D -->|"应答了"| H["session 打开"]
    D -->|"出错"| X
```

## 热池是唯一的容量控制 {#warm-pool}

用 `claims` 或 `workloads` 时，每个 instance 都是一个真实的 pod，而热池是唯一「客户端还没开口、容量就已经在那儿」的地方。有两个旋钮，分属两层：

| 旋钮 | 归谁 | 管什么 |
|---|---|---|
| `lease.pool_size`（默认 `2`） | 网关 | 网关自己的热池在每个实现了 `Create` 的 backend 上留几个热 instance——只有 `claims` 和 `workloads` 有。`endpoints` 和 `command` 没有热池；`pool_size: 0` 就是没有热容量，按写的生效（`internal/config/config.go:207-212`、`internal/lease/pool.go:45-48`）。 |
| `SandboxWarmPool.replicas` | sandbox controller | 预先建好、供 claim 绑定的 pod 数。byre 只报池子的名字：`provider.warm_pool` 会作为 `warmPoolRef` 写进它创建的每个 claim（`internal/backend/kubernetes.go:1064-1068`）。 |

网关的 checkout 先从热列表里取；列表空了也不排队，而是让 driver 现场建一个（新建 pod，或者对着热池新建一个 claim），代价是冷启动，最长等到 `provider.ready_timeout`。checkout 之后热池在后台补满，不在 checkout 进行中补（`internal/lease/manager.go:608-610`）；warmer 每 15 秒跑一次。

把 `SandboxWarmPool.replicas` 设得高于你预期的并发首连数。池被抽干时，并发首连会跟 controller 赛跑：claim 已经存在而 pod 还没 `Ready`，落在这个窗口里的连接会被关掉；lease 照样建好了，一秒后重试就能成功。[限制](../limits.md#first-connections-race)记着这场赛跑；热 pod 是叠在已租 pod 之上的，所以按总量来设，别只按稳态来设（见 [Kubernetes](../getting-started/kubernetes.md#sizing)）。

## 轮询背后的 Kubernetes API 配额 {#api-budget}

client-go 默认的客户端限流器是 5 QPS、突发 10，byre 没有改它。每一次就绪轮询都是对 API server 的一次 GET，都从这份配额里扣。两个轮询的间隔是这样定的：

| 轮询 | 间隔 | 出处 |
|---|---|---|
| `waitForPod`（`workloads`） | 1 秒 | `internal/backend/kubernetes.go:975-979` |
| `waitForClaim`（`claims`） | 250 毫秒 | `internal/backend/kubernetes.go:1151-1153` |

`waitForPod` 用 1 秒而不是 250 毫秒：每秒四次轮询会把配额用光，紧接着 create 之后的 acquire 拿不到令牌，报 `rate: Wait(n=1) would exceed context deadline`——一个实际上是自造的限流、看上去却像 provision 超时的失败（`internal/backend/kubernetes.go:975-978`）。两个轮询都以 `provider.ready_timeout` 为上限。这份配额是网关进程在并发 acquire 之间共享的：同时冷启动几个，合起来就比一个轮询得更快。热容量正是让 acquire 避开「建完再轮询」这条路的办法。

## 时间边界 {#time-bounds}

下面每个数只约束一个阶段。一次 acquire 最多等 `provider.ready_timeout`，不是各行相加。

| 设置 | 默认值 | 约束什么 | 出处 |
|---|---|---|---|
| `provider.ready_timeout` | 120 秒 | 一次 acquire 等 pod 或 claim 应答；超时后为这次尝试建的对象被删掉，acquire 失败 | `internal/config/config.go:44`、`:493-495`；`internal/backend/kubernetes.go:769-773`、`:1052-1056` |
| `lease.ttl` | 360 秒 | 多长的空闲之后 lease 被回收 | `internal/config/config.go:39`、`:456-458` |
| `lease.grace` | 60 秒 | 断开后的额外窗口；显式写 `grace: 0s` 就按 0 处理 | `internal/config/config.go:40`、`:459-461` |
| `lease.pool_size` | 2 | 每个启用热池的 backend 留几个热 instance（`0` 表示不留） | `internal/config/config.go:41`、`:481-484` |
| `command.timeout` | 120 秒 | `command` provisioner 的一次运行 | `internal/config/config.go:43`、`:496-498` |
| reaper 间隔 | 30 秒 | 多久收一次过期 lease，所以空闲 lease 可能比 `ttl + grace` 多活一个 tick | `cmd/byre/main.go:182` |
| warmer 间隔 | 15 秒 | 没有 checkout 时多久补一次不足的热池 | `cmd/byre/main.go:185`、`internal/lease/pool.go:83` |
| 拨号与到 instance 的 SSH 握手 | 各 15 秒 | 每次拨号尝试里这两步各 15 秒 | `internal/sshfront/server.go:522-524` |
| SSH banner 探针 | 2 秒 | `probeAddr` 里的拨号超时与 banner 读取 | `internal/backend/kubernetes.go:1114-1118` |

按默认值，一个空闲 lease 在 `ttl` + `grace` = 420 秒之后被回收，再加上最多一个 30 秒的 reaper tick；这些可调项的表格在[运维](operations.md#tunables)。

## 症状对照 {#symptoms}

| 你看到的 | 发生了什么 | 能做什么 |
|---|---|---|
| 网关日志里的 `no capacity` | 固定容量的 backend 没有东西可发了：`endpoints` 的每台主机都被租走（`internal/backend/static.go:87`），或者 driver 返回了 `ErrNoCapacity`（`internal/backend/backend.go:179-180`）。连接被关；`byre-cli` 退出码 125。 | 往列表里加主机，或者换到能按需创建的 `claims`/`workloads`；也可以等某个 lease 空闲过期（`ttl` + `grace`）。 |
| `Connection to … closed by remote host`（rc 255） | 网关认证完公钥就关了连接：acquire 失败（上面或下面的任何一条原因），或者拨号失败（`cannot reach instance`）。热池被抽干时的抢跑也是这个样子。 | 看紧挨着它的那一行网关日志：`no instance for identity` 带着 acquire 的错误，`cannot reach instance` 说明 instance 没应答。刚抽干热池的话，一秒后重试。 |
| 连接挂起 `ready_timeout` 之后关闭 | backend 在时限内造不出就绪的 instance；这次尝试建的 claim 或 pod 被删掉（`internal/backend/kubernetes.go:769-773`、`:1052-1056`），下一次从头来。 | `kubectl get pods,sandboxclaims -n <ns>`：`ImagePullBackOff`、缺 template、配额都会在这里露出来；写 identity annotation 时吃 403 则在网关日志里。冷镜像可能需要 120 秒以上，把 `provider.ready_timeout` 调大（starter kit 用的是 180 秒）。 |
| `rate: Wait(n=1) would exceed context deadline` | client-go 的限流器（5 QPS / 突发 10）在轮询的 context deadline 之前没令牌了；日志里它包在 `wait for pod <name>:` 或 `wait for <resource> <name> (endpoint field …):` 后面。 | 这是网关自己的 API 配额，不是镜像慢。同时进行的冷 provision 少一些，或者用热容量盖住并发，让 acquire 从池里取而不是建完再轮询。 |

各形态自己的失败行为在 [backend 详解](backends.md#failure-behaviour-by-shape)，客户端侧的排查在[排错](troubleshooting.md)；两处都不重复这张表的数字。

## 要排队怎么办 {#queueing}

byre 不会长出队列来。[byre exec](../byre-exec.md) 给过客户端那边的理由：有了队列就要回答「我的任务还要等多久」、优先级和取消，那是任务调度器，不是租约。把重试、背压和优先级放在发起连接的那层程序里；或者把热池设大，让实际使用里没人需要等。
