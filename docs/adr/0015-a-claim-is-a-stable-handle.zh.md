# ADR-0015 — claim 是一个稳定的句柄；它的地址不是

- 状态：已接受
- 日期：2026-11-27
- 决策者：维护者
- 更正：复用路径「存在的 instance 就按创建时的地址拨」这个假设，以及接管「别人会记录它的行」这个假设

## 背景

在一个活的网关上实测，2026-11-27 12:10–12:38 CST。两个 identity 丢了 28 分钟里的每一个 session，报 `mux_client_request_session: read from master failed: Broken pipe`。第一读法——「一个 lease 指向一个被删掉的 instance」——是错的，而它错的方式正是本 ADR 的要点。

`byre-76e13749` 和 `byre-fdfad37d` 是 **SandboxClaim**。它们已经存在了 46 小时，全程 READY。12:10 变的是有人删了五个 Sandbox 对象；claim controller 在每个 claim 下用一个*新*名字重建了一个：

| claim | 之前的 sandbox | 之后的 sandbox |
|---|---|---|
| byre-76e13749 | sandbox-2b47c | sandbox-vk77n |
| byre-fdfad37d | sandbox-5lrgc | sandbox-4bgbq |

三件事完成了剩下的部分：

1. claim 路径上的 `Kubernetes.Alive` GET 的是 **claim**，它在那儿就返回 nil。它从不看 `status.sandbox`，所以「lease 背后的对象被替换了」与「什么都没发生」无法区分。
2. `Instance.Addr` 只在创建时于 `instance()` 里被赋值一次。没有任何东西刷新它。
3. `Manager.Acquire` 的复用分支在 `Alive` 说 instance 存在的那一刻就返回快照。

于是每一次重连都被拨向 `sandbox-2b47c…`，一个已经解析不出来的名字。复用正是 lease 存在的*目的*，所以失败是全面的而不是偶发的：`byre_lease_dead_instance_total` 一直停在零，因为没有任何东西问过一个能回答「不在了」的问题。

两件被当作补救的东西并不是。在 `ttl: 24h` 下没有自愈：12:22 那次重启修好它，只是因为接管从头重读了 claim 的 status。而在 12:38 删除 `ByreLease` 对象，在进程运行期间什么都没改变——`Store.Watch` 没有调用方，而 lease 表是进程的内存。

同一次调查里浮现了第二个缺陷：接管填了 `byIdentity` 就停了。当 store 在启动时读不到，`Recover` 退回 `Adopt`，而它接管来的 lease 从未被写入；内存里的计数是 2，而 `kubectl get byreleases` 什么都不返回，`byre_leases_unpersisted` 报 **0**，因为这个 gauge 只知道失败的写入，从不知道那些根本没被尝试过的行。

## 决策

**driver 可以报告它那个 instance 的地址移动了。lease 管理器在每一次复用时都问。**

一个新的可选接口，放在 `Liveness` 旁边：

```go
type Refresher interface {
    Refresh(ctx context.Context, in Instance) (Instance, error)
}
```

`Kubernetes` 为 `claims` 用一次 GET 实现它，从它此刻读到的 status 经与就绪路径相同的 `endpointCandidates` 重新推导地址（先配置的 status 字段，然后 `status.sandbox.podIPs`）。`workloads` 原样返回 instance：pod 的地址是 pod 的一部分，而被删除或替换的 pod 正是 `Alive` 已经报告的东西。一个不通告任何地址的 claim *不会*被报告成不在了——controller 正处在一个被删的 sandbox 和它的替代之间，而缓存的地址可能仍然应答。

复用路径变成：先 `Alive`（不变——一个真的不在了的 claim 仍然丢 lease 并 provision），然后 `Refresh`。三种结果：

| 结果 | lease | 计数器 |
|---|---|---|
| 有地址、变了 | 行的 `Addr` 原地更新，同一个 instance ID，同一个 lease | 两者都不动 |
| `ErrInstanceGone` | 丢弃，provision 替代 | `byre_lease_dead_instance_total` |
| 其他任何情况（「未知」） | 保留，沿用缓存的地址 | `byre_lease_liveness_errors_total` |

