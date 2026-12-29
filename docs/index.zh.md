---
jsonld: true
title: "agent 沙箱的 SSH 网关：按公钥分配租约"
description: "一个基于 lease 的 AI agent 沙箱 SSH 网关。客户端的公钥就是租约：一个 agent 的多条连接落到同一个 instance，重连不会换环境。"
---

<style>
.hero-actions{display:flex;flex-wrap:wrap;gap:.6rem;align-items:center}.hero-actions p{margin:0}.hero-actions .md-button{margin:0}
</style>

<div class="hero" markdown>

<p class="hero__kicker">开源 · Apache-2.0</p>

<h1>byre</h1>

<p class="hero__lead">
面向 agent sandbox 的 SSH 网关。
<span>客户端的公钥<em>就是</em> lease：一个 agent 独占一个 instance，直到 lease 过期。</span>
</p>

<div class="hero__actions hero-actions" markdown="block">

[30 秒上手](getting-started/quickstart.md){ .md-button .md-button--primary }

[读设计](handbook/architecture.md){ .md-button }

[运维手册](handbook/operations.md){ .md-button }

[复制提示词给 agent](#agent-prompt){ .md-button }

</div>

</div>

---

<!-- agent-prompt-box -->

## 看一次真实运行

下面是一段盲测接入的完整回放：2026年12月，一台干净的Ubuntu 24.04
机器，第三方agent零上下文，只拿到[这段提示词](#agent-prompt)，自己完成
自检、一轮合并提问、从公开GitHub安装、验证两条同密钥SSH连接落在同一台
instance，并清理现场。回放语言跟随页面语言，用站点顶部的语言切换器即可
切换。回放录制于提示词个别措辞微调之前，粘贴的文本可能与当前版本略有
出入。静态海报：<a href="/assets/images/agent-demo.zh.png">中文</a> ·
<a href="/assets/images/agent-demo.en.png">English</a>。

<iframe src="/assets/agent-demo.html?lang=zh" width="100%" height="660" loading="lazy" title="byre 真实接入会话的动画回放" style="border:0;border-radius:8px"></iframe>

## 它解决什么问题

一个 agent 同步工作树、构建、拷回产物、再开一条端口转发——同一个任务被拆到四条 SSH 连接上。普通跳板机会把每条连接随手交给一台空闲 instance，于是第二条命令落在别处，而每条命令**各自都成功**。agent 的账本上是一台机器，手里是四台。

byre 把分配绑在 SSH 本来就要校验的那样东西上：客户端证明自己持有的公钥。这就是 identity，lease 挂在它上面。

```mermaid
flowchart LR
    agent["agent<br/>identity = the lease"]
    byre["byre :2222<br/>SSH 前端"]
    lease["lease 表<br/>ttl + grace · 热池"]
    inst["instance :22<br/>容器、VM、<br/>实验室机器 —— 只要有 sshd"]

    agent -->|"ssh（公钥）"| byre
    byre -->|"ssh（池密钥）"| inst
    byre -.->|"查表"| lease
```

## 你能得到什么

| | |
|---|---|
| **identity 就是密钥** | 不用记 token，也不用挂着 control master。客户端拿哪把密钥认证，哪把就是它的身份。 |
| **lease，不是连接** | lease 按空闲时间算，不按连接算：`ttl` 加 `grace` 之后 instance 回池。在 grace 窗口内重连，拿到的还是那一台。 |
| **四种 provision 形态** | `endpoints`（一张固定列表）、`workloads`（从镜像起 pod）、`claims`（CRD 热池）、`command`（你自己的 acquire/release/list 程序）。按 backend 选。 |
| **扛得住重启** | Kubernetes 上的 backend 把 identity 作为 annotation 写在每个 instance 上，所以新进程会先接管活着的 lease，再去预热。lease 状态也可以放进 CRD 而不是只留在内存。 |

## 三十秒，用 Docker

不用装 Go，不用集群，也不用改任何配置：

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

它生成密钥、渲染配置、构建 sandbox 镜像、起两个容器，最后打印出那一条 `ssh` 命令。连两次拿到同一台；等过 120 秒的 ttl，它就被回收了。

## 挑你的路径

| 你想 | 从这里开始 | 需要集群 |
|---|---|---|
| 30 秒内看到它跑起来 | [快速开始](getting-started/quickstart.md) | 否 |
| 让我的 coding agent 帮我装好 | [给 agent 的提示词](#agent-prompt) | 否 |
| 在你已有的机器前面放一个网关 | [选择后端](getting-started/backends.md) | 否 |
| 在 Kubernetes 里按需创建 sandbox | [Kubernetes](getting-started/kubernetes.md) | 是 |
| 信任它之前先读设计 | [架构](handbook/architecture.md) | — |
| 想看普通跳板机到底错在哪 | [为什么不是跳板机](why-not-a-jump-host.md) | 否 |
| 想从脚本里一条租约跑一条命令 | [byre exec](byre-exec.md) | 否 |
| 想看高负载下的行为：无队列、无重试、热池大小 | [并发](handbook/concurrency.md) | — |
| 想看每种形态的可跑示例 | [示例](examples/index.md) | 否 |
| 想一次看全 | [文档索引](documentation-index.md) | — |

## Web 控制台

在 v1.4.0 及之后的版本上，网关会在 8099 端口的 `/ui/` 提供中英双语的 Web 控制台：Overview、Leases、Backends 三个视图，按风险排序的租约关注列表，默认只读；开启管理模式后可以续期、释放、重建租约实例、执行 drain 以及调整预热池大小。

<img src="/assets/web-console-overview.zh-CN.png" alt="byre Web 控制台概览">

访问方式、详情抽屉截图和管理 API 示例见[运维手册](handbook/operations.md#human-status-views)。

## 状态

最新正式版是 v1.4.1，它是 v1.4.0 的补丁版本：中英双语 Web 控制台和带 Bearer 鉴权的管理 API 自 v1.4.0 起提供，落在 leader election、多副本转发和热滚动升级自愿排空之上；v1.4.1 把默认空闲回收窗口对齐到 Helm chart 的 10 分钟，并修复了控制台预热池计数显示。身份、租约、热池与跨重启接管都在真实集群验证过；CI 对涉及代码的改动运行自动化端到端门禁（没有容器运行时的 runner 会跳过）。多副本部署已经支持，但已建立的 SSH 会话仍绑定在持有它的 pod 上，[限制](limits.md)解释了这一边界以及刻意不做的范围。上面的 Web 控制台和 Bearer 管理 API 自 v1.4.0 起提供，v1.3.0 镜像里没有。1.x minor 版本不会破坏哪些约定见[稳定性](stability.md)。

Apache-2.0。原名叫 `keypod`，与同名项目无关，许可证不授予商标权。

给 agent：整站索引见 [llms.txt](https://byre.xiyuera.site/llms.txt)；全部页面合成为一个生成文件，见 [llms-full.txt](https://byre.xiyuera.site/llms-full.txt)。
