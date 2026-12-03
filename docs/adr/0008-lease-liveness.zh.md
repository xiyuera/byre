# ADR-0008 — instance 一消失，lease 立刻失效

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者

## 背景

2026-11-17，14:24 到 14:26 之间，每个指向网关的 profile 都看到了同一串东西：`Session open refused` → instance 端口上的 `connection refused` → 然后是 DNS 失败。一开始怪的是迁移窗口。它不是原因，只是让这个缺陷变得可见。

缺陷在 lease 里：**一个 lease 活过了它所命名的那个对象。**

1. `(*Manager).Acquire` 的复用分支做了 `refs++`、`LastSeen = now` 然后返回那条记录。没有存活检查，没有重新 list，没有探针。
2. `(*Server).handleConn` 拨 `entry.Instance`；失败时它记下 `cannot reach instance` 然后关掉客户端。它没有丢弃 lease，没有标记它，没有重新 acquire。
3. 失效只发生在 `Reap` 里，也就是 `ttl + grace` 时——默认六分多钟。

于是一个 pod 被删除后的七分钟里，来自那个 identity 的每一次重连都被转发到一个已经不存在的地址。客户端唯一的证据是一条被关掉的连接：它看不到网关在拨一个坟墓。

在接管时，对象上也没有任何东西能回答这个问题。一个被删除的对象不会被 `List` 返回，所以它曾经被 annotation 成什么，就是干脆不存在。**不存在必须由一个正向查询来确立，而不是把一个记住的值和一个列出来的值做比较。**

## 决策

### 1. lease 的每一次复用都对着 backend 检查

`backend.Liveness` 是一个新的可选接口：

```go
Alive(ctx context.Context, in Instance) error
```

- `nil` —— instance 存在；
- 包着 `backend.ErrInstanceGone` 的错误 —— 它确定已经不在了（被删除，或正在终止）；
- 任何其他错误 —— 答案是未知。

Kubernetes driver 用**对对象名字的一次 `Get`** 实现它，受 `defaultLivenessTimeout`（2 s）限制。检查跑在 `Acquire` 的复用路径上，不是定时器上：要被关掉的窗口恰好是一条连接，而定时器只会用更短的延迟重现这个缺陷。

三种结果被刻意区别对待：

| 结果 | 动作 | 为什么 |
|---|---|---|
| 活着 | 复用这个 lease | 普通情况 |
| 不在了 | 丢掉这条记录，计 `byre_lease_dead_instance_total`，provision 一个替代 | 客户端需要一个 instance，不是一个错误 |
| 未知 | 保留 lease，计 `byre_lease_liveness_errors_total`，记日志 | 一次 apiserver 抖动不该让客户端丢掉它的文件 |

### 2. 拨号失败要被分类，而不只是记日志

`handleConn` 不再在第一次拨号错误时就关掉客户端。`Manager.DiscardIfGone` 问 driver 那个对象还在不在：

- **不在了** → 丢掉这条记录，并在*同一次连接尝试内* acquire 并拨一个替代。如果替代可达，客户端的 session 就在它上面打开，客户端根本看不到错误。只重试一次，不是循环。
- **活着** → 保留 lease（客户端自己的 instance 是完好的；替换它等于丢掉它有权拥有的状态），这次尝试计为 `byre_lease_unreachable_total`，客户端照旧被断开。

这个区分由 backend 做，不是靠匹配错误字符串：一个 `ECONNREFUSED` 在 socket 层两种情况下意思一样，对用户却是两回事。

### 3. 回答不了的 driver 保持不变

`endpoints`（一张固定主机列表）和 `command`（一个外部 provisioner）没有对象可问。它们不实现 `Liveness`，所以它们的 lease 行为与之前完全一样。这是刻意的：给它们发明一套存活概念（一次 TCP 连接、一次命令调用）会是另一个有它自己失败模式的决定，而这次事故与它们无关。

## 为什么这不是 UID annotation 的延伸

这段代码后来在 keypod 侧的一个变体加了一个 `keypod.io/uid` annotation，值得讲清楚为什么那是一个不同的机制、并不取代这一个。

