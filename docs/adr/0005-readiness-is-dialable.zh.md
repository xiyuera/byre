# ADR-0005 — 就绪的意思是「一个通告出来的地址能应答」，而不是「有一个状态字段」

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者

## 背景

一个基于 claim 的 backend 会在 endpoint 可用之前，就把它的 endpoint 发布到对象的 status 上。在真集群上实测：`status.sandbox.serviceFQDN` 在 controller 一 reconcile 这个对象时就出现了，但 Service 的 DNS 记录还要晚几秒。把「字段存在」当作就绪的网关，会把一个在第一个 session 就失败的地址交给调用方：`dial tcp: lookup <name>: no such host`。

第一次实跑时，六个并发 session 里有四个这样失败。

更糟的是，同一个网络让 DNS 检查连当兜底都不行：一个上游 resolver 对不存在的名字应答 **fake-IP** 地址（一个人造的 `198.18.x.x` 段），于是 `LookupHost` 对垃圾也能成功，而到那个合成地址的 TCP connect 甚至可能被生成它的代理接受。因此，任何用「能解析」来表述的就绪规则，在这种网络上都是假阳性的制造机。

## 决策

就绪是指：**在对象通告的某个地址上 TCP connect 到 22 端口**，按偏好顺序尝试：

1. 配置的 `provider.endpoint_field`（默认 `status.sandbox.serviceFQDN`），规范化为 `host:port`；
2. `status.sandbox.podIPs` 的每一项，同样处理。

第一个完成 TCP 握手的候选胜出，并被记录为这个 instance 的地址。如果没有任何一个在 `provider.ready_timeout` 内应答，instance 被销毁，acquire 失败。

这是一个*探针*，不是重试策略：一旦某个地址应答过，网关就按正常方式拨它，并让失败浮现出来（lease 随之落到空闲，然后被回收）。

## 后果

- 网关在 acquire 时需要到 instance 的网络可达性——这本来就是它需要的。
- 就绪每次尝试要花一次 TCP 握手（间隔 250 ms），相对冷启动可以忽略。
- fake-IP DNS 骗不了它：合成地址要么拒绝连接要么挂住，探针就是失败。
- status 里完全没有端口的 backend 也支持（`host` 会被规范化为 `host:22`）。
- 偏好顺序是个启发式：如果 `serviceFQDN` 指向一个 selector 坏掉的 Service，而 pod IP 是健康的，网关就用 pod IP。这正是我们想要的行为，但它意味着「instance 的地址」是第一个应答的那个——和 lease 一起记进日志。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 信任 `status` 的 condition（`Ready=True`） | controller 以同样的延迟设置它；它是这个字段的生产者，不是独立的观察 |
| 用 DNS 查询作为就绪信号 | fake-IP resolver 让不存在的名字也能解析；实测过，不是假想 |
| 对象出现后固定 sleep 5 秒 | 靠猜 controller 的延迟；冷启动时太短，热的时候白等 |
| 改在 SSH 客户端里重试拨号 | 把等待挪进每一条连接，并用 session 超时掩盖一个坏掉的 instance |

## 修订 —— 2026-11-17（v0.1.3）：TCP 能连上是必要条件，但不充分

一个能接受连接的端口不等于是 SSH 服务器。在部署的集群上，探针对一个 sshd 还没启动完的 instance 报告了就绪：socket 是开的（systemd socket activation），banner 从没来过，而每个真实 session 都以 `connection reset` 死去——一次被探针描述成成功的失败。

现在探针是**读 banner**：连接、读第一行、要求它以 `SSH-2.` 开头。只考虑第一行（RFC 4253 允许 banner 之前有别的行，但这个部署里没有任何东西会发它们，而接受任意前导行会让一个话多的非 SSH 对端溜过去）。拨号错误和坏掉的对端分开计数：`byre_handshake_fail_total` 覆盖后者，它以前是不可见的。

本 ADR 的其他一切不变：候选及其顺序、250 ms 的轮询、`ready_timeout`，以及「没有东西应答就销毁 instance」。探针留在 backend 里（`internal/backend/kubernetes.go` 中的 `sshBannerProbe`），它的测试用真实 socket——stub 会重现旧探针的那个 bug。
