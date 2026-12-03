# ADR-0018 — sandbox pod 上的 identity label 必须带域

- 状态：已接受，2026-12-02
- 修复：0.8.5 里发布的投递机制（`identities[].labels` → `additionalPodMetadata`）
- 发现于：`identities[].labels` 加上之后，活集群里每个新 claim 都返回 `Ready=False, reason=InvalidMetadata`；有一个 identity 完全拿不到 sandbox

## 决策

运维者的 per-identity label 通过 `SandboxClaim.spec.additionalPodMetadata` 到达 pod，并且必须携带一个 sandbox controller 允许的域。默认是 `sandbox.users.io`，所以文档里的键是 `sandbox.users.io/profile: <identity>`。第二个 map，`identities[].annotations`，以同样的方式投递那些应当保持无限定（`hermes.profile`）的键，因为 annotation 不受 allowlist 约束。

`config.Load` 用 controller 的规则校验这两个 map，而 `provider.allowed_label_domains` 存在，是为了让一个放宽了 allowlist 的集群能说出来，而不用去打补丁改 byre。

## 为什么

上游的检查在 `extensions/controllers/sandboxclaim_controller.go` 里，跑在 claim 被 reconcile 之前，并且拒绝**整个 claim**，而不是那一个出问题的键：

```go
parts := strings.SplitN(key, "/", 2)
domain := ""
if len(parts) > 1 {
    domain = strings.ToLower(parts[0])
} else if isLabel {
    return fmt.Errorf("label %q must have a domain prefix …", key)
}
```

所以 `hermes.profile` 根本没有域：函数在查询 allowlist 之前就返回了。这让「把 `hermes` 加进 `allowed-label-domains`」——这个特性第一版所写的补救——在结构上不可能，而失败看起来像连接问题（「brand 连不上」），不像 label 问题。

Annotation 走另一个分支：只有 `kubernetes.io`、`k8s.io` 和 `agents.x-k8s.io` 被拦，所以一个无限定的 annotation 是合法的。那是唯一能保住 runbook 已经在 grep 的那个确切键的办法。

## 为什么不用备选

**让运维者往 allowlist 里加一个域。** 对一个没有前缀的键不可能奏效（见上），而要求为一个 label 做集群策略变更，比把键命名正确是更大的要求。

**让 byre 在 controller 创建 pod 之后给它打 label。** 正确，但它需要网关有 `pods/patch`，以及一个 reconcile 循环去维持它没创建的 pod 上的 label，还有一段 pod 存在却无 label 的窗口。claim 时的字段已经存在且是原子的；用它。

**只写 annotation，去掉 label。** annotation 不能被 select，于是这一整条工作线起始的那个失败——「八个 pod，一个常量，没法分辨谁持有哪个」——会为任何脚本化的东西回来。把带域的 label 留作可查询的事实，把 annotation 留作可 grep 的事实。

**静默丢掉 controller 会拒绝的键。** 一个被丢掉的 label 是一个在凌晨三点才被发现的缺失答案。让 `-check-config` 失败，会在一次 rollout 之前说出那个 identity、那个键和那个修法。

## 成本

- allowlist 是重复的：byre 的 `provider.allowed_label_domains` 和 controller 的 ConfigMap 必须一致。byre 读不到 controller 的 ConfigMap（没有 RBAC，而且它只在启动时读一次），所以一个放宽了 allowlist 的集群必须在两处都说出来。默认值与上游的默认值一致；一个两边都不动的集群什么都不需要做。
- pod 的 label 在 pod 创建时就被固定。已存在的 pod 保持旧常量，直到它们的 claim 被回收，所以一个 label 检查在那之前会把它们报成失败——正确地报。
- pod 上有两个地方携带 identity（label 和 annotation）。这是刻意的：一个可查询，一个可 grep，而它们的值来自每个 identity 的一条配置项，所以不会漂移。
