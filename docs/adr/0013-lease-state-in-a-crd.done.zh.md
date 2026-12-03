# ADR-0013 — lease 状态属于 CRD；内存里只放派生出来的东西

- 状态：已实现
- 日期：2026-11-20
- 决策者：维护者
- 限定：ADR-0002（每个 identity 一个活着的 lease）、ADR-0010（多 replica 前置条件）

## 实现

分几部分落地，因为对获取路径做一次整体改动，会是一个直到某个运维者的 ssh 停下才被发现的回归。

| 部分 | 内容 | 状态 |
|---|---|---|
| 1 | `ByreLease` CRD、`internal/lease/crd`（get/put/update/setPhase/delete/list/watch）、RBAC | 已落地 |
| 2 | `LeaseStore` 接口；`Acquire` 写入绑定，`Release` 删除它；失败被计数 | 已落地 |
| 3 | 启动时读取绑定，而不是依赖 annotation；接管被限制在这个进程所服务的 identity 上 | 已落地 |
| 4 | watch：一个消失的 instance 对象把它的 lease 移到 `Draining`，流结束时重新建立订阅 | 已落地 |
| 5 | 连接级的降级：一个能应答握手却拒绝每个 session 的 instance，在连续三次拒绝之后被替换 | 已落地 |

第 1–2 部分本身不改变任何行为：没有配置 store 时，管理器把表留在内存里，而对 `endpoints` 和 `command` 这仍是正确的模式——它们什么都不 provision，所以没有东西需要第二个 replica 去共识。

**第 3 部分才是止住那个反复事故的部分。** 写本 ADR 时它排在 watch 之后；现在它排在前面，因为反复发生的失败不是「对象被删了」，而是「进程重启了并忘掉了一切」。

## 本 ADR 没有预见的第二种失败模式

上面的背景描述的是一个被**删除**的 instance。实践里更常见的形状是一个**还在，但已经不可用**的 instance：

```
container OOM-killed and restarted
→ the object is untouched: the pod is still Running, the claim still exists
→ no Deleted event, and Alive()'s GET answers "it is still there"
→ sshd inside the container refuses new sessions until it is ready again
→ every reconnect is handed an instance that answers "session open refused by peer"
```

第 4 部分的 watch 和 `Alive()` 都抓不到这件事：两者问的都是**对象**，而对象是好的。坏掉的是可达性。唯一携带这个信息的信号就是连接本身，这就是第 5 部分存在的原因：

> 在同一个 instance 上、一个有界的窗口内，连续 N 次 session 打开失败之后，把这个 instance 当作不可用：丢掉 lease 并 provision 一个替代。N 和窗口是配置，计数器在任何一次成功 session 时归零。

这个阈值比看起来更重要：太激进，一次短暂的网络抖动就会毁掉客户端的文件；太迟钝，运维者要等过一个以小时计的 ttl。它的默认值应该是「明显坏了」，而不是「稍慢」。

**值得说出来的普遍教训，因为它会再出现：** lease 是关于*可用性*的声明，不是关于*存在性*的。这个代码库里每一个问「对象存在吗」的检查，回答的都是一个比真正要紧的那个问题严格更弱的问题。

---

**第 5 部分是怎么落地的，以及它与上面草图的不同。** 阈值是一个连续计数，而不是时间窗口内的计数：streak 按 instance 记，任何一次成功 session 都清零，instance 在 `UnusableThreshold`（3）时被丢弃。事实证明窗口并不需要——一次成功 session 就是让更早的计数失去意义的事件，所以一次正在恢复的抖动会自己清零，而一次不恢复的抖动会自己走到阈值。

信号来自一个探针：拨号之后打开一个 session 并立刻关闭它。它必须发生在那儿，因为 `ssh.Dial` 停在认证，而应答认证恰恰是一个重启过的 container 仍然会做的事。

实现有两项这个草图没有预见的约束：

- **探针失败不得拒绝连接。** 客户端可能在做端口转发，那根本不需要 session（`direct-tcpip` 走另一条路径拼接）。替它拒绝会打断一类从未受影响的客户端。探针只计数；连接继续。
- **丢弃时 provision 出来的替代物本身不被探测。** 一个同样拒绝的替代物被交给客户端，它就按没有这一切时的方式失败。连它也探测，意味着在一次重试里套一次探针，而这次重试又在一次连接尝试里，只为了覆盖一个「客户端下一次尝试反正会对一个新 instance 从零开始计数」的情形。

## 背景

