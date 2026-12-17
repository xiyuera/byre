---
title: "稳定性：byre 1.0 承诺什么"
description: "byre 1.0 承诺什么：配置键、CLI 表面、ByreLease 字段和线上协议，哪些是 minor 版本不能破坏的，以及 1.0 之前还缺什么。"
---

# 1.0 承诺什么

这一页存在的理由：一个版本号如果没有附带承诺，它就只是一种感觉。这里列出哪些改动算 breaking、哪些不算，
这样「minor 升级」对正在跑它的人才有一个具体的含义。

## 稳定：改这里需要 major 版本

### 配置

下面每个键，以及它现在的含义。新增一个键是 minor；改变已有键的含义或删掉它是 major。

| 区段 | 键 |
|---|---|
| 顶层 | `listen`、`host_key` |
| `lease` | `ttl`、`grace`、`pool_size`、`store`、`namespace` |
| `ha` | `enabled` |
| `backends[]` | `name`、`provision`、`namespace`、`kubeconfig` |
| `backends[].provider`（claims） | `template`、`warm_pool`、`api_group`、`api_version`、`resource`、`object_kind`、`endpoint_field` |
| `backends[].provider`（workloads） | `image`、`start_command`、`ready_timeout`、`run_as_root`、`resources`、`volumes` |
| `backends[].provider`（共用） | `allowed_label_domains` |
| `backends[].ssh` | `port`、`user`、`private_key`、`host_key_policy` |
| `identities[]` | `fingerprint`、`backend`、`labels`、`annotations` |
| `identities[].volumes` | `size`、`storage_class` |

其中两个的语义值得单独写出来，因为它们是人们会去推理的那两个：

- **`lease.ttl` 与 `lease.grace`** 度量的是距上次使用的空闲时间，不是距上次重启的时间。重启网关不会给
  租约续命。在持久化时钟存在之前写下的租约也一样——它们从被接管那一刻开始计时。
- **`host_key_policy`**：`accept-new` 记录未知的 host，并且**拒绝一个已知 host 出示的不同 key**，唯一的
  例外是 byre 自己创建的实例（那里换 key 意味着 pod 被重建）。`strict` 两者都拒。手工供给的 host 换了 key
  在两种策略下都失败。这一条不会为了「好用一点」而放松。

### 命令行

`byre --config`、`--listen`、`--check-config`、`--version`、`--allow-ephemeral-hostkey`、
`--shutdown-delay`，以及默认配置路径 `config.yaml`。`--check-config` 会拒绝配置这一点也是契约的一部分：
它必须继续拒掉运行时也会拒的东西。

### `ByreLease` CRD

`byre.io/v1`，`spec` 与 `status` 如当前所发布。`status.lastSeen` 尤其不能动——删掉它就等于让「重启给每个
租约续命」那个缺陷复活。

往 schema 里加字段是 minor。**schema 没声明的字段会被 API server 裁掉**，所以「先写上试试」这条路不存在；
CRD 的三份副本（`deploy/crd/`、`charts/byre/crds/`、站点上那份可下载的）逐字节相同，一旦分歧 CI 就红。

### 线协议

监听端口上的标准 SSH：公钥认证、`session`/`exec`、`-L`、`-R`、sftp 透传。客户端的公钥就是身份，在租约
窗口内重连会回到同一个实例。客户端就是普通的 `ssh`；没有自造协议，也没有这个计划。

### `command` 后端

`acquire` 打印一个地址，`list` 打印现有的，`release` 收走一个。退出码与 JSON 形状是契约，因为别人的供给
脚本依赖它。

## 不稳定：minor 版本里可能变，不要依赖

- **指标名与标签。** 当一个 `byre_*` 名字被证明度量错了东西时，它会被改名或改标签。看板应当被当作需要跟着
  改的代码。
- **日志行的形状。** 结构化保持结构化，但消息文本与字段名会在一句话被证明有误导性时改掉。
- **Go 包路径与类型。** `cmd/byre` 之外都不是库 API。`go get` 可用是为了能用 `go install` 装二进制；它
  不是「`internal/` 会固定不动」的承诺。
- **上面没列出的 Helm chart values**（探针、注解、Deployment 上的 label）。只属于 chart 的旋钮跟着 chart 走。

## 刻意不承诺的

- **实例里有什么。** byre 保证客户端拿到**哪一个**实例，不保证实例里有什么。租约过期后被替换的实例是空的
  ——见[限制](limits.md#empty-home)。
- **跨越租约过期的连续性。** 网关只在租约窗口内保证同一个实例。这是设计的边界，不是一个等着被修的缺陷。

## 这一页怎么被守住

三件事让它不只是愿望：

1. **`test/e2e/k8s.sh`** 在真实集群上断言上面这些行为（同 identity 同实例、接管、host key 轮换、`-L`、
   隔离）。一个 minor 版本破坏了其中任何一条，在发布前就会红。
2. **`scripts/check-publishing.py` 与 `mkdocs build --strict`** 让文档本身不漂移——包括「没有任何公开页面
   链接进私有树」。
3. **`scripts/prose-metrics.py`** 给文字上棘轮，这一页不会悄悄长成没人读的粗体墙。

如果某个改动没法在不违反上面任何一条的情况下完成，它就是 major。这就是承诺。
