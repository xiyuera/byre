# byre

<img src="docs/assets/logo-readme.svg" alt="byre" width="56">

[English](README.md) · **中文** · **[文档站 ↗](https://byre.xiyuera.site/)**

[![documentation](https://img.shields.io/badge/docs-byre.xiyuera.site-009485?logo=readthedocs&logoColor=white)](https://byre.xiyuera.site/) [![agent prompt](https://img.shields.io/badge/agent_prompt-copy_%26_paste-009485)](https://byre.xiyuera.site/for-agents/)

## 用编码 agent 试一试

**复制一段提示词，发给你的编码 agent。** 它会自检机器、只问一轮问题、
从公开 GitHub 安装 byre、证明两条连接落在同一台机器，最后清理现场。
[提示词页面（带复制按钮）](https://byre.xiyuera.site/for-agents/) ·
[raw markdown](https://raw.githubusercontent.com/xiyuera/byre/main/docs/for-agents.md) ·
[`llms.txt`](https://byre.xiyuera.site/llms.txt) · [`byre` 技能](skills/byre/SKILL.md)（供后续部署与监控）

[![byre agent 演示——真实接入会话回放](docs/assets/images/agent-demo.zh.png)](https://byre.xiyuera.site/zh/)

[观看真实会话回放](https://byre.xiyuera.site/zh/)：零上下文 agent，一段提示词，从机器自检到清理现场。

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

![byre 项目介绍：一把公钥，一个身份，同一台租约机器](docs/assets/byre-intro.zh-CN.png)

byre 是给 agent 沙箱用的 SSH 网关层：租约挂在**身份**（客户端的公钥）上，而不是挂在一条连接上，所以一个
agent 在租约有效期内独占一个实例。

一个 agent 同步工作树、构建、把产物拷回去、再留一条端口转发跑测试，这件事是四个 SSH 连接。byre 让这四个
连接落到同一台机器上，客户端既不用保持 control master，也不用记住任何标识符：它认证时用的那把公钥，就是
地址。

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

byre 自己不创建容器。它向**后端**要一个实例，拿回一条 `{id, addr, user, key}` 记录。实例从哪来由四种
provision 形态决定——`endpoints`、`workloads`、`claims`、`command`——见[配置](#配置后端的-sshd-从哪来)一节。
两个监听、没有数据库、没有 sidecar：`2222` 给 SSH 客户端，`8099` 提供 `/healthz`、`/readyz`、`/metrics`、
`/status` 和 `/ui/`。把 `lease.store` 设为 `crd`（Helm chart 与示例配置的默认值），租约表就存成集群里的
`ByreLease` 对象，重启后新进程先接管活着的租约再去预热；留空时租约表在进程内存里，重启改为依据
Kubernetes 后端写在实例上的身份注解重建。

三个值得先知道的推论。共享私钥就是共享实例，所以密钥分发本身就是访问控制，配置里的别名只影响日志标签。
空闲按墙上时钟计算，想事情超过 `ttl` + `grace` 的 agent 回来会看到新实例。实例不是存储：任何必须比租约活得
久的东西都得放到别处。

这些页面同时发布成了文档站——比一整面 markdown 好读：

[![byre 文档站](docs/assets/images/landing.png)](https://byre.xiyuera.site/)

## 为什么不是普通跳板机

跳板机把每条连接交给当时空闲的机器，于是摊在四个 SSH 连接上的一件事可能落到三台机器上，而每一条单独的
命令都退出 0。修法是让分配挂在比连接活得久的东西上，而认证之后的 SSH 连接上恰好有这样一样东西——客户端
证明自己持有的那把公钥。那就是身份，租约挂在它上面。四条命令的完整推演见
[为什么不是跳板机](https://byre.xiyuera.site/zh/why-not-a-jump-host/)；四种看起来显然的修法——源地址、
会话 id、按连接容器的实例、强制 `ControlMaster`——以及它们各自为什么不行，见
[架构](https://byre.xiyuera.site/zh/handbook/architecture/)。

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

`rc=0` 只说明文件自洽，不说明别的：本该填值的地方留着 `<placeholder>`、以及
`deploy/config.example.yaml` 里那串全零指纹，都会通过——它校验的是形状。它对集群、对实例、对钥匙是否存在
一无所知。

**4. 启动。**

```sh
./byre -config config.yaml
```

```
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

**6. 在 HTTP 监听上查健康与指标。** 同一端口还提供 `/status` 和 `/ui/`：

```sh
curl -s localhost:8099/healthz                  # ok dev (none, unknown)
curl -s localhost:8099/readyz                    # ready: pool target map[l:2] warm map[l:2]
curl -s localhost:8099/metrics | grep '^byre_'  # byre_up 1, byre_leases_idle 1, byre_pool_target{backend="lab"} 0
```

`/healthz` 回答的是"进程活着"；"这个进程现在能不能发实例"由 `/readyz` 回答：配置了热池却没预热成功时
它一直是 503（ADR-0011）。`pool_size` 对 `endpoints` 无效，因为没有东西可以预热。健康端口 `:8099` 是
编进二进制的、不可配：同一台机器上的第二个网关会打出
`health endpoint failed: listen tcp :8099: bind: address already in use` 并退出。

## Web 控制台

byre 在已有的 `:8099` 监听上提供中英双语的 React 控制台，地址是 **`http://<gateway>:8099/ui/`**
（`kubectl port-forward -n byre-system svc/byre 8099:8099` 后打开 `http://localhost:8099/ui/`）：
Overview、Leases、Backends 三个视图，按风险排序的关注列表，10 秒自动刷新，租约详情抽屉。只读接口本身
不做登录鉴权，请走 Pod 网络、ClusterIP 或 port-forward 访问，不要直接挂到无保护的公网 LoadBalancer 上。

![byre Web 控制台概览](docs/assets/web-console-overview.zh-CN.png)

管理模式通过 `byred` 上的 `BYRE_ADMIN_TOKEN`（合法 UTF-8、至少 32 字节）选择性开启：renew、release、
rebuild、drain 与预热池写操作，每一项都有 revision 校验、输入完整标识确认和 `Idempotency-Key` 保护。
未配置 token 时所有写入口——包括 `POST /drain`——一律返回 `503 admin_disabled`；自 v1.4.0 起 drain
必须带 Bearer token（v1.3.0 接受匿名调用）。只读 CLI 是 `byre status`（别名 `byre ls`）。视图、管理 API、
`/status` 字段、排空语义与升级步骤见[运维](https://byre.xiyuera.site/zh/handbook/operations/)。

## 配置：后端的 sshd 从哪来

后端回答两个问题：实例怎么产生（`provision`，取四个值，没有一个值写的是产品名），以及怎么通过 SSH 够到
它。按你手上已有的东西选：

| `provision` | 给你什么 | 细节 |
|---|---|---|
| `endpoints` | 已存在的一批机器；什么都不创建，网关只决定谁拿哪台 | [字段参考](https://byre.xiyuera.site/zh/handbook/backends/#endpoints) |
| `workloads` | 在你的 Kubernetes namespace 里一个租约一个新 Pod，释放即删除 | [字段参考](https://byre.xiyuera.site/zh/handbook/backends/#workloads) |
| `claims` | 由你的 claim 形状控制器交出的对象（GVK 是配置项），带热池 | [字段参考](https://byre.xiyuera.site/zh/handbook/backends/#claims) |
| `command` | 你自己写程序供给——云主机、Incus/LXD、CMDB | [字段参考](https://byre.xiyuera.site/zh/handbook/backends/#command) |

四种共用的是 `ssh` 块（user、网关自己的 `private_key`、`host_key_policy`）——实例必须信任网关的公钥，
byre 不会替你装。`ssh.port` 会被解析，但没有任何 driver 读它；端口来自 `addr` 或 `endpoints` 条目。
字段表、就绪判据、失败行为与完整的 `command` 契约见
[backend 详解](https://byre.xiyuera.site/zh/handbook/backends/)；选型见
[选择 backend](https://byre.xiyuera.site/zh/getting-started/backends/)。

## 部署：Docker 与 Kubernetes

仓库里有容器镜像和 kustomize overlay；想先试试网关，两个都不需要。推送镜像后在 `deploy/` 里按 digest
钉住引用（仓库里放的是占位符，kustomize 按字面匹配），建好 `byre-pool-key` Secret，
`kubectl apply -k deploy/`，再单独 apply 跨 namespace 的那条授权——漏掉它，`/healthz` 一直是绿的，
每次 checkout 却都返回 403。安装、轮换、RBAC 与症状见
[运维](https://byre.xiyuera.site/zh/handbook/operations/)；端到端集群配方见
[Kubernetes](https://byre.xiyuera.site/zh/getting-started/kubernetes/)。

## 和其它方案比

| 类别 | 代表 | 与 byre 的差别 |
|---|---|---|
| 企业级访问代理 | Teleport、HashiCorp Boundary | 单位是人和已存在的主机；不分配、不回收实例 |
| SSH 反向代理 | [sshpiper](https://github.com/tg123/sshpiper) | 路由是静态映射；不租借，同一客户端下次可能落到别的上游 |
| microVM 租约网关 | [spoond](https://github.com/jrimmer/spoond) | 精神上最接近，但客户端必须记住并提交一个 lease id 或标签；底座是它自己的 orchestrator |
| agent-sandbox 的 SSH 示例 | [Containarium SSH Sandbox](https://agent-sandbox.sigs.k8s.io/docs/use-cases/examples/containarium-ssh-sandbox/) | 会话被 forced command 钉住；没有身份租约、没有 TTL |

四者留下的缺口是同一个：三分钟后再回来的客户端，要么完全不被认出，要么只有重复一个别人早先发给它的
标识符才被认出。byre 取 SSH 已经验证过的那一个标识符——公钥——把租约挂在上面。代价写在
[限制](#限制与已知问题)里。

## 限制与已知问题

写下来，好过在生产里撞上。完整清单与实测数据见[限制](https://byre.xiyuera.site/zh/limits/)。

- **会话归属按 pod 计。** Leader election 与 `lease.store: crd` 让多副本分配租约是安全的，自愿排空也能让
  热升级保住存活会话，但一条已建立的 SSH 连接始终终结在持有它的进程里：直接 SIGTERM 或不排空的滚动更新
  会切断上面的会话。
- **`/healthz` 不代表"我能发实例"。** 缺跨 namespace 授权的网关照样是绿的，池从不预热，每次 checkout
  都返回 403。
- **`provision: command` 只接管得回来的东西。** 重启会接管 `list` 报出来、且带
  `annotations.byre.io/identity` 的实例，其余保留并告警——这是拿"泄漏"换"不误删"。
- **`endpoints` 活不过重启。** 归属放在内存里，重启后重连的客户端落到下一个端点上——这是实测，不是推断。
  `claims` 与 `workloads` 能活下来。
- **自动化 e2e 闸门有它停的地方。** CI 在 `kind` 上跑 Kubernetes 变体；adoption 与非托管主机反例在那里
  标 N/A，没有容器运行时的 runner 报 skip，会话进行中实例被杀、时钟跳变注入仍未测。
- **显式的 0 按原样生效。** `grace: 0s` 就是不留重连窗口；`pool_size: 0` 就是不保留热容量。范围之外：
  动态后端负载均衡、超出挂载卷范围的跨实例状态持久化、多租户。

## 文档

| 文档 | 回答什么 |
|---|---|
| [交给你的 agent——复制一段提示词](https://byre.xiyuera.site/zh/for-agents/) | 编码 agent 从公开 GitHub 安装、证明租约、清理现场 |
| [handbook/architecture](https://byre.xiyuera.site/zh/handbook/architecture/) | 身份、租约、池、后端、就绪判据怎么拼起来，以及为什么那些显而易见的修法都不行 |
| [handbook/backends](https://byre.xiyuera.site/zh/handbook/backends/) | 四种 provision 的细节：字段表、就绪判据、失败行为、`command` 的契约 |
| [handbook/operations](https://byre.xiyuera.site/zh/handbook/operations/) | 安装、RBAC、host key 轮换、metrics、Web 控制台与管理 API、升级、症状 |
| [handbook/troubleshooting](https://byre.xiyuera.site/zh/handbook/troubleshooting/) | 每种故障在客户端和网关日志里分别长什么样 |
| [handbook/concurrency](https://byre.xiyuera.site/zh/handbook/concurrency/) | 高负载下会发生什么：无队列、无重试、热池旋钮，以及每个等待循环的轮询间隔 |
| [byre-exec](https://byre.xiyuera.site/zh/byre-exec/) | 可选的 `byre-cli` 包装：一条租约一条命令，以及把命令退出码和连接失败分开的退出码 |
| [examples/](examples/) | 每种形态一份可跑配置，另有 `examples/local-quickstart/`——把上面的快速开始落成可复制的文件 |
| [examples/docker-sandbox/](examples/docker-sandbox/README.md) · [examples/kubernetes-sandbox/](examples/kubernetes-sandbox/README.md) | 两套 starter kit：纯 docker 上一套完整的网关+沙箱部署，以及同样的东西在 Kubernetes 上配一个基于 claim 的控制器 |
| [charts/byre/](charts/byre/README.md) | 同样的 Kubernetes 形态做成 Helm chart——默认值装上就能起，`sandbox.enabled` 加上模板与热池 |
| [roadmap](https://byre.xiyuera.site/zh/roadmap/) · [adr/](docs-internal/adr/) | v1 明确不做什么、按什么顺序到来；每个决策以及反转它的条件 |
| [acceptance/](docs-internal/acceptance/) · [文档索引](https://byre.xiyuera.site/zh/documentation-index/) | 真实集群上验证了什么；以及全部文档的索引 |

其中一部分只有英文，写出来比让读者自己撞上要好：`docs-internal/`（release、i18n、ADR、acceptance）、
`deploy/gitea-runner/`、`charts/byre/`，以及 `examples/` 下的形态示例与两套 starter kit 的 README。
文档站的每一页都有中文版。`scripts/check-i18n.sh` 把它追踪的页面打印成 `UNTRANSLATED` 而不是跳过；
其余的是按 [`docs-internal/i18n.md`](docs-internal/i18n.md) 的规则有意只留英文，不是漏了。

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