「谁持有哪个 instance」的真相活在两个地方：一张进程内的表（`internal/lease`、`byIdentity`）和 instance 对象上的 `byre.io/identity` annotation。`Adopt` 在启动时通过列出带 annotation 的对象并重建这张表来对账。

那次对账是一个只在启动时发生的补偿，而它是让这两份拷贝保持诚实的唯一东西。在稳态下，没有一条通道从「对象不在了」通向「表还指着它」。`Alive()` 是唯一的防线，而它只在特定路径上跑。

**观测到的失败（2026-11-20）。** 一个运维者删除 sandbox 以强制重新调度。claim 和 pod 一起消失了，没有留下任何中间状态给 `Alive()` 抓。表保留了那些死地址，于是**每一条**新连接都被拨向一个已经不存在的东西：

```
Session open refused by peer
Connection to byre.byre-system.svc.cluster.local closed by remote host
```

部署里每一个走 ssh 的工具都失败了——包括运维者用来诊断它的那个——而网关进程本身是健康的，它的看板工具一直能用。唯一的恢复手段是 `kubectl rollout restart deploy/byre`：杀掉进程以清空这张表。

TTL 在这里没用。`Reap` 走的是内存里的表，所以一个 instance 已经不在了的行仍然是一行；只有在它的空闲时钟过期时才被 reap 掉，而一个不断被重试的条目看起来一直是活跃的。

**观测到的失败 2（同一天，同一根因）。** 一个 identity 有两个 Hermes session。Hermes 每个环境开*两条* TCP 连接——一条用于命令（携带 `SendEnv` 变量），一条通过普通 socket 做 `scp`/同步。在 lease 模型里每条连接都是对一个 instance 的认领，而唯一的仲裁者是某一个进程里的内存表。同步连接被 bind 到了与命令连接不同的 instance 上，于是凭据和大多数 skill 被写进了一个没人在看的 sandbox，而终端的那个 sandbox 什么都没有：

```
~/.hermes/skills:        4 files   (361 expected)
~/.hermes/credentials:   absent
```

那条路径上没有任何东西是随机的：它与失败 1 是同一个缺陷，只是从另一面看。绑定不在两个读者都能看到的地方，所以同一个 identity 的两次获取可以各执一词。绑定在一份 CR 里时，第二次获取要么读到第一次的条目，要么在 `resourceVersion` 竞争里输掉然后重读它；不存在双方都以为自己赢了的窗口。

## 决策

1. **绑定状态移到一个 `ByreLease` 自定义资源。** `spec` 携带每一个读者都必须同意的事实：`identity`、稳定的 `name`、`backend`、`instance`、`instanceUID`。`status.phase` 携带 `Leased | Draining`。API server 是真相；进程内的表变成缓存。

2. **只有绑定被持久化。** 其他一切留在内存里，因为它是派生的或本地的，而不是共享的：

   | 状态 | 位置 | 为什么 |
   |---|---|---|
   | identity → instance 的绑定，`instanceUID` | CR spec | 重启、副本和外部观察者必须一致 |
   | `phase` | CR status | 仲裁；也是「instance 没了、行陈旧了」唯一可见的方式 |
   | 连接数 `refs` | 内存 | 按定义是进程本地的；两个副本各数各的 |
   | 空闲时钟 `lastSeen` | 内存 | 重启后保守地重算 |
   | 池的热/在途 | 内存 | 纯粹的本地调度状态 |
   | metrics 计数器 | 内存 | 丢掉它们没有代价 |

   结果是**热路径完全不写 API**：`KeepAlive` 只碰内存，而 `acquire` / `release` 是唯一的写者。刻意没有「每 30s flush 一次 lastSeen」的机制——那只有在 `lastSeen` 被持久化时才需要，而它没有。

3. **`Adopt` 被降级成迁移工具。** 它存在的意义是把已有的 `byre.io/identity` annotation 一次性折叠进 CR，之后就可以删掉。启动变成 `List` 这些 lease；没有「重建这张表」这一步。

4. **watch 关掉这个失败模式。** instance 对象上的一个 `Deleted` 事件把它的 lease 移到 `Draining`，这正是让 2026-11-20 那串事变得不可能的东西：没有任何路径依赖于有人在正确时刻调用 `Alive()`。

## 后果

