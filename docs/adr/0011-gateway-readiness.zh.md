# ADR-0011 — 网关就绪是「这个进程能 provision」，不是「进程活着」

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者
- 相关：ADR-0005（instance 就绪）、ADR-0006（host key）、ADR-0010（多 replica 闸门）

## 背景

ADR-0005 定义了*一个 instance* 何时就绪。没有任何东西定义*网关*何时就绪，于是 manifest 用 `/healthz` 同时当存活和就绪——而 `/healthz` 只报告 HTTP handler 在跑。

在部署的网关上实测：`/healthz` 返回 `200`，`byre_up 1`，`byre_pool_warm 0`，`kubectl rollout status` 变绿，而每次 acquire 都失败，因为 `Create` provision 不出来（template 缺失、拉镜像、配额）。这个就绪信号对「让网关毫无用处」的那个状况恰好说「就绪」：它能接受 SSH，却给不了任何人一个 instance。

第二个相关的盲点：`pool_size: 0` 是不可能的（0 被改写成默认的 2），而 warmer 丢弃了它的错误，于是一个死掉的池在启动时打一行日志，然后在进程活着的整个期间保持沉默。

## 决策

进程暴露三个 endpoint，三种不同的含义：

| endpoint | 问题 | 谁在用 |
|---|---|---|
| `:8099/healthz` | 这个进程活着吗？ | livenessProbe（失败则重启） |
| `:8099/readyz` | 这个进程能 provision instance 吗？ | readinessProbe（失败则从 Service 摘掉） |
| `:8099/metrics` | 它看见了什么？ | Prometheus |

当以下条件对每一个配置的池都成立时，`/readyz` 返回 200：

- 池的目标是 0（没有配置热容量：没有什么要验证），**或者**
- 至少有一个 instance 是热的，**或者**
- 最近一次填充至少创建了一个 instance。

否则它返回 503，并带上 target/warm/last-error 的 map。它刻意不要求一个*满*池：一个少一个 instance 的池是延迟问题，而一个什么都创建不出来的池是故障，就绪不该为前者报警。

## 后果

- 一个 provision 不了的网关停止接收新的 SSH 连接，而不是接受它们然后让每个 session 失败。已存在的 session 不受影响：就绪不会关闭 listener，lease 表继续工作——这正是把两个信号分开的意义。
- 这依赖于 warmer 会大声说话：一次失败的填充现在每个间隔都记一条 `pool warm failed` 警告并递增 `byre_pool_fill_errors_total`，于是一个红色的 `/readyz` 总有一条对应的日志行和计数器，而不是一个静默的 503。
- `pool_size: 0` 现在是一个真实的、有文档的设置（见 ADR-0006 的轮换），有了它 `/readyz` 天然是 200：没有热容量可以出错。
- 一个 `pool_size > 0` 而 backend 永久失败的部署永远不会变成 Ready。这是刻意的信号，而且它是可见的（`kubectl describe pod` 会显示探针的 body），而不是藏在一个绿色的 rollout 后面。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 就绪用 `/healthz`（现状） | 报告的是「HTTP handler 在跑」；那是存活 |
| 就绪要求 `pool_warm == pool_target` | 在正常的 checkout/补满波动中会翻转，于是一次滚动更新会被健康的流量挡住 |
| 就绪要求一次成功的 acquire | 把就绪绑到客户端流量上；一个空闲但健康的网关永远不会就绪 |
| 一个后台探针，创建再销毁 instance | 每个探针间隔花掉一个 instance，还可能和池抢配额 |
| 把就绪暴露在 SSH 端口上 | 探针没有客户端密钥就无法作答；HTTP 端口就是为此存在的 |
