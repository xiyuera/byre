# ADR-0003 — backend 在配置里声明，而不是编译进去

- 状态：已接受；本条记录中的 schema 已被 ADR-0007 取代
- 日期：2026-11-17
- 决策者：维护者

## 背景

网关需要外部世界提供三样东西，仅此而已：

1. **获取**一个 instance（或找到一个已有的），
2. 通过 SSH **到达**它，
3. **归还**它（销毁，或放回池里）。

其他一切——instance 跑什么、怎么调度、它到底是不是一个 Kubernetes 对象——都是别人的问题。把某个特定的 orchestrator 编进网关，会让它在下一次有容器、VM 或裸机的部署里毫无用处。

还有第二个、组织层面的理由：项目不能把一个环境的细节（namespace 名、template 名、密钥路径、镜像 tag）带进源码、示例或文档。那些属于由运维者来写的配置文件。

## 决策

一个 `Backend` 是「一个 SSH 目标是什么，以及它如何被创造出来」的声明式描述：

```yaml
backends:
  - name: <label>            # 由 identities 引用
    type: kubernetes|static
    namespace: <ns>          # type: kubernetes
    provider:
      kind: sandbox-claim|pod
      template: <name>       # kind: sandbox-claim
      warm_pool: <name>      # kind: sandbox-claim，可选
      image: <ref>           # kind: pod —— 任何跑 sshd 的镜像都可以
      start_command: [...]   # kind: pod，可选
      ready_timeout: 120s
    ssh: { port, user, private_key, host_key_policy }
```

这是本记录所决定的 schema。ADR-0007 后来把 `type` + `provider.kind` 换成了单一的 `provision` 轴，并重命名了其中两个 claim 字段；*本*记录的决定——backend 在配置里声明，源码里不放任何环境特定的东西——依然成立。

由此得出的设计规则：

- `type` 选 *driver*；`provider.kind` 选 *instance 如何被创建*。新增一个 driver（docker、远端集群、一个 REST API）意味着新增一个 package，而不是改核心。
- `ssh` 是核心唯一需要了解的关于 instance 的东西。一个提供 endpoints 和密钥的 backend 就是完整可用的——`static` 类型的存在就是为了证明这一点，并服务长期存在的主机。
- `image` + `start_command` 是「任何会说 SSH 的镜像」的扩展点：切换 workload 镜像不需要改代码。
- `identity → backend` 的映射是数据（`identities:`），不是代码，以后可以从 ConfigMap、CRD 或 HTTP 源来，而不用碰 lease 管理器。

校验是严格的，且发生在任何东西绑定端口之前：未知字段（`KnownFields`）、未知的 `type`/`kind`、未知的 backend 引用、重复的 fingerprint、格式错误的 endpoints、越界的端口以及缺失的必填字段都会中止启动。一个拼写错误绝不能退化成「没有 backend，于是全部拒绝」或者「backend 错了，于是跑了错的镜像」。

## 后果

- 核心 package 只认识两个接口（`Backend`：acquire/release/list/adopt）和零个 orchestrator 类型。单元测试用 fake backend；e2e 用 Kubernetes 那个。
- 运维者不用重新构建就能切换 workload 镜像与 namespace；这也意味着坏配置是真实风险，因此有 fail-fast 校验和供 CI/部署闸门用的 `-check-config` 模式。
- 多 backend 选择在 v1 里是静态的（`identities[].backend`）。动态放置是路线图里的一项，它可以在同一个接口后面加上，而不改变配置形状。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 硬编码一个 orchestrator（参考部署） | 这个工具将只服务一个环境，并泄漏它的细节 |
| 用 CLI flag 而不是文件 | 很多 backend/identity、密钥路径、池参数；flag 不能扩展，还会泄漏到 `ps` 里 |
| 运行时加载的 per-backend 插件（Go plugin） | 跨构建脆弱、难测试，相比一个 driver package 没有好处 |
| 为了前向兼容而允许未知字段 | 悄悄忽略 `templete:` 这种拼写错误比失败更糟 |
