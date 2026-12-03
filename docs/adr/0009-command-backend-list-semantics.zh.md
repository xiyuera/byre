# ADR-0009 — `list` 的存在是为了接管；「没有 annotation」是「归属未知」，不是「陈旧」

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者

## 背景

`list` 是重启后的网关寻找「它死时正在租用哪些 instance」的唯一机制。代码假设它同时还是热容量的垃圾回收器：`Manager.Adopt` 把 lister 报告的、没有 `byre.io/identity` annotation 的每个 instance 都释放掉。对于自己写这个 annotation 的两个 driver（`kubernetes`、`endpoints`），这个假设成立——没有 annotation 的 instance 是没人持有的容量。

对 `provision: command` 它是错的，而失败是静默的。在一个真实网关（v0.2.0）上实测：

```
$ cat release.env
BYRE_INSTANCE_ADDR=127.0.0.1:22022
BYRE_INSTANCE_ID=vm-adopted
```

它由两个独立的缺陷造成：

1. `commandInstance` 没有 `annotations` 字段，于是 lister 的 JSON 里一个 `annotations.byre.io/identity` 键在 unmarshal 时被丢掉——管理器从来没见过它。
2. `Manager.Adopt` 释放了所有没有 annotation 的东西，于是「lister 没有报告归属者」和「没人拥有这个」被当成了同一句话。

合起来：**一次重启毁掉了 lister 知道的所有 instance，包括某个 agent 正连着的那一个。** 由于 annotation 存在于 JSON 里却被 parser 丢掉，即使一个按当前契约写的 lister 也会丢掉它的 instance。日志什么都没说——一个 `_ =` 丢弃了 release 的错误，而接管数只在非零时才打印。

## 决策

`list` 的意思是*接管属于某人的东西*。一个 instance 在带有 `byre.io/identity` 时被接管；默认不从缺失的 annotation 推断任何其他东西。

command backend 的契约在 `acquire` 和 `list` 的应答里都新增一个可选字段：

```json
{"id": "vm-17", "addr": "192.0.2.17:22", "annotations": {"byre.io/identity": "<fingerprint>"}}
```

启动时释放作为一个**显式的、per-driver 的承诺**保留下来，而不是一个假设。一个 driver 可以实现 `backend.StaleCapacity` 来声明「我租出去的每个 instance 都带 identity，所以没有 annotation 的那个是我的、是陈旧的」：

| driver | `AnonymousInstancesAreStale` | 重启对一个没有 annotation 的 instance 做什么 |
|---|---|---|
| `kubernetes` | true | 释放它；池立刻补满 |
| `endpoints` | true | 释放它，这是个 no-op：这个 driver 不拥有对象，只有一个重启后从空开始的 in-memory 归属表 |
| `command` | 未实现 | **保留它并记一条警告** |

一个不做承诺的 driver 不会因为重启而丢掉 instance，这正是重点：销毁一个正在使用的东西，比留下一份热容量更糟，因为只有前者不可恢复。

可观测性是决定的一部分，不是装饰。现在每一次启动决策都是一行：

```json
{"msg":"released instance at startup","instance_id":"byre-7f2c","backend":"pooled","reason":"no byre.io/identity annotation and the driver reports anonymous instances as stale capacity"}
{"msg":"instance kept at startup","instance_id":"vm-anon","backend":"cloud","reason":"no byre.io/identity annotation and the driver cannot promise that anonymous instances are stale; destroying it could kill a live lease"}
{"msg":"adoption finished","adopted":1}
```

`adoption finished` 即使什么都没接管也会打印，因为「什么都没找到」和「销毁了东西」以前在日志里看起来一样。

## 考虑过的备选方案

**B —— 用一个 `BYRE_OWNER` 变量（或时间戳）来区分「由这个进程创建的、没有 annotation」和「归属未知」。** 作为主要修法被否决。它让 `list` 仍然无法接管，而那正是 `list` 存在的理由；它为归属引入了第二个真相来源（annotation 旁边的一个环境变量），需要保持一致；而「由同一个进程更早的一次运行创建」恰好就是重启所处的情形，所以这个变量必须在重启之间稳定——到了那一步，它*就是*一个名字更糟的 identity annotation。B 想要达成的安全性质被保留了下来，但作为做不到任何承诺的 driver 的兜底（上表的 `command` 行），而不是作为模型。

**永远什么都不释放。** 否决：claims/workloads driver 里遗留的热容量将永远不被回收，池会每次重启长出一个幽灵 instance。

**在 command 契约里把 annotation 变成必填。** 否决：它会在升级时打断每一个现有 lister，而一个 lister 无法凭空造出它从未被告知的 identity——`acquire` 会收到 `BYRE_IDENTITY`，但 `list` 被调用时完全没有环境。温和的路径是：继续能用，能打印 annotation 时就打印。

## 后果

- 在本 ADR 之前写的 `command` lister 继续能用，而且不再具有破坏性。只有当它开始在 `acquire` 和 `list` *两处*都打印 `annotations.byre.io/identity` 时，它才获得接管能力——只在其中一处打印，会产生一个能被列出来、却永远匹配不上重连 identity 的 instance。
- command backend 里没有 annotation 的 instance 现在**不再**被自动回收。这是拿刻意的泄漏换掉破坏性清理；运维者在自己那套系统里删除它们，或者升级 lister。`instance kept at startup` 警告是唯一的信号，它会说出 instance 的名字。
- kubernetes 和 endpoints driver 保持之前的行为，但现在各自用一个方法把它说出来，而不是靠碰巧。一个未来的 driver 必须显式决定。
- `Manager.Adopt` 在 lease 表锁之外释放；一个慢 backend 不再会在启动清理运行时让每个活着的 session 的 `Lookup` 卡住。
- 启动时失败的释放会返回给调用方，并带上 instance id 记进日志，而不是被 `_ =` 丢掉。
