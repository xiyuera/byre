# ADR-0007 — provision 是一套词汇，不是一个产品

- 状态：已接受
- 日期：2026-11-17
- 决策者：维护者

## 背景

最早的 schema 有 `backend.type: kubernetes | static`，并在 Kubernetes 那一类里再有 `provider.kind: sandbox-claim | pod`。这读起来很通用，其实不是：

- `sandbox-claim` 命名的是**这个部署的** CRD（`extensions.agents.x-k8s.io` 里的 `SandboxClaim`）。用一个不同 controller（或者没有 controller）的读者，根本不知道自己的环境是否被支持，而读源码的人从别人的集群里学到了一套词汇。
- `type: kubernetes` 把 Kubernetes 当成了轴，于是对「我怎么接一个云上的 VM」的诚实回答是「你接不了」，哪怕 lease 逻辑里没有任何东西在意 instance 住在哪。
- 这两个轴（type、kind）以错误的方式正交：`kind` 决定行为而 `type` 决定 driver，两者都没有描述网关真正需要的东西——*一个能被创建和销毁的 SSH endpoint*。

暴露这个问题的提问：「k8s 上的 ssh 后端，或者其他的 ssh 后端应该以何种形式进入配置」。当时没有好答案，而这就是一个 schema 还不通用的定义。

## 决策

一个轴，四种行为，按它们做的事命名：

| `provision` | 含义 | driver |
|---|---|---|
| `claims` | 一个 controller 在被要求时交出一个；API 坐标是配置 | kubernetes |
| `workloads` | 我们从一个跑 sshd 的镜像创建 workload | kubernetes |
| `endpoints` | 不 provision：一组已经存在的固定主机 | static |
| `command` | 一个外部程序来 provision 并描述 instance | command |

关于*到达* instance 的一切是共享的，位于 provision 块之外：`ssh.user`、`ssh.private_key`、`ssh.host_key_policy`，以及就绪超时。一个会说 SSH 的 backend 就是 backend，不管它是被谁创建的。（`ssh.port` 也在那个块里，但没有 driver 读它：端口是 instance 的 `addr` 的一部分，或者是每条 `endpoints` 条目的一部分。）

`claims` 保留它显式的 API 坐标（`api_group`、`api_version`、`resource`、`object_kind`、`endpoint_field`）——仍然没有内置的 API——但 *provision 的名字*不再暗示是哪一个。

`command` 是逃生舱，它的契约刻意很小：程序打印一个 JSON 对象（`{"id","addr","user?","private_key?"}`），release 时跑另一个程序并在环境里带上 `BYRE_INSTANCE_ID`，而可选的 `list` 让重启后的网关接管它留下的东西。这就是一个云 provisioner、一个 Incus 封装，或者一次 CMDB 查询能用一个 shell 脚本满足的形状。

## 后果

- 过时的配置以一句话失败，而不是一个 schema 错误：`backend.type` 被读取只是为了用「was replaced by backend.provision」拒绝它。
- 没有 `list` 的 `command` 在重启后无法接管。那个 backend 留下的孤儿归运维者清理，文档在配置时就把这件事说出来，而不是等到第一次重启。
- **`workloads` 的 instance 默认就做了加固和限额，且大小可配置**（`provider.resources`）。本记录最初把这两者的缺失列为真实缺口，后来分两步补上：先是 driver 不再创建无约束的 pod（非 root、无 capability、`RuntimeDefault` seccomp、10m/32Mi 的 request 对 500m/512Mi 的 limit），然后配置获得了按 backend 抬高这些数字的能力。默认值刻意保持很小——一个 SSH 守护进程什么都不需要，而按重型镜像去定默认值，会为每个 instance 预留一整个节点。一个解析不了的数量会在启动时失败，而不是在 pod 里失败。config package 仍然只持有 string，所以本记录关于「文件格式不认识 Kubernetes 类型」的规则在这次新增之后依然成立。
- provisioning 接口仍然是一个有四个 in-tree 实现的 Go 接口。没有插件系统：四个形状、一个消费者，插件边界会是投机性的基础设施，而 `command` provision 已经覆盖了「其他任何情况」。

## 什么会推翻它

- 第五种无法表达为这四种之一的形状（例如需要流式报告进度的 provisioning，或者返回一队而不是一个 instance 的那种）。到那时，错的是接口——不是词汇——而改动属于 `backend.Backend`。
- 有人需要通过 `workloads` 指定 instance 级的 resource request。那是一个缺失的字段，不是缺失的 provision。