更新由 instance ID 守护，于是一次与替换赛跑的 refresh 不会把旧地址盖到新行上。变化只记一次日志：

```json
{"level":"INFO","msg":"lease address refreshed","identity":"…","backend":"k8s-claims","instance":"byre-76e13749","old":"sandbox-2b47c.…:22","new":"sandbox-vk77n.…:22"}
```

**接管写自己的行。** `adopt` 为它仅凭一个 annotation 接管的每个 lease 记录下来（各一次 `Put`，在表提交之后、锁之外）。一次输给另一个 replica 的 `Put` 通过重读该行来解决：同一个 instance ⇒ 无事可做；不同的 instance ⇒ store 获胜（ADR-0013），这一行不是我们的，lease 被标记为未持久化，于是 gauge 如实说出来。`Recover` 不再有自己单独的第二遍写入；这一条路径覆盖两者，包括 store 在启动时列不出来的兜底。

## 考虑过的备选方案

- **sandbox 一变就丢掉 lease。** 否决：claim 是客户端文件所依存的句柄，而同一个 claim 下的一个替代 sandbox 是 claim 的*预期*生命周期。丢掉会把一个从未死掉的东西算成死 instance，会为那个 identity 上的每条连接重置 `refs`，还会留下一个没什么可排空的 drain 状态。
- **定时 refresh。** 否决：它用更短的延迟重现这个缺陷。要紧的窗口是一条连接，而复用路径恰好就是那个窗口。
- **把地址存进 `ByreLease` CR，让一个 watcher 推送变化。** 暂时否决：地址可以从 lease 所指的对象推导出来，而第二份拷贝需要它自己的失效故事。它还继承下面的缺口——目前没有任何东西消费 `Store.Watch`。
- **让管理器在 claim 的 UID 变化时丢掉 lease**（一个 claim 被删除并在同名下重建）。这里没做：那是另一个问题——一个*新的* claim 对象是否可以继承旧 lease 的客户端——而且它改变客户端文件的下场。作为已知缺口留着，而不是夹带在地址修复里。
- **把接管来的 lease 标记为未持久化，而不是写入它们。** 否决：它让 gauge 变诚实，却让一个 replica 的 lease 对另一个不可见，而那正是 store 存在的意义。

## 后果

- 每次复用多一次单对象 GET，只在 `claims` backend 上，受与 `Alive` 相同的 `livenessTimeout` 限制。`workloads` 和没有 `Refresher` 的 driver 不受影响。
- `byre_leases_unpersisted` 现在意味着「store 不认识这个 lease，或者为这个 identity 认识另一个」——包括启动时接管、写入失败的 lease。重启后一个持平的、非零的值是 store 的问题，不是遗留物。
- 对一次在稳定名字背后被替换的 instance，`byre_lease_dead_instance_total` 不再变动。一个在这次事故里看到它一直停在零的运维者，应当把它读成「那个问题从未被问过」，而不是「什么都没死」——新的日志行就是为此存在的。
- 刻意没在这里处理的已知缺口：进程运行期间被删掉的 `ByreLease` 对象仍然不会被重造（`Store.Watch` 没有调用方），而一个在同名下被删除并重建的 claim 仍然不被 `Alive` 当作不同的 instance。
- 由 `TestAcquireRefreshesAClaimAddressWhenTheSandboxIsReplaced`（地址移动、一个 lease、`dead_instance_total` 不变）、`TestAcquireKeepsTheCachedAddressWhenTheClaimAdvertisesNone`（未知则保留旧地址并计一次）、`TestAcquireReplacesADeletedClaim`（互补的情形），以及 `TestAdoptPersistsEveryLeaseItTakesOver` / `TestAdoptPersistFailureIsVisibleInTheGauge`（行数 == lease 数，或 gauge == store 不认识的 lease 数）验证。
