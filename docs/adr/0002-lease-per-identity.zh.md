# ADR-0002 — lease 按 identity 分，而不是按连接分

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者

## 背景

SSH 客户端每个逻辑 session 会开不止一条 TCP 连接。在参考客户端（一个底层用 OpenSSH 的 agent runtime）上观察到的：一个 session 至少产生两条连接：

1. 一条供 `exec` 用的 `ControlMaster` 连接（它带一组特定的 `SendEnv`），
2. 一个普通 socket，供 `scp`/`tar` 做文件同步，也供存活探针使用。

`ControlMaster`/`ControlPersist` 过期、重试以及并行的 channel 活动还会再加。每一条*新的 TCP 连接*都是一次新的认证，所以把分配挂在「连接」上的网关会在 session 中途发下第二个 instance。

这不仅是浪费，它会悄悄毁掉任何在连接之间记账的客户端：

- 客户端上传一次文件树并记住上传了什么；第二条连接落到别的 instance 上，于是那棵树在那边不存在，而且永远不会被重新上传；
- 一个被回收的 instance 意味着下一条命令跑在空文件系统上；
- 一个共享的 instance 意味着一个 identity 看到另一个的文件。

三者中任何一个都会变成「它本来能用，然后坏了，而日志里没有任何东西解释它」。

## 决策

lease 以 **identity**（ADR-0001）为键，寿命是*这个 session*的，而不是一个 socket 的：

- `lease(identity)` 在 lease 活着期间返回同一个 instance；
- 来自该 identity 的每条连接都会刷新 `last_seen`；
- instance 只有在 `ttl`（默认 360s）无活动之后、再加一段 `grace` 才被回收；
- 一个 identity 的并发连接可以共享这个 instance（一个目标上的多个 channel）；
- identity 表是在池*之前*查的，所以重连永远不会与回收赛跑。

参数的选择要超过客户端自己的空闲计时（参考客户端在 300s 时空闲超时），这样只要客户端还认为自己持有这个 instance，lease 就不会过期。

## 后果

- TTL 必须按客户端群体配置；太小会重现原来的 bug，太大则让 instance 空转。默认 360s = 客户端空闲 + 20%。
- 网关必须扛得住自己的重启而不产生孤儿 instance：启动时它按 annotation 接管 instance（ADR-0006，M3），并惰性重建 identity 表；重启后的网关有可能合法地给一个 identity 一个*新的* instance，缓存了状态的客户端必须重新同步。
- 崩溃会丢掉内存里的 lease；annotation 是唯一的持久记录。这可以接受，因为 annotation 是提示而不是承诺：最坏情况是丢一棵文件树，客户端下一次全量同步会立刻纠正它。
- 由于分配不再与 socket 一一对应，「有多少 instance 在用」无法从连接数读出来；它需要 lease 表（M3 里以 `byre_leases_active` 暴露）。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 每条 TCP 连接一个 instance | 上面描述的 bug；整个项目就是为了避开它而存在的 |
| 按源 IP 粘滞 | 在 NAT/代理后面会失效，也扛不住客户端重启 |
| 每把密钥一个长期静态分配 | 让池失去意义；instance 不被回收，成本无界增长 |
| 要求客户端只保持一条连接 | 不在我们控制之内；`scp` 和 `ControlMaster` 按设计就是分开的 |
