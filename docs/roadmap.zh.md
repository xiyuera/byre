---
title: "路线图：按价值排序的下一步计划，不承诺版本"
description: "按价值排序的下一步计划：已做、待解与刻意不做，每条都写了理由；不承诺版本号，也不保证顺序，只按价值排序，想讨论或提需求请在 issue 里说。"
---

# 路线图

按价值排序，不按工作量排序。这里没有任何一项承诺给某个版本。

下文有两条约定：

- 一条发行说明描述的是**运维现在可以依赖什么**，而不是源码里改了什么。逐提交的记录在 `CHANGELOG.md`。
- 当某个版本回答了一个设计问题时，它会点名记下该问题的 ADR。ADR 是推理过程；这一页是结果。

## 已完成（M0–M4）

骨架与 ADR、SSH 前端（session/exec/`-L`/`-R`）、带 `ttl`/`grace` 的 lease 管理器、热池、四种 provision
形态（`claims`、`workloads`、`endpoints`、`command`）、重启后的接管、`/healthz` 与 `/metrics`，以及一次
用非默认客户端 identity 完成的真集群验收。

## v0.1 —— lease 能用了（M1–M3）

- SSH 前端：publickey 认证、session/exec、`-L`、`-R`、sftp 透传。
- 带 `ttl`/`grace`/续租的 lease 管理器，以及 identity 表。
- Kubernetes backend：`claims`（由控制器交付一个）与 `workloads`（我们自己建 pod）；热池补充。
- 启动时接管存活的 instance；`/metrics` 输出真实计数器。

## v0.2 —— 别人也能用了（M4–M5）

已完成：`endpoints` backend（0.3.0 之前叫 `static`）、一次带真实客户端 identity 的端到端实跑、失败路径
测试（`docs/acceptance/2026-11-17-m5-hardening.md`），以及一份由集群暴露的两个缺陷写成的 runbook。

2026-11-17 结项：容器镜像与 `kubectl apply -k` 路径已端到端执行并记录在 `acceptance/2026-11-17-deploy.md`。
其余各处此前只是 dry-run（构建环境里没有容器运行时）；「会话进行中杀掉 instance」与「时钟跳变注入」仍未测。

## v0.3 —— 多副本（设计笔记；交付物在 v0.7 落地）

这个版本从未单独发过。它是一份针对真实瓶颈的设计笔记——真相握在一个进程手里——并列出两条出路：

1. **Lease 对象**（`coordination.k8s.io/Lease`）：每个 identity 的 lease 变成一个 Lease 对象，持有者续租，
   过期后另一个 replica 可以抢。
2. **Instance annotation + 乐观并发**：把 identity 带着 `resourceVersion` 写进 instance 的 annotation，竞争输了
   的一方用一个新 instance 重试。

两者都需要同一个前提：*客户端必须能找到持有自己 lease 的那个 replica*。笔记猜的是一个按 fingerprint 做客户端
哈希的 headless Service，或 DNS 里的一致性哈希环，并称那是代价最大的部分。

第一条出路在 v0.7 作为 ADR-0016 落地，而路由问题的答案比笔记预想的便宜：把 leader 的地址放进选举 Lease 的
`holderIdentity`，让 follower 转发原始连接即可。第二条出路是被**放弃**而不是推迟——它不需要额外对象就能扛住
网关重启，但原子性比问题要求的弱，而为同一件事准备第二套机制，就是第二个会出错的地方。

## v0.4 —— 更多基础设施

- `docker`（本地 socket，开发用）。
- 第二个 Kubernetes 集群作为容量扩展，以及跳板机后面的机器（网关穿过去拨号，identity 不变）。

这两者今天都是 `provision: command` 的材料——一个创建实例并打印其地址的程序——这正是逃生舱的意义：
新的基础设施不该要求一个新的 driver，除非它还需要一个新的**形态**。

## v0.5 —— 表可以住在集群里

在这个版本之前，每个 identity → instance 的绑定都在内存里，于是重启会让每个 identity 冷启动，并把它此前正在用
的东西留在 Running 且无人引用。`lease.store: crd` 把绑定放进 `ByreLease` 对象（ADR-0013），随之有三条性质：

- **重启是重建表，而不是冷启动。** 接管先查 store 再查实例自己怎么说，所以与 annotation 冲突的行以 store
  为准；实例已经不存在的行被丢弃。
- **删除是被 watch 的，不是轮询的。** 被带外删掉的实例在数秒内释放其 lease，而 watch 在流的末尾会重新订阅，
  而不是悄悄失聪。
- **握手成功但拒绝每一个 session 的实例会被替换。** 连续三次拒绝与端口不可达是两种不同的失败——存活检查说它
  健康，而 shell 永远开不出来——所以它被计数，实例被回收，拒绝仍然返回给调用方。

