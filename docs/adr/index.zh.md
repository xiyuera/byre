# 决策记录

每条记录都陈述了决定、它在什么条件下会被推翻，以及它付出了什么。如果你在改 lease 模型，按顺序读；如果你在改某一块，读代码注释里点名的那一条。

| 记录 | 决定 |
|---|---|
| [0001-identity-is-the-public-key.md](0001-identity-is-the-public-key.md) | ADR-0001 — identity 就是客户端的公钥 |
| [0002-lease-per-identity.md](0002-lease-per-identity.md) | ADR-0002 — lease 按 identity 分，而不是按连接分 |
| [0003-declarative-backends.md](0003-declarative-backends.md) | ADR-0003 — backend 在配置里声明，而不是编译进去 |
| [0004-name-selection.md](0004-name-selection.md) | ADR-0004 — 选名字 |
| [0005-readiness-is-dialable.md](0005-readiness-is-dialable.md) | ADR-0005 — 就绪的意思是「一个通告出来的地址能应答」，而不是「有一个状态字段」 |
| [0006-host-key-ownership.md](0006-host-key-ownership.md) | ADR-0006 — host key 的持久化是产品的一部分 |
| [0007-provisioning-is-a-vocabulary.md](0007-provisioning-is-a-vocabulary.md) | ADR-0007 — provision 是一套词汇，不是一个产品 |
| [0008-lease-liveness.md](0008-lease-liveness.md) | ADR-0008 — instance 一消失，lease 立刻失效 |
| [0009-command-backend-list-semantics.md](0009-command-backend-list-semantics.md) | ADR-0009 — `list` 的存在是为了接管；「没有 annotation」是「归属未知」，不是「陈旧」 |
| [0010-multi-replica-preconditions.md](0010-multi-replica-preconditions.md) | ADR-0010 — 第二个 replica 需要 leader election 或 CAS；instance 不由 Deployment 拥有 |
| [0011-gateway-readiness.md](0011-gateway-readiness.md) | ADR-0011 — 网关就绪是「这个进程能 provision」，不是「进程活着」 |
| [0012-lock-granularity-and-phases.md](0012-lock-granularity-and-phases.md) | ADR-0012 — lease 表只短暂加锁，而一行会说明它在哪个阶段 |
| [0013-lease-state-in-a-crd.done.md](0013-lease-state-in-a-crd.done.md) | ADR-0013 — lease 状态属于 CRD；内存里只放派生出来的东西 |
| [0014-listing-must-not-hide-objects.md](0014-listing-must-not-hide-objects.md) | ADR-0014 — `list` 报告它选中的每一个对象，包括拨不通的那些 |
| [0015-a-claim-is-a-stable-handle.md](0015-a-claim-is-a-stable-handle.md) | ADR-0015 — claim 是一个稳定的句柄；lease 跟着它背后的地址走 |
| [0016-leader-election-and-follower-forwarding.md](0016-leader-election-and-follower-forwarding.md) | ADR-0016 — 一个 Lease 选出一个写者；follower 转发连接 |
| [0017-the-idle-clock-is-durable.md](0017-the-idle-clock-is-durable.md) | ADR-0017 — 空闲时钟是持久的，因为重启不是一次使用 |
| [0018-an-identity-label-on-the-pod-must-be-namespaced.md](0018-an-identity-label-on-the-pod-must-be-namespaced.md) | ADR-0018 — sandbox pod 上的 identity label 必须带域 |
