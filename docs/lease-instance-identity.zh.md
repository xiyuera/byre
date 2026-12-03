# 客户端能察觉自己的 instance 被换掉了吗？

2026-11-20 报告里的缺陷 C，以一个设计问题而不是一个 bug 的形式提出。这里只有结论：没有为它改任何代码。

## 问题

`internal/lease/manager.go` 开头写了一条不变量，其余一切都建立在它之上：

> 在 lease 窗口内重连必须回到同一个 instance，因为客户端不会把已经同步过的东西再同步一遍。

在 `lease.ttl: 360s`、`grace: 60s` 下，空闲七分钟的 session 会被回收。同一个 identity 的下一次连接是一个*新* instance，home 目录是空的，而客户端相信自己早就把一切推上去了。实测后果：`~/.hermes` 少了 1104 个文件，其中包括 kubeconfig；`shell` 以 126 退出；一个 sandbox 在对话中途换了名字（`sandbox-rckbl → sgkkb → lnp8g`）。

把 `ttl` 提到 `24h`（运维上的缓解措施）只是降低频率，对机制毫无改变：任何一次过期都产生同样的静默分歧。**过期的是 lease，所以必须告诉客户端。** 这就是一个关于 byre 与客户端之间已有通道的问题，不是关于新 API 的问题。

连接时 byre 知道而客户端不知道的：instance 的名字、它的 UID（`byre.io/uid`）、以及对象创建的时间。三者中任何一个都能回答「是不是同一个 instance」。

## 方案

| # | 机制 | 谁改 | 现在可行吗 | 代价 |
|---|---|---|---|---|
| A | SSH 版本 banner 里放 instance id（`SSH-2.0-byre-<id>`） | 只改 byre | 可以，约 5 行（`ssh.ServerConfig.ServerVersion`） | 近乎为零，但**不可靠**：OpenSSH 只在 `LogLevel=DEBUG` 或出错时打印对端 banner，而程序化客户端（x/crypto/ssh）只有去读 `ServerVersion` 才看得到——Hermes 不读。它是诊断信息，不是信号。 |
| B | 每个 session 的环境变量里放 `BYRE_INSTANCE_ID` | byre + instance 镜像（`AcceptEnv`） | 可以，`internal/sshfront` 里约 20 行：拦截 `env` 请求，转发前把我们的塞在最前面 | 低。对 `exec`/`shell` session 可靠——Hermes 在跑命令，所以它读得到。需要目标 sshd 接受这个变量，那是镜像配置。 |
| C | byre 在 bind 时写一个文件（`/run/byre/instance`），客户端读它 | byre + 客户端 | 可以：byre 本来就持有到 instance 的 SSH 密钥，能在 `Bind` 之后 `mkdir`/写一个文件 | 中低。每次 acquire 多一次 SSH 往返（~50ms）和一条写路径；客户端必须去读，而这与 B 是同一处客户端改动。 |
| D | 把被回收的 instance 多留一个留存窗口，好让 identity 能重新挂上去 | 只改 byre | 可以（`lease.retain_after_expiry`） | 资源代价高，而且只是推迟：instance 终究要死，分歧照样回来。 |
| E | **客户端每次连接都无条件重同步**，或先校验一个 token | 只改客户端 | 可以，但不在本文范围内 | 真正的修法；它是唯一能扛住 instance 确实没了这个情形的方案。 |

## 结论

- **光靠 byre 做不到，也不值得用 A 去试。** banner 在实际使用的客户端里看不见；把它发出去，只会在设计文档里像是个修复，在 session 里什么都改不了。
- **B 是最便宜的可落地机制**，也是客户端侧就绪后该做的那个：它局限在 `sshfront` 里，不增加集群权限，并且把事实放在程序正好会看的地方。C 效果等价，活动部件更多（每次 acquire 多一次 SSH 写）。
- **D 是缓解，不是修复**，而且比已经做了的 `ttl` 调整更贵。
- **修复在 E，在客户端**：每次新连接都重推，或者读 token（B）并在它变化时重推。这个约定里 byre 这一侧已经就位，不该被削弱：只要 `refs > 0`，lease 就在重连之间保住这个 instance，而 `byre_acquire_total{result="reuse"}` 是证明这件事的数字。

在 E 出现之前，对运维人员诚实的说法是：*网关只在 lease 窗口内保证 instance 的连续性*。`ttl` 是决定这个窗口多久被检验一次的参数，而 24h 是拿容量换连续性的有意取舍，不是修复。

byre 这一侧还剩下一个值得单独补的缺口，它更小也更独立：过期之后重连的客户端，目前除了试一次然后失败之外，没有办法知道自己的 home 是空的。让 `ls $HOME` 在 session 开始时大声失败（缺一个由客户端自己的 bootstrap 写下的标记文件），就能把 1104 个文件的分歧变成一条可见的报错——但那同样是客户端的事。
