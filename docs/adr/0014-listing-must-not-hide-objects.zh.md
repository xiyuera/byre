# ADR-0014 — `list` 报告它选中的每一个对象，包括拨不通的那些

- 状态：已接受
- 日期：2026-11-20
- 决策者：维护者
- 更正：`Kubernetes.List` 的 claim 路径，以及「接管就够当清理」这个假设

## 背景

在一个活的网关（`kubectl -n hermes`）上实测，2026-11-20 06:23–07:05 UTC：

| claim | `byre.io/identity` | sandbox | 创建时间（UTC） |
|---|---|---|---|
| byre-db05fc0d | `IFXHiuBwm3X5C/…`（default） | sandbox-lnp8g | 06:23:27 |
| byre-b11f7e8c | 无 | sandbox-hfns5 | 06:31:18 |
| byre-131237e2 | 无 | sandbox-47jgj | 06:53:51 |

网关在 07:05:33 重启。它的日志说接管以 `no identity annotation (stale warm capacity)` 丢弃了两个对象——`byre-0eb4523e` 和 `byre-a367b590`——而上面两个 claim 活了下来：Running、无归属，并且对之后每一次重启都不可见。它自己的 `/metrics` 与日志一致：`byre_instances_discarded 2`，`byre_leases_adopted 1`。

它们没在被丢弃之列的原因在于 `List` 的 claim 分支：

```go
for i := range list.Items {
    item := &list.Items[i]
    if addr := k.endpointFromObject(item); addr != "" {   // <- only status.sandbox.serviceFQDN
        out = append(out, …)
    }
}
```

一个地址没有发布在那一个字段里的对象，就从列表里被丢掉了。`Adopt` 和 `Reap` 都基于这个列表工作，所以这样的对象既不会被复用也不会被销毁——它就是不在那儿。就绪一直接受两个来源（`endpointCandidates`：先配置的 status 字段，然后 `status.sandbox.podIPs`），所以一个 instance 可以按一个字段是*就绪*的，却按另一个字段是*不可见*的。

第二个缺陷是让它难以诊断的原因：每个 pod 都从 SandboxTemplate 带着 `hermes.profile: default`，不管是谁持有它。两个人把这个读成「default profile 跑了两份」，然后开始查错的组件。

## 决策

**`List` 返回 selector 匹配的每一个对象，带不带地址都返回。**「我拨不通这个」和「这个不是我的」是不同的陈述，而只有前者是调用方可以处置的。地址按就绪所用的同一个偏好顺序读取，一个没有地址的对象记一次日志（`managed object advertises no address`）然后照旧返回。

下游的后果是刻意的：

- 一个匿名对象（没有 `byre.io/identity`）是陈旧的热容量：接管在启动时释放它，和以前一样——现在也包括那些不带地址的；
- 一个*已绑定*却没有地址的对象通不过 `Instance.Validate`，作为不可用被释放。这是正确的而不是苛刻：driver 只在观测到某个地址在 22 端口应答**之后**才会给对象打 annotation，所以一个带 annotation 却不通告任何地址的对象已经丢了它的 sandbox，而客户端下一条连接会被发下一个没人应答的地址。

**接管不是唯一的清理。** 一个对象可以在进程运行期间变成孤儿：一次丢了 annotate 步骤的创建、一次失败了三次的 release。reaper 现在也做清扫，用它自己更慢的时钟（每 5 分钟）并带一道年龄护栏（15 分钟，舒适地高于任何 `provider.ready_timeout`）。它只碰那些实现了 `backend.StaleCapacity` 并承诺匿名 instance 是陈旧的 driver，而且会跳过任何仍被 lease 行或热池引用的东西。年龄护栏的存在是因为一次仍在等 endpoint 的创建还没有 ID，因而对 lease 表不可见；只有年龄能把它与一个被遗弃的对象区分开。一个不报告创建时间的 driver 永远不会被清扫。

**identity 除了写成 annotation，也写成一个 label。** `byre.io/identity` 保留精确的 fingerprint（annotation 允许 label 值不允许的 base64 字符）。在它旁边，driver 写 `byre.io/identity-ref`——同一个值转写而成，因而可被 select——以及配置为每个 identity 声明的那些 label：

```yaml
identities:
  - fingerprint: "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE"
    backend: sandbox
    aliases: ["eng"]
    labels:
      hermes.profile: eng
```

最后那个块是对上面那个误诊的回答，而它是配置而不是代码，因为运维者工具要过滤的那个 label 不该由 byre 来发明。*pod* 是否显示它取决于 workload 的 template：在 `provision: claims` 下，pod 是 sandbox controller 从 SandboxTemplate 构建的，它的 label 来自 `spec.podTemplate.metadata` 加上 template 从对象传播下来的东西。byre 无法直接从 claim 设置它们。所以 template 必须停止硬编码那个常量（`hermes.profile: default`），要么传播 claim 的 label，要么彻底去掉这个键——`docs/identity-on-the-pod.md` 里有两种变体以及用来检查已安装 controller 支持哪一种的命令。

> 由 ADR-0018 修订：在 claims 路径上，这个键必须携带一个 sandbox controller 允许的域（`sandbox.users.io/profile`）；上面那个裸的 `hermes.profile` 只对 `provision: workloads` 作为 label 合法，在两条路径上都作为 annotation 合法。

## 考虑过的备选方案

- **把列表过滤得更狠**（要求同时有 label 和一个 sandbox 引用）——否决：正在修的失败模式恰好就是「一个过滤器把它从唯一的清理者眼前藏起来」。
- **在 driver 里定时销毁匿名对象**——否决：归属策略属于 lease 管理器，它是唯一知道 lease 是什么的组件。driver 报告它看到的；管理器做决定。
- **把 identity 写到 Sandbox 或 pod 上**——暂时否决：它需要写 byre 不拥有的对象，并且会与拥有它们的 controller 竞争。claim 上的 label 加一个会传播的 template，用 byre 已有的权限达成同样的结果。
- **保留常量 `hermes.profile: default` 并把它写进文档**——否决：一个对每个 identity 都一样的 label 比没有更糟，因为它读起来像一个答案。

## 后果

- `Instance` 增加了 `Created`，driver 从对象的 `creationTimestamp` 填充；lease 管理器只把它用于清扫的年龄护栏。
- `byre_instances_reclaimed` 是新的，而 `byre_instances_discarded` 现在同时统计启动决策和清扫决策。长时间运行之后一个非零的 `reclaimed` 意味着对象正在网关运行期间变成孤儿——那是 create/bind/release 路径里的缺陷，不是遗留物。
- `scripts/publish-image.sh` 拒绝发布一个二进制报告未盖章默认值的镜像，于是「进程说 `version="dev"`」不能再悄悄进入一次发布。
- lease 窗口内的复用不变（`byre_acquire_total{result="reuse"}`）；清扫从不看被 lease 行引用的 instance。
