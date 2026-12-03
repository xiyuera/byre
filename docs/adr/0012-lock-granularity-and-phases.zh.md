# ADR-0012 — lease 表只短暂加锁，而一行会说明它在哪个阶段

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者
- 更正：上一版 `docs/architecture.md` §3 所描述的实现

## 背景

`internal/lease/manager.go` 里的两个缺陷是在这个决定之前实测出来的，不是怀疑出来的：

1. `Acquire` 在两次 backend 往返（`drv.Acquire`，以及对池中的 instance 还有 `binder.Bind`）期间一直持有管理器的唯一 mutex。一个让某个 identity 的 `Acquire` 花 500ms 的探针，测出对*另一个* identity 的 `Lookup` 花了 **379ms**，而其他每个方法（`KeepAlive`、`ReleaseConn`、`Stats`、`Reap`、`/metrics`）都被阻塞了同样长。冷启动恰好就是这些调用很慢的时候，所以「网关在启动期间不可用」是常态，不是意外。
2. `Reap` 在锁内删掉表里的行，解锁后才调用 `drv.Release`。在这个窗口里，行没了，但 instance 在 backend 那边仍然属于这个 identity，于是一次重连被发下了同一个 instance——而随后那次 release 把它销毁了。一个探针复现了两个 identity 共享一个 instance（`inst-1`，`owner=map[]`）。

两者都是生命周期问题：「行存在」、「instance 存在」和「backend 同意它归谁」是三个事实，而一次 backend 调用会在时间上把它们分开。

## 决策

**一把 mutex，只在更新 map 和字段时持有。每一次 backend 调用都发生在它之外。** 行携带自己所在的阶段，而一个正在过渡的行是别的 goroutine 会去等的东西，而不是越过它看：

| 阶段 | 含义 | 同一 identity 的 `Acquire` | `Lookup`/`Stats` |
|---|---|---|---|
| `pending` | 正在为这个 identity 创建一个 instance | 等结果，然后重读这张表 | 不是 lease：`nil` / 不计数 |
| `leased` | 可用、可引用 | 加入它（`refs++`） | 可见 |
| `draining` | backend 正在销毁这个 instance | 等拆除结束，然后创建一个新的 | 不是 lease |

- `Acquire` 在调用 backend *之前*就装上 `pending` 行（refs 在完成时记录），于是同一 identity 的第二条连接会加入这次进行中的创建，而不是创建第二个 instance。等待发生在一个每行的 channel（`done`）上，从不发生在管理器的 mutex 上。
- `Reap` 在锁内把过期的行标成 `draining`，在锁外释放。以前会被发下那个垂死 instance 的重连，现在等一次 backend 调用，拿到一个新的。
- 每一条销毁 instance 的路径——reap、invalidate、一次失败的 `Acquire`、一次接管丢弃——都**只在表仍然指向那一行本身时**才删掉这一行，于是一次 release 永远不会删掉一个在它进行期间被创建出来的 lease。`backend.Static` 已经对它自己的归属表用了同一条规则（`Release` 只清除它记录过的那个持有者）。
- `Manager.Invalidate` 是给「已经知道 instance 不可用」的调用方用的钝器：它不问 backend 就丢掉这一行。拨号路径改用更窄的 `DiscardIfGone`（ADR-0008）：一次被拒绝的连接可能意味着对象被删了*或者*它卡住了，只有前者才构成替换客户端仍然有权拥有的 instance 的理由。因此 `Invalidate` 是一个有测试、但在两处改动相遇之后没有生产调用方的 API；前端的选择是更窄的那个。
- 复用路径上的存活探针也是一次 backend 读取，所以它出于与 `Acquire` 相同的原因跑在锁外：为一个 identity 服务的慢 apiserver 不得卡住 `Lookup`、`KeepAlive`、`Stats`、`ReleaseConn` 或另一个 identity 的 `Acquire`。

## 考虑过的备选方案

**Per-identity 的桶锁。** 这是 `architecture.md` 承诺过的东西。否决，因为它需要一个带引用计数的锁 registry（为了无竞态地移除它们），会留下两套需要保持一致的结构，而且仍然让 reap/invalidate 的窗口开着——只要锁一放，行就又能被复用，除非行本身也携带一个阶段。阶段才是修好不变量的那一半；锁的粒度只修延迟。有了 `pending` 行，全局 mutex 只为一次 map 写入和几次字段更新而持有，实测的 379ms 变成了微秒。

**用乐观重读代替阶段。**（「先 Release，再看有没有人拿走它。」）否决：它仍然会在某一瞬间把 instance 交给重连，而客户端能在那瞬间打开一个 session。

## 后果

- 一次落在拆除窗口里的重连，现在等一次 `Release` 调用，而不是被发下一个注定要死的 instance。这体现在恰好一条连接的延迟上，而不是正确性上。
- 同一 identity 的两条连接现在会在它们共享的那个 instance 的创建上串行化。它们本来就是这样——lease 禁止两个 instance——但现在对其他 identity 不再有代价。
- 在 `pool_size > 0` 时，补满仍然在 checkout 之后启动，reaper 仍然按 instance 释放；两者在精神上本来就在表锁之外，现在在代码里也在外面了。
- 上面的推理是单 replica 的推理。多 replica 需要在 annotation 上做 `resourceVersion` CAS（ADR-0002 和 `docs/roadmap.md`）；这里没有任何东西改变那个前置条件。
