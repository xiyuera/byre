# ADR-0016 — 一个 Lease 选出一个写者；follower 转发连接

- 状态：已接受
- 日期：2026-11-29
- 取代：ADR-0010（它记录的是「还不是时候，而这里是闸门」——现在闸门已满足）

## 背景

ADR-0010 确立了：没有协调的两个 replica 比一个好。两个进程为同一个 identity 接管同一个对象，都认为自己持有它，都把同一个 instance 交给客户端。每个进程自己的日志保持自洽，所以这个失败从内部看不见，只表现为两个客户端写进同一个文件系统。

它列出了两种可接受的机制，并把 `replicas: 2` 挂在二者之一上：

- **leader election** —— 只有 leader 创建、bind 和释放；follower 代理或待命；
- **CAS 重试** —— `annotate()` 带 `resourceVersion` 前置条件写入，acquire 路径重试，而 lease 表变成「API server 仲裁过的那个决定」的缓存。

自那以后有两件事变了。lease 表现在在 etcd 里（`lease.store: crd`，ADR-0013），而自 v0.6.0 起，接管真的会写那些行——在那个修复之前，表在每次重启时都从 annotation 重建，`kubectl get byreleases` 是空的，所以 store 根本无法仲裁任何东西。另外，宿主遗留的 `Store.Watch` 缺口（ADR-0015）意味着 store 是一份持久记录而不是一条活通道，这让它很适合回答*绑定了什么*，很不适合回答*谁在做*。

## 决策

### 1. 在 Lease 对象上做 leader election，而不是 CAS

`coordination.k8s.io/v1` 的 `Lease`，通过 client-go 的 election 库，位于 `lease.namespace`，除非 `ha.namespace` 另有说明。

CAS 因三个理由被否决。它需要在每次 bind 之前做一次 GET，而 `annotate()` 现在不做。它把一次静默的双重认领变成调用方必须处理的冲突——一个比「follower 转发了」更难调的失败。而且它回答不了第二个 replica 真正有的那个问题：*这条连接该去哪个进程*。election 两个都回答。

election 的时序用的是控制面自己的（15s/10s/2s）。它们刻意不更紧：一次假故障切换的代价是在一个续约窗口里有两个 leader，而 ADR-0010 讲的正是那有多安静。一次慢故障切换的代价是几秒被拒绝的连接，客户端会重试过去。

### 2. follower 转发的是原始 TCP 流，在 SSH 握手之前

前端对每条被接受的连接只问一个问题：自己服务它，还是转发它。follower 拨 leader 并拼接字节。它从不解析 SSH，从不解析出 identity，从不碰 lease 表。

这就是让 follower 可抛弃的原因。它不持有 lease，除复制循环之外不保留任何按连接的状态，因此当它死掉时没有任何东西需要泄漏或恢复。在 SSH 层转发需要在这里终结握手，那意味着要知道 identity，那意味着要查 lease 表——正是 follower 不得做的事。

当还没有 leader 发布地址时，follower **拒绝**这条连接而不是服务它。服务它会让它成为第二个写者，而拒绝是一次客户端重试，不是数据危险。

### 3. leader 的地址走在 `holderIdentity` 里

`holderIdentity` 是 `"<pod>|<ip>:<port>"`。election 库把它当作不透明字符串，而 follower 从它本来就要读的那个对象里解析出地址，以得知谁在领导。一个没有 `|` 的值是构建在这个特性之前的 replica：它可能持有 lease，而这个进程会在一条警告里说出来，而不是去拨某个任意的东西。

备选——一个带 per-pod DNS 的 headless Service——被否决，因为它新增一个其记录必须与 pod 就绪保持同步的对象，只为携带一个 leader 已经持有的字符串。

### 4. host key 变成共享基础设施

每个 replica 必须呈现同一个 host key，否则开了严格 `known_hosts` 的客户端会有大约一半的连接失败。单副本部署挂的是一个 `ReadWriteOnce` PVC，它不能被两个 pod 挂载；多副本安装必须把 key 放进一个 Secret（`deploy/hostkey-secret.example.yaml`）。

这是部署要求，不是代码改动：`host_key` 仍然只是命名一个路径。

### 5. 丢掉 lease 不停止进程

`OnStoppedLeading` 把这个 replica 从 leader 翻成 follower。它不退出，已经打开的 session 继续能用：那些 session 在它仍然持有 lease 的 instance 上，为了强制一次角色变更而杀掉它们，会以一个对客户端不可见的原因丢掉客户端。

新连接只是开始被转发给赢了的那一方。对一次短暂的续约失败——那是常见情况——退出会*更*具破坏性。

`ReleaseOnCancel` 出于同样的理由保持为 false：一次优雅关闭应当排空它的 session，而不是在排空的同时把 election 让出去。

## 后果

- `replicas: 2` 被支持。`ha.enabled` 默认关闭，所以单副本与之前的行为逐字节一致。
- 一个 follower 在它知道 leader 在哪时是就绪的，不知道时不就绪。一个会拒绝每条连接的 `Ready` pod 比一个不就绪的更糟，因为 Service 会一直往它上面路由。
- `/metrics` 新增 `byre_leader_is_leader`、`byre_leader_elected_total`、`byre_leader_lost_total` 和 `byre_leader_address_info`。一个在两个 pod 上都在爬升的 `elected_total` 是 Lease 在抖动的特征，而这正是这个设计最需要让它可见的东西。
- leader 变更期间有一个窗口（最长一个 lease 时长），旧 leader 的 `Ready` condition 还没被重新评估，而新 leader 还没发布自己。客户端在这个窗口里看到拒绝；窗口受 `lease_duration` 约束。
- `Store.Watch` 缺口不变：带外删除一个 `ByreLease` 仍然要等到清扫跑过才释放 lease。那是持久记录的问题，不是 election 的问题。
- 滚动一个 Deployment 会依次替换 leader 和 follower；`deploy/pdb.yaml` 里的 `minAvailable: 1` 让一次自愿中断不能同时带走两个。

## 被否决的备选方案

| 备选 | 为什么不 |
|---|---|
| 在 instance annotation 上做带 `resourceVersion` 的 CAS | 每次 bind 多一次 GET，把静默的 bug 变成调用方可见的冲突，而且不告诉 replica 该把连接送到哪里 |
| 按 fingerprint 哈希把 identity 分片到各 replica | fingerprint 只有认证之后才知道，所以前端需要一个共享映射——正是要避免的东西（ADR-0010 里也已否决） |
| 用带 per-pod DNS 的 headless Service 替代 Lease 里的地址 | 又多一个需要保持一致的对象，只为携带一个 leader 已经持有的字符串 |
| 让 follower 充当自己解析 identity 的只读代理 | 它就得查 lease 表，而那恰好是 follower 不得拥有的状态 |
| 丢掉 lease 就退出 | 一次短暂的续约抖动会为一个客户端看不见的角色变更丢掉活着的 session |

## 参见

- `docs/adr/0010-multi-replica-preconditions.md` —— 本 ADR 满足的那个闸门
- `docs/adr/0013-lease-state-in-a-crd.done.md` —— 绑定表住在哪里
- `docs/adr/0015-a-claim-is-a-stable-handle.md` —— 让 store 变得可信的地址刷新修复
- `deploy/hostkey-secret.example.yaml`、`deploy/pdb.yaml`、`deploy/rbac.yaml`
