# ADR-0010 — 第二个 replica 需要 leader election 或 CAS；instance 不由 Deployment 拥有

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者
- 取代：无。为多进程的情形限定了 ADR-0002（每个 identity 一个活着的 lease）。

## 背景

「谁持有哪个 instance」的真相活在两个地方：一张进程内的表（`internal/lease`）和 instance 对象上的 `byre.io/identity` annotation。ADR-0002 陈述了这两者都存在所要保护的不变量——一个 identity 最多有一个活着的 lease——而今天这个不变量由一把 mutex 强制。

有两次写入承载着它：

- `annotate()`（`internal/backend/kubernetes.go`）用 `MergePatchType` 把 `byre.io/identity`、`byre.io/instance` 和 `byre.io/uid` 合并到对象上，且**没有前置条件**；
- 启动时的接管列出所有带 annotation 的对象，并从读到的东西重建这张表。

一个 replica 时这是可靠的：管理器的锁把 acquire 和 bind 串行化，所以两个 identity 不能并发地 bind 同一个对象，也没有别的东西写那些键。

两个 replica 时，上面每一句都不再成立。两个进程为同一个 identity 接管同一个对象，都认为自己是持有者，都把同一个 instance 交给客户端。于是两个客户端写进同一个文件系统，而各自都以为自己独占——这正是 ADR-0002 要防止的失败，而且它变得不可见，因为每个进程自己的日志看起来都对。

同一次审查还问了第二个问题：回收是否应该用 `ownerReferences`，让垃圾回收器在网关消失时删除 instance？

## 决策

### 1. 只有一个 replica 时，不加 `resourceVersion` 前置条件

它会让每次 bind 多一次 GET（`annotate` 现在一次都不需要），而且它不能让两个写者变正确——它只是把静默的双重认领变成一个冲突，让其中之一去处理。现在加上它什么都换不来，还会暗示两个 replica 是被支持的。

### 2. 两个 replica 被两种机制之一把关

在任何地方设置 `replicas: 2` 之前，代码必须具备以下之一：

| 机制 | 它必须提供什么 |
|---|---|
| **leader election**（首选） | 只有 leader 创建、bind 和释放；follower 要么代理给它，要么待命。没有对象被两个进程写，所以 annotation 仍然是单写者的记录。 |
| **CAS 重试** | `annotate()` 带着 `resourceVersion` 前置条件写入（对对象做 test-and-set），acquire 路径在冲突时重试，而 lease 表变成「API server 仲裁过的那个决定」的缓存，而不是决定本身。 |

两者都可以接受；两者都必须用两个进程对着一个会重排写入的 fake API server 演示，因为要防止的这个 bug 用一个进程复现不出来。

v0.1.3 加的 UID annotation 是一张安全网，不是一个机制：它检测「我 bind 的对象不在了」（名字被重用），但对「别人 bind 了它」什么都不说。

### 3. `ownerReferences` 被否决

instance 刻意活得比网关长。重启后的接管是一个特性（ADR-0002 和 `docs/architecture.md`）：重连的客户端保住它的 instance，不用重新同步。一个从 instance 指向 Deployment 的 `ownerReference` 把这件事反过来：

- 一次滚动（`kubectl apply`、换镜像）、一次缩容或者 `kubectl delete deploy/byre` 都会级联到**每一个被租用的 instance**，在一个本该是网关升级的操作里删掉客户端的状态；
- GC 异步删除且不带理由字段，于是这次删除与一次崩溃无法区分，也没法对它做断言；
- 归属的方向是反的：lease 拥有 instance，网关只是持有 lease。

因此回收保持显式：reaper 释放过期的 lease，`Release` 删除对象，启动时的接管销毁没有被 bind 的遗留物。三者都是可观测的（一行日志加一个计数器）。

## 后果

- `deploy/deployment.yaml` 保持 `replicas: 1` 并写明原因；`docs/roadmap.md` 的 v0.3 保留两个设计。
- 做错时的失败模式是静默的：两个客户端在一个 instance 上，各自看到一个一致的世界。这就是为什么这件事被写下来，而不是在生产里学到。
- `byre.io/uid`（v0.1.3）让单 replica 的情形更严格——被重建的对象不再继承旧的 identity——并且在未来两种机制下都仍然正确。
- 多 replica 到来时，本 ADR 是被取代而不是被修订：它记录的决定是「还不是时候，而这里是闸门」。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 按 identity 哈希分片到各 replica，不做协调 | 客户端的 fingerprint 只有认证之后才知道；SSH 前端得按密钥路由到正确的 replica，那需要一个共享映射——正是要避免的东西 |
| 用客户端 IP 亲和性的「粘滞」Service | NAT 和重连复用让亲和性变成猜测；猜错就是双重认领 |
| 把 lease 放进一个带 `ownerReferences` 的 annotation，靠 GC 清理 | 每次滚动都级联删除被租用的 instance；见上 |
| 单 replica 加热备，只在故障时接管 | 无论如何都需要一个共享的、单调的 lease 记录——换个名字的 leader election |
| 接受双重认领，靠客户端自己发现 | 客户端发现不了：两个 session 都成功，文件交错 |