store 是选择性的，并且写入失败时降级到 annotation 恢复而不是让启动失败。这是有意的：网关是每个 profile 的
终端，一个权限配错不该把它打下来。代价是启动日志里的 `lease store kind=crd` 并不证明 store 可用；
`handbook/operations.md` 列出了什么才算。

接管也被限定为本进程所服务的那些 identity，这是一个行为变化：两个共享命名空间和热池的部署，过去可以互相偷。

## v0.6 —— 把手是稳定的，它背后的实例不是

claim 有意是一个稳定的把手——它背后的 sandbox 允许被替换——但 v0.5 在复用时只重读**名字**，从不重读它此刻
宣告的 endpoint。于是每个重连的客户端都拿到旧的 FQDN，而 `byre_lease_dead_instance_total` 一直是零：两个
identity 在 2026-11-27 掉了 28 分钟的终端，所有看板都是绿的。

`Acquire` 现在在复用路径上调用可选的 `backend.Refresher`（ADR-0015）；claims backend 重读 claim，用其当前
status 重算 endpoint，就地更新 lease 的地址。同一个 identity、同一个 lease、同一份客户端文件——只是实例换成了
新的。当时否决了「丢弃 lease」：那会重置每 identity 的 `refs` 计数与 drain 状态，并为一个客户端根本看不见的变化
逼它拆掉连接。

同一起事故还暴露了一个值得点名的度量缺口：仅凭 annotation 被接管的 lease 从未写入 store，所以
`byre_leases_unpersisted` 只统计**写失败**的，不统计**从未尝试写**的。`adopt()` 现在会把接手的东西持久化。

## v0.7 —— 多副本安全了

在这个版本之前，第二个 replica 是一个记录在案的陷阱：两个进程为同一个 identity 接管同一个对象，两个都相信自己
持有它，两个都把同一个实例交给客户端——而每个进程自己的日志看起来都对。ADR-0010 从 2026-11-17 起就记着这道
闸门（「leader 选举或 CAS，以及为什么」）；这个版本用选举那一半满足了它（ADR-0016）。

- **`ha.enabled: true` 让持有 `coordination.k8s.io` Lease 的那个进程成为唯一创建、绑定或释放实例的进程。**
  时序用的是控制面自己的，且有意不设得更紧：一次误判切主换来一个续约窗口内两个 leader，那正是这道闸门要防的
  失败。
- **follower 在 SSH 握手之前转发原始连接。** 它不解析 SSH、不解析 identity、不碰 lease——这正是它可以被随时
  丢弃的原因。leader 的地址走在选举 Lease 的 `holderIdentity` 里，所以不需要 headless Service；而在还没有公布
  leader 时，follower 拒绝连接而不是照常服务（服务就等于它是第二个写者）。
- **丢掉了 lease 只停掉进程的「领导」，不停掉进程。** 已开的会话继续在工作，新连接被转发；退出会让客户端为一个
  它们看不见的角色变动而掉线。

已知限制，就写为限制：选举协调的是分配，不是路由——一个已开的 SSH 会话留在启动它的那个 pod 上，所以重启 leader
会结束那个会话（客户端重连并重新挂到同一个实例）。leader 变更期间，连接会被拒绝最多一个 `lease_duration`。
`Store.Watch` 仍没有调用方，所以带外删掉一个 `ByreLease` 要等到下一次扫描才释放 lease，不是立刻。

两个 replica 还需要**一个共享的 host key**——`ReadWriteOnce` 卷挂不了两次——而且一次 drain 不能把两个都带走，
所以有了 `hostKey.existingSecret` 与 `PodDisruptionBudget`。

## v0.8 —— 时钟活下来了，pod 能说它属于谁，重启不再把人锁在外面

一条发行线上四个缺陷，形状相同：某种在内存里为真的东西，被当成在磁盘上或对象上也为真。

- **idle 时钟是持久的（ADR-0017）。** 它只活在内存里，而 recovery 把它初始化成「现在」，于是 `ttl` 度量的是
  「上次发布以来的时间」而不是「上次使用以来的时间」。在活集群上实测：一个空闲 4.5 天的 sandbox 对着 24h 的
  ttl，而 `byre_oldest_idle_lease_age_seconds` 等于进程自己的运行时长。`ByreLease.status.lastSeen` 现在承载
  这个时钟，recovery 从它开始。在这个字段存在之前写下的 lease 从接管时开始计时，不是从实例的创建时间——那是唯一
  诚实的下界，代价是多给一个 ttl 的宽限。
- **sandbox pod 能说出它属于谁。** claim 带着 identity；pod 带的是 SandboxTemplate 声明的那个常量，对每个
  identity 都一样。网关现在把 identity 写进 `spec.additionalPodMetadata.labels`（ADR-0018）。