UID annotation 回答的是：*「这个名字背后的对象被另一个对象替换了」*。它读的是 `List` 返回的对象的 annotation，在接管时比较。它在两种情况下是沉默的：

- 对象**不在了**：什么都不返回，于是没有 annotation 可比较，也没有 UID 可对不上；
- 对象不在了**而且名字没有被重用**：这次事故的情况。

annotation 在写入时记录一个事实。本 ADR 在读取时向 API server 要一个事实。两者回答的是不同的问题——「这还是之前那个对象吗？」对「到底有没有一个对象？」——而当答案是「没有」时，只有第二个能被回答。

因此本 ADR 不给 `backend.Instance` 加 UID 字段，也不加自己的 annotation。如果以后想要名字替换检测，它应该叠加在这个检查之上（一次 UID 不匹配会是又多一个 `gone` 的理由），而不是取代它。

## 为什么不在热路径上做完整的 `List`

问题恰好只关于一个对象，而重连路径正是必须保持廉价的那条：热池存在的意义就是把三十秒的冷启动变成三百毫秒的连接。每次重连做一次 namespace 范围的 `List` 会：

- 花的时间与 namespace 里的 instance 数成正比，而不是与被检查的那一个 lease 成正比；
- 返回每个对象的 body，而想要的答案只是一个布尔值；
- 把一件按客户端发生的事件变成随同时重连的客户端数增长的 API 负载——那正是事故发生时的情形，也正是这个检查最要紧的时刻。

对名字做一次 `Get` 对 API server 是 O(1)，常见情况下由它的 watch cache 服务，且只为一个对象作答。如果重连带来的 API QPS 真的成了瓶颈，下一步是一个带本地索引的共享 informer（状态、list+watch 的 RBAC、启动预热），而不是每条连接一次 list。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 更短的 `ttl` / `grace` | 失败窗口必须是零，而不是更小；而且 TTL 同时也在约束*合法的*重连，缩短它等于为了修一个死掉的 session 而毁掉能用的 session |
| 现在就上 informer/watch cache | 正确，但它引入了状态、第二个真相来源和一个预热阶段；每次重连一次 `Get` 的实测成本还不足以证明它（什么时候会证明，见上） |
| `ownerReferences` | 在 ADR-0007 §3 里已被否决：一次滚动会级联删除被租用的 instance，垃圾回收删除时不带理由，而归属方向是反的 |
| 依靠就绪探针 | ADR-0005 的探针回答的是「现在能拨通吗」，在 acquire 时；它回答不了「十分钟后它还在吗」 |
| 探地址而不是探对象 | 对着一个死 pod 的 IP 做 TCP 探针，正是已经失败过的做法；它也无法区分「不在了」和「不应答」 |

## 本 ADR 不做的事

- **没有 leader election，也没有 CAS 重试。** ADR-0007 对 `replicas: 2` 的闸门不变：每个 lease 表一个写者仍然是一个前提假设，这里新增的计数器是 per process 的。
- **没有客户端可见的错误消息。** `golang.org/x/crypto/ssh` 不暴露服务端发送 `SSH_MSG_DISCONNECT` 的 API，所以一个必须关闭连接的网关只能关闭它。改进在于它是在试过替代*之后*才关：客户端要么在一个新 instance 上拿到 session，要么为一个真正不可用的 instance 吃到一次断开——而不是七分钟里每次重连都吃一次。

## 后果

- 每个 identity 的每次重连多一次 `Get`。受 2 s 限制，超时产生的是「未知」，永远不是「不在了」。
- 正在终止的对象被当作不在了，所以客户端在进程消失之前、而不是之后被重新安置。
- 一个不可达的 apiserver 会保留 lease（朝保留状态的方向 fail-open），并体现为 `byre_lease_liveness_errors_total`。
- 三个计数器让这个事件可读：`byre_lease_dead_instance_total`、`byre_lease_liveness_errors_total`、`byre_lease_unreachable_total`。
- 回归测试建立在一个 fake clientset 上，它会删除一个真实的 pod 对象，其中一个断言客户端的 session 由替代 instance 服务。把这个检查改成 no-op，它们就会变红。
