---
title: "快速开始：装好 byre，看租约在断线重连之后还在"
description: "把 byre 装成一个二进制或一个容器，指向 localhost:22，然后看一条 lease 在断线重连之后仍然属于你。不需要集群，也不需要 RBAC。"
---

# 快速开始

两条路。第一条只需要 Docker；第二条只需要一台你本来就能 `ssh` 过去的机器。

## 第一次跑之前：sandbox 镜像已经建好了

以前第一次跑，大部分时间花在本机那次 `docker build` 里：`apk add openssh-server`、`ssh-keygen -A`。那一步要能连上 base image 的仓库，也是第一次跑最容易停下来的地方，而它跟 byre 本身没有关系。

镜像现在由 CI 建一次并发布，所以不 clone 任何东西，也能看到它起来：

```sh
docker run --rm -p 2222:22 ghcr.io/xiyuera/byre-sandbox:latest
```

它会打印 sshd 的启动日志，然后拒绝每一个连接。这就是它正常的样子：镜像里没有你的密钥，所以在 quickstart 把池公钥加进去之前，谁也进不来。发布它的是 `.github/workflows/quickstart-image.yml`，出 release tag 时自动跑；想要比上一个 tag 更新的 base，就在 Actions 页面上手动触发。

这一下省掉了什么，又省不掉什么：

| 第一次跑本来要 | 以前 | 现在 |
|---|---|---|
| clone 仓库 | clone | 仍然 clone：`run.sh` 和配置模板在仓库里 |
| 拉 alpine、`apk add openssh-server`、`ssh-keygen -A` | 在你机器上，几分钟，还要连得通仓库 | 一次 `docker pull` |
| 生成池密钥和你的客户端密钥 | 在你机器上 | 不变，而且只能在你机器上 |
| 把池公钥写进 sandbox 的 `authorized_keys` | 那次构建的最后一步 | 一层 `COPY`，一两秒 |
| 渲染配置、起网关和 sandbox | 两个容器 | 不变：还是两个 |

形状是两件事定死的。sandbox 只认池密钥，而池密钥是第一次跑时在你机器上生成的；镜像里要是已经带了一把，等于把私钥那一半发给所有人。另外这个 demo 本来就是两个容器：一个持有租约的网关，一个被租出去的 sandbox，没有一个进程能装进一个镜像。

拉不到预构建镜像时，`run.sh` 会退回它一直在做的那次构建：离线、镜像源上没有这个 tag、或者 tag 还没发布，都还是原来的行为，所以第一次跑不会比以前更差。

## 三十秒，用 Docker

```sh
git clone https://github.com/xiyuera/byre && cd byre/examples/quickstart
./run.sh
```

脚本会生成一把客户端密钥和一把池密钥、渲染一份配置、拉下预构建的 sandbox base 并把你的池公钥 COPY 进去、把网关和 sandbox 作为两个容器起起来，然后打印你需要的那一条 `ssh` 命令。接着：

```sh
# 把打印出来的命令跑两次
ssh -o StrictHostKeyChecking=no -p 2222 -i .work/client/byre_client sandbox@127.0.0.1 hostname
ssh -o StrictHostKeyChecking=no -p 2222 -i .work/client/byre_client sandbox@127.0.0.1 hostname
```

两次打印同一个 hostname。这就是这个产品。等过 120 秒的 ttl，instance 就被释放——再连一次你拿到的是另一个，那是 lease 到期，不是 bug。

那个目录里有什么、怎么从它走到真实部署，在 [`examples/quickstart/README.md`](../examples/quickstart.md)（在仓库里，不在本站）。

## 五分钟，不用 Docker

最简单的 backend 是 `provision: endpoints`：不创建任何东西，网关只决定谁拿哪台主机。为此你需要一台带 `sshd` 的 Linux 机器——可以就是你正坐着的那台。

### 1. 构建

```sh
go build -o byre ./cmd/byre
./byre -version          # dev (none, unknown)
```

### 2. 写一份配置

```yaml
listen: ":2222"
host_key: /var/lib/byre/hostkey/id_ed25519

lease:
  ttl: 360s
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

把用户、主机名和密钥路径换掉。其余先别动。

指纹是**客户端的**，不是网关的；`host_key` 是网关自己的密钥——客户端要 pin 的就是它。把 `host_key` 指到持久存储上：它不存在时会在首次启动时创建，而这个字段留空会给你一把临时密钥，每次重启都变（那会毁掉 pinning）。

```sh
ssh-keygen -lf ~/.ssh/id_ed25519.pub -E sha256
# 256 SHA256:ihSSTfidE8FBRGaLem2sknNk2tDW5LM67WReyPggABU you@laptop (ED25519)
```

### 3. 启动之前先校验

一份坏配置，值得在它变成一次失败的连接之前就被抓住：

```sh
./byre -check-config -config ./config.yaml
```

### 4. 跑起来，然后连两次

```sh
./byre -config ./config.yaml &
ssh -p 2222 -i ~/.ssh/id_ed25519 you@127.0.0.1 hostname
ssh -p 2222 -i ~/.ssh/id_ed25519 you@127.0.0.1 hostname
```

两次同一个 hostname。用 `provision: endpoints` 时，分配只在进程活着期间稳定——见[限制](../limits.md)。

## 接下来去哪

| 你想 | 页面 |
|---|---|
| 了解四种 provision 形态，以及该选哪种 | [选择后端](backends.md) |
| 在集群里按需创建 sandbox | [Kubernetes](kubernetes.md) |
| identity、lease、池、就绪判据到底怎么拼起来 | [架构](../handbook/architecture.md) |
| 它跑着但不对 | [排错](../handbook/troubleshooting.md) |
| 让 Claude Code 或 Codex 用它 | [在租约上跑 Claude Code 或 Codex](../run-claude-code-on-a-lease.md) |
| 从脚本里一条租约跑一条命令 | [byre exec](../byre-exec.md) |
| 高负载下：无队列、无重试、热池大小 | [并发](../handbook/concurrency.md) |
| 构建失败、产物不见了 | [Agent SSH：构建失败](../agent-ssh-build-failed.md) |