- **identity 的 label 必须带命名空间。** 控制器会拒掉不带域名前缀的 label key，而且是拒掉**整条 claim**——
  `Ready=False, reason=InvalidMetadata`——所以一个很自然的 `hermes.profile: eng` 产生的是「连不上」，不是
  「label 缺失」。`-check-config` 现在在发布前按控制器的规则校验每个 label key，而
  `identities[].annotations` 之所以存在，是因为 annotation 只面对一个三域名黑名单，可以承载那个不带前缀的键。
- **CRD 字段必须在每一份 schema 里都声明。** 在 `preserveUnknownFields: false` 下 API server 会裁掉未声明的
  字段，于是 `status.lastSeen` 会被静默丢弃，`adopt` 读到零——首次部署就把活着的 lease 清掉。现在这三份副本
  （`deploy/crd/`、`charts/byre/crds/`、以及站点上那份可下载的）一旦分歧，CI 就会失败。

v0.8.7 用潜伏最久的那个收尾：**重启过的 sandbox 把它的 profile 锁在了终端外面**（ADR-0006）。`accept-new` 是
首次使用即信任——未知 host 被记录，但一个已知 host 出示**不同**的 key 时，拒绝方式与 `strict` 完全相同——而每次
pod 重启都会重新生成 host key，于是下一次拨号以 `knownhosts: key mismatch` 失败，并且一直失败。修法是区分归属
而不是放松校验：`backend.Instance.ManagedHostKey` 只由 Kubernetes backend 为它自己创建的 pod 置位，也只有在那里，
key 变了才被读作「pod 被重建了」并替换旧行。操作员手工供给的 host 仍然硬失败，因为那正是 `known_hosts` 存在的
意义。

有一件事值得明说，因为文档先把它写错了一次：**每个 identity 的持久 home 目录是已实现的。** 配置里的 `volumes:`
给每个 identity 一个以它的稳定名命名的 claim（打了 `byre.io/home` label），所以轮换密钥会重新挂上同一个 home，
而不是把它丢掉。这就排除了该 backend 使用热池的可能——池里的 pod 在知道它的 identity 之前就已创建，而 pod 的
volumes 在创建时就固定了——这是取舍，不是障碍。这一条此前一直挂在「刻意不做的」下面，里面还带着一个
`**已实现**` 的标记，而那种自相矛盾正是一个这样的页面在只有开头被维护时会积累下来的东西。

## 刻意不做的 {#deliberately-not-planned}

- Per-identity 的配额和计费。那属于调度器，不属于一个传输层。
- 在浏览器里或用一个自定义协议重实现 SSH。标准 SSH 就是那个契约。
- 文件级 lease store。一个必须熬过重启的非 Kubernetes 部署已经有两条路：即使所有 backend 都是
  `endpoints`/`command`，`lease.store: crd` 也接受 kubeconfig；`command` backend 的 `list` 在
  `annotations.byre.io/identity` 里带着归属，启动时据此 adopt（ADR-0009）。本地文件只会为项目并不
  在多个写者之间承诺的保证（ADR-0010）引入锁的规则。
- 按排空代际归批对账在途写的 `drain_epoch`。租约写已有 `expected_revision` 防陈旧写，异步写已有
  `operation_id` 轮询；幂等缓存又是单进程内存、切主即清空，加一个代际编号换不来比 revision 前置条件更强的防重保证。

## 待解，且明说是待解

- **没有容器运行时的 runner 上，e2e 闸门会跳过。** CI 在 `.github/workflows/ci.yml` 里用 `kind` 跑
  `test/e2e/k8s.sh`；Gitea runner 是没有 docker daemon 的 job pod，报 skip。闸门覆盖租约生命周期、
  活租约下被替换的 pod、必须继续拒绝换 key 的手工供给主机，以及地址不变而 host key 轮换的托管主机。
- **第二个 replica 是安全的；路由还不知道 replica 的存在。** v0.7 选出一个写者并转发新连接，但一个已开的 SSH
  会话留在启动它的那个 pod 上。`limits.md` 说明了为什么那是边界而不是缺陷。
- **「会话进行中实例被杀」与「时钟跳变注入」仍未测**（自 v0.2 起挂着）。
- **同名重启的 e2e 用的是桩 claims controller，不是真实的 Sandbox controller。** `k8s.sh` 的
  AC6-same-name 把 `status.sandbox.serviceFQDN` 钉在本机 sshd 上并轮换它的 host key，于是 byre 的
  托管轮换路径端到端跑了一遍（连上、复用同一实例、旧的 known_hosts 行被替换）。集群 controller 在重启后
  是否保持 pod 名字是它自己的契约——Sandbox controller 以 Sandbox 名命名 Pod，只删 Pod 时会以同名重建——
  不装它的话闸门断言不了。回调本身仍由单测 `hostkey_rotate_test.go` 快速覆盖。
