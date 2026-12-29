# byre

<img src="docs/assets/logo-readme.svg" alt="byre" width="56">

[English](README.md) · **中文** · **[文档站 ↗](https://byre.xiyuera.site/)**

[![documentation](https://img.shields.io/badge/docs-byre.xiyuera.site-009485?logo=readthedocs&logoColor=white)](https://byre.xiyuera.site/) [![agent prompt](https://img.shields.io/badge/agent_prompt-copy_%26_paste-009485)](https://byre.xiyuera.site/for-agents/)

byre 是给 agent 沙箱用的 SSH 网关层：租约挂在**身份**（客户端的公钥）上，而不是挂在一条连接上，所以一个
agent 在租约有效期内独占一个实例。

一个 agent 同步工作树、构建、把产物拷回去、再留一条端口转发跑测试，这件事是四个 SSH 连接。byre 让这四个
连接落到同一台机器上，客户端既不用保持 control master，也不用记住任何标识符：它认证时用的那把公钥，就是
地址。

![byre 项目介绍：一把公钥，一个身份，同一台租约机器](docs/assets/byre-intro.zh-CN.png)

## 用编码 agent 试一试

**复制一段提示词，发给你的编码 agent。** 它会自检机器、只问一轮问题、
从公开 GitHub 安装 byre、证明两条连接落在同一台机器，最后清理现场。
[提示词页面（带复制按钮）](https://byre.xiyuera.site/for-agents/) ·
[raw markdown](https://raw.githubusercontent.com/xiyuera/byre/main/docs/for-agents.md) ·
[`llms.txt`](https://byre.xiyuera.site/llms.txt) · [`byre` 技能](skills/byre/SKILL.md)（供后续部署与监控）

<details>
<summary>展开提示词（共 36 行，此处为开头节选）</summary>

```text
You are helping me try byre on my machine using only public open-source resources.

What byre is: an open-source SSH lease gateway for agent sandboxes. Each client public key maps to one identity, and each identity holds one leased instance until it goes idle past ttl+grace, so multiple SSH connections from the same key land on the same machine. Public docs: https://byre.xiyuera.site/ (agent index at https://byre.xiyuera.site/llms.txt; if that index 404s, fall back to the docs site and the GitHub repository directly). Source and releases: https://github.com/xiyuera/byre . Use ONLY these public sources. Never use private git hosts, internal package mirrors, or any repository URL you find inside my files.

Goal: run the local byre quickstart with Docker, prove the lease behavior to me, and clean up afterwards, unless I ask for a different backend.

Follow these phases. Talk to me in my own language.
```

完整可复制版本：<https://byre.xiyuera.site/for-agents/>（raw：<https://raw.githubusercontent.com/xiyuera/byre/main/docs/for-agents.md>）

</details>

**Web 控制台** —— 租约、预热池和后端状态都在 `:8099/ui/`：

![byre Web 控制台概览](docs/assets/web-console-overview.zh-CN.png)

> 状态：最新正式版为 **v1.4.1**，提供中英双语 React Web 控制台和带 token 鉴权的管理 API，支持通过
> leader election（`ha.enabled: true`）运行多副本，并支持用自愿排空做热滚动升级。四种 provision 形态
> （`endpoints`、`workloads`、`claims`、`command`）和基于 CRD 的租约存储都在仓库里，CI 的 `e2e` job
> （`.github/workflows/ci.yml`）对代码改动跑自动化端到端门禁（没有容器运行时的 runner 上会跳过）。
> 已建立的 SSH 会话仍归属持有它的那个 pod，见[限制](#限制与已知问题)。下文介绍的控制台和管理 API
> 自 **v1.4.0** 起提供，`v1.3.0` 镜像里没有。

> 由 `keypod` 改名而来（见 `docs/rename-to-byre.md`）。与任何同名项目无关，未获其背书，也不派生自它们；
> 这个名字指牛棚，许可证不授予任何商标权。

## 这是什么

```mermaid
flowchart LR
    agent["agent<br/>身份 = 租约"]
    byre["byre :2222<br/>SSH 前端"]
    lease["租约表<br/>每个身份一条 ByreLease<br/>ttl + grace · 热池"]
    inst["instance :22<br/>容器、虚拟机、实验机——<br/>任何跑着 sshd 的东西"]

    agent -->|"ssh（公钥）"| byre
    byre -->|"ssh（池密钥）"| inst
    byre -.->|"查表"| lease
```

网关只用公钥认证客户端，不看别的。它从这把公钥推导出一个身份，这个身份在持续连接期间独占一个实例。结束
租约的是空闲时间：`ttl`（默认 600s）加 `grace`（60s）之后实例回池。grace 窗口正是为了掩盖客户端自己的
空闲超时（`ssh` 配 `ControlPersist` 时是 300s）——重连落在窗口内，拿到同一个实例。

byre 自己不创建容器。它向**后端**要一个实例，拿回一条 `{id, addr, user, key}` 记录，所以"怎么通过 SSH
够到实例"这部分对四种后端都一样；实例从哪来有四种形态——`endpoints`、`workloads`、`claims`、`command`——
用哪种，见[配置](#配置后端的-sshd-从哪来)一节。两个监听、没有数据库、没有 sidecar：`2222` 给 SSH 客户端，
`8099` 提供 `/healthz`、`/readyz`、`/metrics`、`/status` 和 `/ui/`。把 `lease.store` 设为 `crd`（Helm chart
与 `deploy/config.example.yaml` 的默认值）会把租约表存成集群里的 `ByreLease` 对象，重启后新进程先从 API server
接管活着的租约再去预热。`lease.store` 留空时租约表在进程内存里，重启改为依据 Kubernetes 后端写在实例上的身份
注解重建。

三个值得先知道的推论。共享私钥就是共享实例，所以密钥分发本身就是访问控制，配置里的别名只影响日志标签。
空闲按墙上时钟计算，想事情超过 `ttl` + `grace` 的 agent 回来会看到新实例。实例不是存储：任何必须比租约活得
久的东西都得放到别处。

## 为什么不是普通跳板机

跳板机把一条连接转发到目标。按连接分配实例看起来是一回事，但会在三个地方翻车：

| 发生什么 | 客户端看到什么 | 真正坏在哪 |
|---|---|---|
| 第二条连接落到实例 B | 每条命令都成功了 | 上传的工作树在 A 上 |
| 两条命令之间租约到期 | `cd: no such file or directory` | 实例在任务中途被回收了 |
| 两个 agent 共用一把钥匙 | 一个能看到另一个的文件 | 问题在密钥分发，不在网关 |

中间那种最贵，因为每一条单独的命都成功了：客户端记账簿描述的是*一个*文件系统，而网关悄悄给了它三个。
修法是让分配挂在比连接活得久的东西上，而认证之后的 SSH 连接上恰好有这样一样东西——客户端证明自己持有的
那把公钥。那就是身份，租约挂在它上面。

四种看起来显然的修法——源地址、会话 id、按连接容器的实例、强制客户端保持 `ControlMaster`——以及它们各自
为什么不行，见 [`docs/handbook/architecture.md`](docs/handbook/architecture.md)。

## 快速开始

**编码 agent 可以替你跑这套快速开始：[复制这一段提示词](https://byre.xiyuera.site/for-agents/)，发给它即可。**

**三十秒，有 Docker 就行。** 不用改任何文件，不需要 Go，也不需要集群：

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

它自己生成密钥、渲染配置、构建沙箱镜像、起两个容器，然后打印唯一需要的那条 `ssh` 命令。连两次会落到
同一个实例；等 TTL（120 秒）过期它就被释放。[`examples/quickstart/`](examples/quickstart/README.md)
讲了你看到的是什么，以及怎么从这里走到真实部署。

**没有 Docker**，五分钟，一台你能 SSH 连到的机器。最简单的后端是 `provision: endpoints`：它什么都不创建，
网关只决定谁拿到哪台主机。下面这五分钟里，那台机器可以是任何跑着 `sshd` 的 Linux，包括你正坐着的这台。

**1. 构建。**

```sh
go build -o byre ./cmd/byre
./byre -version          # dev (none, unknown)
```

**2. 写配置。** 两个端点、一个客户端身份。把 `<remote-user>`、主机名和密钥路径换掉，其余先别动。

```yaml
listen: ":2222"
host_key: /var/lib/byre/hostkey/id_ed25519

lease:
  ttl: 600s
  grace: 60s

backends:
  - name: lab
    provision: endpoints
    endpoints: ["instance-1.example.com:22", "instance-2.example.com:22"]
    ssh:
      user: "<remote-user>"
      private_key: /etc/byre/keys/id_key
      host_key_policy: strict

identities:
  - fingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    backend: lab
```

指纹是客户端的，不是网关的；`host_key` 才是网关自己的密钥，也就是客户端要 pin 的那把。把 `host_key`
指向可持续的存储：文件不存在时它会在首次启动时被创建，而把这个字段留空会得到一把每次重启都变的临时密钥。

```sh
ssh-keygen -lf ~/.ssh/id_ed25519.pub -E sha256
# 256 SHA256:ihSSTfidE8FBRGaLem2sknNk2tDW5LM67WReyPggABU you@laptop (ED25519)
```

**3. 启动前先校验。** 它读取文件、套用默认值、把每个 driver 都构建一遍（不碰集群），任何违规都返回 2，
并一次列出全部问题：

```sh
./byre -check-config -config config.yaml; echo "rc=$?"
```

```
{"level":"INFO","msg":"configuration accepted","listen":":2222","host_key":"/var/lib/byre/hostkey/id_ed25519","backends":1,"identities":1,"ttl":"6m0s","grace":"1m0s","pool_size":2,"version":"dev (none, unknown)"}
rc=0
```

`rc=0` 只说明文件自洽，不说明别的：本该填值的地方留着 `<placeholder>`、以及
`deploy/config.example.yaml` 里那串全零指纹，都会通过——它校验的是形状。它对集群、对实例、对钥匙是否存在
一无所知。

**4. 启动。**

```sh
./byre -config config.yaml
```

```
{"level":"INFO","msg":"configuration accepted","listen":":2222","host_key":"/var/lib/byre/hostkey/id_ed25519","backends":1,"identities":1,"ttl":"6m0s","grace":"1m0s","pool_size":2,"version":"dev (none, unknown)"}
{"level":"WARN","msg":"generated a new host key and persisted it","path":"/var/lib/byre/hostkey/id_ed25519","fingerprint":"SHA256:VdUlcld0d1sqsRaX5qTtINtES2iIIFsLiYBxVmAuzC0","note":"clients that pinned a previous key must be updated"}
{"level":"INFO","msg":"ssh front end listening","addr":"[::]:2222","identities":1}
{"level":"INFO","msg":"health endpoint listening","addr":":8099"}
```

那条 `WARN` 只在首次启动出现一次，之后不会再有：密钥被写进 `host_key` 并复用。上面这些日志去掉了每行都带的
`time` 字段。`-listen 127.0.0.1:2223` 可以在这一次运行里覆盖文件里的地址。

**5. 连上去。** 用户名被忽略——决定一切的是密钥——所以 `anything` 和别的写法一样。连两次，然后看网关日志：
两行的 `instance` 相同。

```sh
ssh -p 2222 -i ~/.ssh/id_ed25519 \
    -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new \
    anything@127.0.0.1 'hostname; ls'
```

```
{"level":"INFO","msg":"session open","identity":"ihSSTfidE8FBRGaL","backend":"lab","instance":"instance-1.example.com:22"}
{"level":"INFO","msg":"session open","identity":"ihSSTfidE8FBRGaL","backend":"lab","instance":"instance-1.example.com:22"}
```

第二个身份（`identities` 里再加一把钥匙）拿到另一个端点。没登记过的钥匙在认证阶段就被拒：
`Permission denied (publickey)`。

**6. 在 HTTP 监听上查健康与指标。** 包含新特性的构建还在同一端口提供 `/status` 和 `/ui/`：

```sh
curl -s localhost:8099/healthz                  # ok dev (none, unknown)
curl -s localhost:8099/readyz                    # ready: pool target map[l:2] warm map[l:2]
curl -s localhost:8099/metrics | grep '^byre_'  # byre_up 1, byre_leases_idle 1, byre_pool_target{backend="lab"} 0
```

`/healthz` 回答的是"进程活着"。另一个问题——"这个进程现在能不能发实例"——由 `/readyz` 回答：配置了热池却
没预热成功时它一直是 503（ADR-0011）。另外 `pool_size` 对 `endpoints` 无效，因为没有东西可以预热。

健康端口 `:8099` 是编进二进制的、不可配：同一台机器上的第二个网关会先绑上 SSH 监听，然后打出
`health endpoint failed: listen tcp :8099: bind: address already in use` 并退出。

## Web 控制台

> 版本说明：React 控制台和带鉴权的管理 API 自 **v1.4.0**（及源码构建）起提供，不在 `v1.3.0` 镜像里。

控制台挂在网关已有的 `:8099` 端口上，地址是 **`http://<gateway>:8099/ui/`**（`/ui` 会以 `301` 跳到 `/ui/`）。
本机执行 `kubectl port-forward -n byre-system svc/byre 8099:8099` 后打开 `http://localhost:8099/ui/` 即可。
和 `/status`、`/metrics` 一样，只读接口本身不做登录鉴权，请走 Pod 网络、ClusterIP 或 port-forward 访问，不要
直接挂到无保护的公网 LoadBalancer 上。

![byre Web 控制台概览](docs/assets/web-console-overview.zh-CN.png)

- **三个视图，中英双语。** 用 hash 路由切换 `Overview`（`/ui/#/overview`）、`Leases`（`/ui/#/leases`）和
  `Backends`（`/ui/#/backends`）。语言默认跟随浏览器，顶栏可手动切换并记忆在 `localStorage`。界面为浅色主题，
  没有暗色模式开关。
- **面向排障。** 有汇总卡片、按回收或故障风险排序的「需要关注」列表、每 10 秒自动刷新（可暂停，浏览器标签页
  不可见时也会暂停），静态 `endpoints` 后端显示中性的「固定主机池」（英文 `Fixed host pool`）。点开租约会弹出
  详情抽屉，深链形如 `/ui/#/leases?selected=<identity>`（`<identity>` 是这一行的 `identity` 字段值）。
- **默认只读。** 未开启管理模式时只请求 `GET /status` 和 `GET /api/v1/capabilities`。界面里**没有 byre 自我升级
  按钮，也没有模板修改按钮**。

<img src="docs/assets/web-console-lease-details.zh-CN.png" width="360" alt="byre Web 控制台的租约详情抽屉">

### 管理模式

在 `byred` 上把 `BYRE_ADMIN_TOKEN` 设为一个至少 **32 字节**的合法 UTF-8 字符串（非空但不足 32 字节或不是合法
UTF-8 会让进程启动时以退出码 2 退出），然后在控制台点「启用管理模式」并输入该 token。控制台只把它放进当前
浏览器标签页的 `sessionStorage`，发起管理请求时以 `Authorization: Bearer …` 携带；未配置或 token 不对都无法
进入管理模式。

| 操作 | 位置 | 保护条件 |
|---|---|---|
| 重置空闲计时（`renew`） | 租约详情抽屉 | 携带最新 `expected_revision`，更新 `last_seen` |
| 释放租约（`release`） | 租约详情抽屉 | 必须输入完整 `identity` 确认；关闭会话并释放实例 |
| 重建实例（`rebuild`） | 租约详情抽屉，仅在后端上报 `can_rebuild`（非 `endpoints`）时出现 | 同样需要输入完整标识与匹配 revision；替换底层实例 |
| 排空副本（`drain`） | 顶栏 / 管理对话框 | 输入 `DRAIN` 确认；优雅排空，已有会话继续运行 |
| 调整预热池 target | Backends 视图，仅在后端支持 `can_edit_pool` 时可调 | 携带最新 `expected_target`，扩缩容遵循后端池规则 |

写操作在前后端都有约束。发 POST 之前，控制台会先取消正在进行的轮询并重新拉取一次 `cache: no-store` 的
`/status`，确保拿到最新的 `revision` 或 `pool_target`。每个管理写请求都带 `Authorization: Bearer`、
`Content-Type: application/json` 和 `Idempotency-Key`（16–128 字符）；租约写请求带 `expected_revision`，
危险操作还带 `confirmation`。release、rebuild 与调整池 target 异步返回 `202` 和 operation，界面通过
`GET /api/v1/admin/operations/{operation_id}` 轮询结果。遇到 `409`（`lease_changed`、`pool_target_changed`）
或网络/轮询结果不明时，界面只刷新 `/status` 并提示结果未确认，**绝不自动重放**那条 POST。

### `/status`、`byre status` 与需要鉴权的 `POST /drain`

`GET :8099/status` 是控制台和 CLI 共用的只读 JSON 快照。在原有字段之外新增顶层 `grace_seconds`、`draining`
和 `role`（`leader`、`follower` 或未启用选举时的 `standalone`），以及每条租约的 `revision` 和 `backends[].pool_inflight`。

主二进制 `byre` 自带只读子命令 `byre status`（别名 `byre ls`）：

```sh
byre status --help
byre status --url http://127.0.0.1:8099            # 或 BYRE_URL=http://127.0.0.1:8099 byre ls
byre status --json                                 # 原样输出 GET /status JSON；默认超时 --timeout 10s
kubectl exec -n byre-system deploy/byre -- byre status
```

输出列为 `IDENTITY`、`BACKEND`、`INSTANCE`、`PHASE`、`IDLE`、`TTL`、`LAST_SEEN`（过期行在 `PHASE` 里标
`(stale)`）。它不需要 Kubernetes 凭据；成功退出码为 `0`，连不上、非 200 或非 JSON 为 `1`，参数错误为 `2`。

**破坏性变更：自 `v1.4.0` 起，`POST :8099/drain` 也必须带 Bearer token**（`v1.3.0` 中不需要）：

```sh
curl -fsS -X POST -H "Authorization: Bearer $BYRE_ADMIN_TOKEN" http://<pod-ip>:8099/drain
# 202: {"status":"draining","request_id":"..."}
```

未配置 `BYRE_ADMIN_TOKEN` 时，所有写入口（包括 `/drain` 和 `/api/v1/admin/*`）一律返回 `503 admin_disabled`，
默认部署保持严格只读；配置之后，匿名或错误 token 调用返回 `401 unauthorized`。排空动作本身沿用 v1.3.0 的优雅
交接语义：`/readyz` 变为 `503`、拒绝新 SSH 连接、leader 主动卸任（约 2 秒内由同伴接管），已建立的 SSH 会话继续
跑到自然关闭或 `-drain-timeout`（默认 `30m`）到期。旧版兼容入口 `POST /drain` 在空 body 调用时可以不传
`Idempotency-Key`；而 `/api/v1/admin/*` 下所有写请求都必须同时带 Bearer 和 16–128 字符的 `Idempotency-Key`。
公开只读的 `GET /api/v1/capabilities` 返回 `{"admin_enabled":true|false}`，供前端判断能否开启管理模式。

Helm 部署通过 `admin.existingSecret` 和 `admin.secretKey`（默认 `token`）引用预先建好的 Secret，字段定义见
`charts/byre/values.yaml`，Secret 示例见 `deploy/admin-secret.example.yaml`。完整运维步骤见
[`docs/handbook/operations.zh.md`](docs/handbook/operations.zh.md) 与
[`CHANGELOG.md`](CHANGELOG.md#unreleased)。

## 配置：后端的 sshd 从哪来

后端回答两个问题：实例怎么产生，怎么通过 SSH 够到它。第一个是 `provision`，取四个值，没有一个值写的是产品名。

| `provision` | 实例从哪来 | byre 需要什么 | 什么时候用 |
|---|---|---|---|
| `endpoints` | 你给的一批已存在的机器 | 什么都不需要，纯 TCP 拨号 | 机器自己管，或者只想先跑起来 |
| `workloads` | 在 Kubernetes 里创建 Pod | 在该 namespace 创建和删除 pod | 每个租约都该是一个新容器 |
| `claims` | 通过 claim API 创建对象 | 读写那个 CRD | 你已经在跑 claim 形状的控制器 |
| `command` | 你写一个程序，byre 调它 | 什么都不需要，进程执行 | 云主机、Incus/LXD、CMDB |

按你手上已有的东西选，一句话一条：已经有一批能 SSH 的机器 → `endpoints`；有集群且有 claim 形状的 CRD 或热池
→ `claims`；有集群、只有能跑 `sshd` 的镜像 → `workloads`；只能通过 CLI 或 CMDB 拿到 → `command`。同样一张表
连同各自的失败形态，见 [`docs/handbook/backends.md`](docs/handbook/backends.md) 开头。

四种共有、并且刻意放在 provision 块之外的字段：`ssh.user`、`ssh.private_key`（网关自己的、装在实例上的
钥匙）、`ssh.host_key_policy`（长命主机用 `strict`，一次性实例用 `accept-new`），以及就绪超时。
无论哪种形态，"实例信任网关的公钥"这条都得你自己满足——byre 没法替你往 `endpoints` 主机上装，`workloads`
则要求它烘进镜像里。

`ssh.port` 会被解析、也会做范围校验，但**没有任何 driver 读它**：端口来自 driver 返回的 `addr`，或者
`endpoints` 里每条 `host:port`。把它写成 22 以外的值不会改变拨号目标。

下面四段是 backend 片段：放在 `backends:` 下，与快速开始里的 `listen`、`lease`、`identities` 并列，或者放进
`deploy/config.example.yaml`。单独拿去跑会以 rc=2 报 `at least one identity is required`——那是片段本来就是
片段，不是它写错了。

### endpoints——已存在的机器

```yaml
  - name: lab
    provision: endpoints
    endpoints: ["instance-1.example.com:22", "instance-2.example.com:22"]
    ssh: {user: "<remote-user>", private_key: /etc/byre/keys/id_key, host_key_policy: strict}
```

不创建也不销毁：一个端点同一时间租给一个身份，在空闲端点里轮转，释放时标记为空闲。没有池，因为没有东西可以
提前创建——`pool_size` 只对能创建容量的 driver 有效。

日志与 `/metrics` 里的实例名就是端点自己的 `host:port`；只有 `claims` 与 `workloads` 会给出自己形状的名字
（`byre-…`），一路上不做任何改名。

两个后果。端点数量就是并发身份的容量上限，超了 `Acquire` 返回 `no capacity`。还有，释放后的端点里还留着上
一个身份的东西，清理是主机自己的事，所以一个身份一个端点才是唯一安全的默认。见
[`examples/static-endpoints/`](examples/static-endpoints/README.md)。

### workloads——一个租约一个 pod

```yaml
  - name: adhoc
    provision: workloads
    namespace: "<namespace>"
    provider:
      image: "<registry>/<image>:<tag>"
      start_command: ["/usr/sbin/sshd", "-D", "-e"]
      ready_timeout: 180s
    ssh: {user: "<remote-user>", private_key: /etc/byre/keys/id_key, host_key_policy: accept-new}
```

实例是用一个跑 `sshd`、信任 pool key 的镜像创建出来的 Pod。就绪用 Kubernetes 自己的判据——报 `PodReady`
且有 `podIP` 才用——释放时删 Pod。这是四种里测得最少的一种（只有带假客户端的单测），记录的集群实测用的是
`claims`。

### claims——让控制器交一个出来

```yaml
  - name: pooled
    provision: claims
    namespace: "<namespace>"
    provider:
      template: "<template-name>"
      warm_pool: "<warm-pool-name>"
      api_group: "<api-group>"
      api_version: "<api-version>"
      resource: "<plural-resource>"
      object_kind: "<Kind>"
      endpoint_field: ["status", "sandbox", "serviceFQDN"]
      ready_timeout: 120s
    ssh: {user: "<remote-user>", private_key: /etc/byre/keys/id_key, host_key_policy: accept-new}
```

`claims` 是一种 API*形状*——创建对象、等 status 里出现地址、结束时删掉——不是内置的某个 CRD，所以 GVK
是配置项。就绪判据是**完整读到一行 SSH banner**：按 `endpoint_field` 给的顺序，再退到
`status.sandbox.podIPs`，第一个回出 `SSH-2.` 开头的行的胜出。端口能连上不算——socket 激活的 sshd 会先接
下连接、后才会说话；光有 status 字段也不算，因为 Service 的 DNS 记录比控制器晚几秒（ADR-0005）。本项目
当初对着的部署用的是 `extensions.agents.x-k8s.io` 的 `SandboxClaim` 加热池，那只是众多 claim API 中的
一个，在这里也只是配置。

### command——你自己供给

```yaml
  - name: cloud
    provision: command
    command:
      acquire: ["/usr/local/bin/provision-ci-vm"]
      release: ["/usr/local/bin/destroy-ci-vm"]
      list: ["/usr/local/bin/list-ci-vms"]
      timeout: 120s
      env: ["CLOUD_PROFILE=ci"]
    ssh: {user: "<remote-user>", private_key: /etc/byre/keys/id_key, host_key_policy: accept-new}
```

`acquire` 在 stdout 上只打印一个 JSON 对象——
`{"id":"vm-17","addr":"192.0.2.17:22","user":"ci","private_key":"/path/key"}`——环境里有 `BYRE_IDENTITY`；
`user` 与 `private_key` 可以省略，那时用 `ssh` 块里的值兜底。`release` 拿到 `BYRE_INSTANCE_ID` 与
`BYRE_INSTANCE_ADDR`。就绪判据就是打印出来的 `addr`——等待逻辑属于你的程序。

`list` 是重启后**接管**的依据：实例的记录里带 `"annotations":{"byre.io/identity":"<fingerprint>"}` 才会被
接管，而这个注解必须由 `acquire` 与 `list` **两边都**打印；没有注解的实例会被保留并记一条
`instance kept at startup`，绝不会被销毁——归不了属的实例，网关无权删（ADR-0009）。不配 `list`，重启就
什么也接管不到，你的程序留下的实例一直留在外面，只是不在网关的账上。完整契约与一份示例脚本见
[`docs/handbook/backends.md`](docs/handbook/backends.md)。

一个身份就是一把客户端密钥。`fingerprint` 来自 `ssh-keygen -lf key.pub -E sha256`，`SHA256:` 前缀与
base64 补位都会被归一化，所以同一把钥匙的两种写法不会变成两个身份。`aliases` 只用于日志标签，从不参与路由。
没登记的钥匙永远过不了认证：没有匿名访问，也没有按连接兜底的默认值。

## 部署：Docker 与 Kubernetes

仓库里有容器镜像和 kustomize overlay；想先试试网关，两个都不需要。

```sh
# 1. 构建并推送到 registry——集群只能从 registry 拉，拉不到你本机
make image-push IMAGE_REGISTRY=<registry>/<team>   # 推出 <registry>/<team>/byre:<tag>
docker inspect --format '{{index .RepoDigests 0}}' <registry>/<team>/byre:<tag>   # 要钉的 digest
# 2. 把这条引用填进 deploy/：仓库里放的是占位符，不是能跑的默认值
#      deploy/deployment.yaml:39              image: <registry>/byre@sha256:<digest>
#      deploy/kustomization.yaml  (images:)   name:    <registry>/byre@sha256:<digest>
#                                             newName: <registry>/<team>/byre
#                                             digest:  sha256:<digest>
#    kustomize 按字面匹配这个引用（`<digest>` 不是它能解析的 digest），所以两处占位符必须写成一样。
# 3. pool key：Deployment 以 Secret 挂载它，缺了不是警告
kubectl -n byre-system create secret generic byre-pool-key --from-file=id_key=/path/to/key
# 4. 网关本体
kubectl apply -k deploy/                              # ns、SA、RBAC、ConfigMap、Deployment、Service
# 5. 落在实例所在 namespace 的那条授权——先把两个 namespace 填进去
INSTANCES_NS=<instances-ns> GATEWAY_NS=byre-system \
  sed -e "s/__INSTANCES_NS__/$INSTANCES_NS/g" -e "s/__GATEWAY_NS__/$GATEWAY_NS/g" \
  deploy/instances-rbac.example.yaml | kubectl apply -f -
kubectl -n byre-system rollout status deploy/byre
```

有两条会在租出第一个实例之前就失败，而且看起来都不像配置问题：跳过第 2 步，Pod 停在 `ImagePullBackOff`
（`<registry>/byre@sha256:<digest>` 是占位符，kubelet 解析不了）；跳过第 3 步，Pod 停在 `CreateContainerConfigError`——
pool key 那个卷不是 `optional`。

分开 apply 不是偷懒。`kubectl apply -k deploy/` 把网关装进它自己的 namespace，而它租的实例在另一个
namespace，kustomize 的 `namespace:` 又会一次性改写所有对象——所以那条授权只能单独 apply。漏掉它是这个项目
最容易误导人的故障：`/healthz` 一直是绿的，池从不预热，每次 checkout 都返回 403。

网关的 host key 放在自己的 PVC 上（`deploy/hostkey-pvc.yaml`），因为那是客户端 pin 的身份；pool key——byre
*连向*实例的那把——来自上面的 Secret。滚动 Deployment 时新进程先接管活着的租约，所以滚动期间重连的客户端
还能拿回同一实例，但 SSH 连接本身会被切断：没有连接交接。进程在 `-shutdown-delay`（2s）后主动断开，
不再等满 grace period 被 SIGKILL。安装、轮换、RBAC 与症状见
[`docs/handbook/operations.md`](docs/handbook/operations.md)。

## 和其它方案比

| 类别 | 代表 | 它解决什么 | 与 byre 的差别 |
|---|---|---|---|
| 企业级访问代理 | Teleport、HashiCorp Boundary | 人访问生产机：短期证书、审计、RBAC | 单位是人和已存在的主机；不分配、不回收实例 |
| SSH 反向代理 | [sshpiper](https://github.com/tg123/sshpiper) | 一个入口，按 username 或插件把连接路由到上游 sshd | 路由是静态映射；不创建也不租借，同一客户端下次可能落到别的上游 |
| microVM 租约网关 | [spoond](https://github.com/jrimmer/spoond) | 给 Firecracker microVM 加租约，带 SSH 网关、TTL 与重连 | 精神上最接近：客户端用 `<lease-id>@host` 或友好标签来寻址自己的租约，也就是一个它必须记住并提交的字符串；底座是它自己的 orchestrator |
| agent-sandbox 的 SSH 示例 | [Containarium SSH Sandbox](https://agent-sandbox.sigs.k8s.io/docs/use-cases/examples/containarium-ssh-sandbox/) | agent 只持 SSH 钥匙、不持集群凭据；每条会话被 forced command 钉进 MCP server | 会话被 forced command 钉住；没有身份租约、没有 TTL，沙箱按客户端拨的名字寻址 |

四者留下的缺口是同一个：三分钟后再回来的客户端，要么完全不被认出，要么只有重复一个别人早先发给它的标识符才
被认出。byre 取 SSH 已经验证过的那一个标识符——公钥——把租约挂在上面。代价写在[限制](#限制与已知问题)里。

## 限制与已知问题

- **会话归属按 pod 计。** Leader election（`ha.enabled: true`）和共享的 `lease.store: crd` 让多副本分配租约
  是安全的，自愿排空也能让热升级保住存活会话。但一条已建立的 SSH 连接始终终结在持有它的进程里：直接 `SIGTERM`
  或不排空的滚动更新会切断上面的会话，客户端随后经 Service 重连。
- **`/healthz` 不代表"我能发实例"。** 它回答"进程活着"，并打印编进二进制的版本号。缺跨 namespace 授权的
  网关照样是绿的，池从不预热，每次 checkout 都返回 403。
- **`provision: command` 只接管得回来的东西。** 重启会接管 `list` 报出来、且带
  `annotations.byre.io/identity` 的实例，其余保留并告警——这是拿"泄漏"换"不误删"：没有注解的 lister 会留下
  热容量，而不是销毁在用的租约。只在 `acquire` 或只在 `list` 里打印注解，结果是实例能被列出、却永远匹配不上
  重连的那个身份。
- **自动化端到端闸门有它停的地方。** harness 是
  `BYRE_CFG=config.yaml BYRE_KEY=<客户端钥匙> test/e2e/run.sh [--ttl-ok]`（等价写法
  `make e2e CONFIG=… KEY=…`）；`.github/workflows/ci.yml` 的 `e2e` job 对每次改动在 `kind` 上跑
  Kubernetes 变体（`test/e2e/k8s.sh`）：通过 `workloads` backend 创建 pod，并在一个活租约下删掉其中一个。
  有两项检查在那里标 N/A（adoption 需要重启过的网关；非托管主机的反例需要手工供给的 sshd）。没有容器运行时
  的 runner 上这个 job 报 skip（Gitea runner 是 job pod，没有 docker daemon），所以 Gitea 上绿了不代表集群
  那一半跑过。会话进行中实例被杀、时钟跳变注入仍未测。
- **`endpoints` 活不过重启。** 这个 driver 把归属放在内存里，所以重启后的网关重新轮转，重连的客户端落到
  下一个端点上——这是实测，不是推断。`claims` 与 `workloads` 能活下来：身份被写在对象上。
- **`grace: 0s` 就是不留宽限窗口。** 不写 `lease.grace` 才取 60s 默认值；显式写 `0s` 会保留 0，断开连接即
  结束租约共享。`pool_size: 0` 同理，就是不保留热容量。
- **范围之外：** 动态后端负载均衡、超出挂载卷范围的跨实例状态持久化、多租户。某个产品特有的需求应放在集成
  示例里。

## 文档

| 文档 | 回答什么 |
|---|---|
| [交给你的 agent——复制一段提示词](https://byre.xiyuera.site/for-agents/) | 编码 agent 从公开 GitHub 安装、证明租约、清理现场 |
| [handbook/architecture.md](docs/handbook/architecture.md) | 身份、租约、池、后端、就绪判据怎么拼起来，以及为什么那些显而易见的修法都不行 |
| [handbook/backends.md](docs/handbook/backends.md) | 四种 provision 的细节：字段表、就绪判据、失败行为、`command` 的契约 |
| [handbook/operations.md](docs/handbook/operations.md) | 安装、RBAC、host key 轮换、metrics、升级、症状 |
| [handbook/troubleshooting.md](docs/handbook/troubleshooting.md) | 每种故障在客户端和网关日志里分别长什么样 |
| [handbook/concurrency.md](docs/handbook/concurrency.md) | 高负载下会发生什么：无队列、无重试、热池旋钮，以及每个等待循环的轮询间隔 |
| [byre-exec.md](docs/byre-exec.md) | 可选的 `byre-cli` 包装：一条租约一条命令，以及把命令退出码和连接失败分开的退出码 |
| [roadmap.md](docs/roadmap.md) · [adr/](docs-internal/adr/) | v1 明确不做什么、按什么顺序到来；每个决策以及反转它的条件 |
| [examples/](examples/) | 每种形态一份可跑配置，另有 `examples/local-quickstart/`——把上面的快速开始落成可复制的文件 |
| [examples/docker-sandbox/](examples/docker-sandbox/README.md) · [examples/kubernetes-sandbox/](examples/kubernetes-sandbox/README.md) | 两套 starter kit：纯 docker 上一套完整的网关+沙箱部署，以及同样的东西在 Kubernetes 上配一个基于 claim 的控制器 |
| [charts/byre/](charts/byre/README.md) | 同样的 Kubernetes 形态做成 Helm chart——默认值装上就能起，`sandbox.enabled` 加上模板与热池 |
| [acceptance/](docs-internal/acceptance/) · [docs/documentation-index.md](docs/documentation-index.md) | 真实集群上验证了什么；以及全部文档的索引 |

其中一部分只有英文，写出来比让读者自己撞上要好：四份 handbook、`docs-internal/release.md`、`docs-internal/i18n.md`、
`docs/integrations/README.md`、`deploy/gitea-runner/README.md`、`docs-internal/adr/*` 与 `docs-internal/acceptance/*`，
以及 `examples/` 下的形态示例与两套 starter kit。`scripts/check-i18n.sh` 把它追踪的页面打印成 `UNTRANSLATED`
而不是跳过；其余的是按 [`docs-internal/i18n.md`](docs-internal/i18n.md) 的规则有意只留英文，不是漏了。

## 依赖

`golang.org/x/crypto/ssh` 负责协议；`k8s.io/client-go` 与 `api`、`apimachinery` 用于 `claims` 与
`workloads` 两种后端（另两种运行时完全不需要它）；`gopkg.in/yaml.v3` 解析配置文件。五个直接依赖，没有
gateway、proxy、cache 或 sidecar——一个静态二进制，两个监听。许可证见
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 贡献

`main` 是受保护分支：任何账号直接推送都会被拒，包括 owner。改动通过 pull
request 进入，需要四道检查全绿加一个批准。规则本身、以及两项不受此约束的
例外操作，写在 [CONTRIBUTING.md](CONTRIBUTING.md)。

参与本项目的行为由 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) 覆盖——改编自 Contributor
Covenant 2.1，正文含中文摘要。

## 许可证

Apache-2.0——见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