- **多副本变得可能。** `resourceVersion` 是一种 compare-and-swap，是 ADR-0010 在 `replicas: 2` 之前要求的两种机制之一。另一种（leader election）不需要。
- **新的 API 面**：一个 CRD、它的 RBAC，以及一次迁移。仓库长出一个 `api/` package，部署需要在目标 namespace 上有 `leases` 权限。
- **多一个需要保持一致的对象**：删除一个 lease 不得留下孤儿 instance，删除一个 instance 不得留下一个 `Leased` 的 lease。两个方向都需要一个 controller 循环或者读取时的对账。
- **做错的代价更低。** 一个陈旧的 CR 用 `kubectl get` 就能看见，这是内存表从来不具备的调试面。

## 考虑过的备选方案

**只用 informer（不上 CRD）。** watch instance 对象，在 `Deleted` 时丢掉表行。这用大约 100 行、不新增 API 就修好了观测到的失败。它不解决重启（仍然靠 `Adopt`），不给第二个 replica 任何可读的东西，并且留下两份真相。如果 CRD 被推迟，这值得先做，但它是架构上的补丁，而不是对它的纠正。

**Redis（或其他外部存储）。** 能用，但引入一个项目本来不需要的依赖，并重新实现 API server 已经提供的 CAS。只有当 lease 必须比它所描述的集群活得更久时才合理，而这里不是这种情况。

**把 `lastSeen` 也存进 CR。** 否决：它把每一次 SSH 活动变成一次 API 写，而那是唯一会让这个设计比现状更糟的成本。

## 实现状态

分部表在本文件顶部。这里该写的是状态列说不出来的东西：每一部分实际交付了哪条验收判据，以及其中哪些仍然没人能检查。

顶部那张表的每一部分都已实现并在生产里运行：`lease.store: crd` 配 `lease.namespace: hermes` 自 2026-11-24 起就是活配置，而 CRD（`byreleases.byre.io`）正是承载绑定表的东西。每条验收判据靠的是什么，以及它的边界在哪：

1. 删除由一个 **watch** 察觉，而不是靠重启：informer 在对象消失时丢掉这一行，而复用路径在把 instance 交还之前重读 CR。在一个临时 namespace 里删掉一个活跃 lease 背后的 `Sandbox` 并从同一 identity 重连，验证过。
2. compare-and-swap 有单元测试，而一个两副本的部署（在 `Lease` 上做 leader election，follower 按 ADR-0016 转发）在临时 namespace 里配 `lease.store=crd` 达到了 **2/2 Ready**。那场具体的「两条并发连接，输家看到 409」竞争没有在那个部署上重放过——单元测试在 fake client 上覆盖它，而 fake client 无法拒绝一次陈旧的写入。生产仍然跑单副本，所以这条判据是设计 + 单元测试，而不是实地观测，而且它会一直如此，直到因为别的原因真的部署第二个副本。
3. 和 4. 今天就可以检查，且已经对着活部署检查过。

### 第 3 部分不得不补上的边界

接管从来不是按归属者限定范围的：`List` 返回凭据能看到的每一个带 annotation 的 instance。在恢复场景下这变得致命，因为一个被恢复的 lease 就是 reaper 最终会在 ttl 到期时释放的 lease。在真集群上构建第 3 部分时，用的凭据能看见一个活的部署，这就足以让那个部署的 instance 被释放——它们是临时的，所以没有丢掉持久的东西，而那是运气，不是设计。

`Manager` 现在接收它所服务的 identity 集合，拒绝接管其他任何东西，也拒绝为它不服务的 identity 删除行。测试覆盖接管路径、恢复路径，以及——最要紧的那个——一个外来的 instance 能活过一整个 ttl 而不被释放，因为接管与销毁之间隔着一个定时器，而一个停在「它没有被接管」的测试会在 instance 消失时照样通过。

这是一条更普遍的规则的实例：**「我能看见的对象」不是「我拥有的对象」**，而任何对列出来的对象做破坏性动作的代码都需要把这一区分显式化，因为凭据决定什么是可见的，配置决定什么是你的，而它们不是同一个集合。

## 验收

机器可判，按顺序：

1. 删掉一个活跃 lease 背后的 `Sandbox` 对象 → **不重启 byre**，该 identity 的下一条连接在 `ttl` 内获得一个新的 instance。
2. 跑两个副本 → 一个 identity 的两条并发连接永远不会收到两个 instance（输家看到 409 并重读）。
3. `kubectl get byreleases -l app.kubernetes.io/managed-by=byre` 的数量等于 instance 数，且没有重复的 `spec.identity`。
4. `byre_leases_adopted` 从 `/metrics` 里消失（没有什么可接管），而 `byre_lease_dead_instance_total` 在 (1) 的删除过程中保持 0。
