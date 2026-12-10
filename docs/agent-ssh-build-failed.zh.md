---
title: "agent SSH 构建失败、scp 报 no such file：每条命令落在了不同机器上"
description: "一个 agent 用四条 SSH 命令上传、构建、取回产物。构建失败、scp 报 no such file，因为每条连接都被分给了另一个实例。"
---

# 构建失败、scp 报 no such file：每条命令落在了不同机器上

一个 agent 同步文件树、构建、把产物拉回来，这是四条命令，不是一条。面对按**连接**分配实例的网关，
这四条命令就是四次互不相干的拜访，故障总在需要上一步留下的文件时才冒出来。

这一页从报错写起，不从架构写起。它针对的场景是：你以为能过的构建报了一个复现不了的错。

## 四条命令，以及每条到底报了什么

```sh
tar -cz . | ssh agent@sandbox-gw 'mkdir -p /work && tar -xz -C /work'   # 上传文件树
ssh agent@sandbox-gw 'cd /work && make -j4'                             # 构建
ssh agent@sandbox-gw 'ls /work/out/'                                    # 检查产物
scp -P 2222 agent@sandbox-gw:/work/out/bin ./bin                        # 拉回产物
```

对着一个按连接分配的网关实测一次：

| 命令 | 落在 | 退出码 | 这个退出码描述的是 |
|---|---|---|---|
| 上传 | instance A | 0 | A 上有一个文件树被解开到 `/work` |
| 构建 | instance B | 2，`No targets specified and no makefile found` | B 上的 `/work` 是空的 |
| `ls` | instance A | 2，`No such file or directory` | A 有树，没有 `out/` |
| `scp` | instance C | 1，`No such file or directory` | C 两样都没有 |

每个退出码对产生它的那台机器都是正确的，没有一个是在描述你的任务。而你能看见的只有最后一行，它说的
不是「构建失败了」，而是「你正在说话的那台机器上没有这个路径」。`scp` 自己开一条 SSH 连接，构建那一步
什么都没带过来。

接下来最常见的动作会让它更糟：构建「失败」，于是重跑一次，重试落在 A 上，A 有树，构建过了，拷贝也成了。
任务不是坏的，是抖的，而这次成功又坐实了错误的结论。按连接分配给人的就是这个形状：三回能过一回。

## 为什么退出码回答不了「我在哪台机器上」

每条连接认证完之后被交给当时空闲的那台实例。SSH 协议里没有任何东西携带上一条连接的实例，所以按连接
分配的网关并没有 bug：它在做你让它做的事，而客户端才是那个相信四条命令共用一套文件系统的一方。

三个细节让这件事变得难查。

### `make` 不知道自己站错了目录

`make` 不会发现自己在错的地方。GNU Make 4.4.1 实测：

| 那台机器上 `/work` 里有什么 | `make -j4` 打印什么 | 退出码 |
|---|---|---|
| 什么都没有 | `make: *** No targets specified and no makefile found.  Stop.` | 2 |
| 一个空的 `Makefile` | `make: *** No targets.  Stop.` | 2 |
| 被截断到只剩第一行 target 的 Makefile | `make: Nothing to be done for 'all'.` | 0 |

第一行是一个干净实例报的，读起来像「上传没生效」，指向了错的东西：上传生效了，在 A 上。第三行才是假
成功：中途断掉的 `tar` 流会留下一个残缺的 Makefile，默认 target 没有命令，`make` 以 0 退出，只打一行
没有构建日志会警觉的输出。

### 上传那一行在自己一台机器上也会骗人

```sh
tar -cz . | ssh agent@sandbox-gw 'mkdir -p /work && tar -xz -C /work'
```

管道的退出状态取的是最后一条命令，也就是 `ssh`。如果 `tar` 读不了某个文件（socket、正在被写的文件、
权限），本地这一侧失败了，这一行照样返回 0。实测：`false | true` 返回 0，加 `set -o pipefail` 才返回 1。
到达远端的树缺了 `tar` 跳过的那些文件，于是远端的构建报一个和源码毫无关系的编译错误。

### `ls` 成功才是最容易看错的

`ls /work/out/` 返回 0 只说明有一台实例上有这个目录。它不说明构建产出了它，也不说明 `scp` 会落在
哪一台。一个通过的检查步骤，作为证据比一个失败的报错更弱。

## 动手改之前先确认

同一 identity、同一个网关，连着三条连接：

```sh
for i in 1 2 3; do
  ssh -p 2222 agent@sandbox-gw 'printf "%s " "$(hostname)"; cat /etc/machine-id'
done
```

三个不同的 `hostname` 说明网关按连接分配，上面那四条命令跑在三台机器上。三个一样说明这一页不是你的
bug，回去看构建本身。

这个测试有两种骗人的方式：

- `~/.ssh/config` 里的 `ControlMaster` 会把三条连接并成一条，并过的连接就是一台实例。用
  `-o ControlMaster=no -o ControlPath=none` 再跑。
- 按 identity 分配的网关也只会给一个 hostname，所以这个测试本身不能证明分配器是按连接的。但从反方向
  来，租约在两条命令之间过期的症状与此完全相同，`cat /etc/machine-id` 能把「同一个名字、另一台机器」
  和「同一台机器」分开。

## 三种修法，各自要付什么

三种都保持网关不动，把记账搬到客户端。

### 每条命令自带实例句柄

先要一个实例，再把它串进后面每条命令：

```sh
GW=agent@sandbox-gw
ID=$(ssh $GW 'cat ~/.instance-id')          # 或者一次 API 调用，看网关提供什么
ssh -p "$(ssh $GW "port-for $ID")" -i key "$ID@..." 'cd /work && make -j4'
scp -P "$(ssh $GW "port-for $ID")" ...
```

代价是每个工具都得学会这个句柄。`scp -P` 和 `ssh -p` 是两套参数，`rsync -e`、走 SSH 的 `git`、
`docker context`、IDE 的远端设置，以及每个自己实现 SSH 的 SDK 都要同一个值，而漏掉的那一处会回落到
网关，然后在错的机器上成功。句柄的生命周期也归客户端了：两条命令之间过期的 ID，要么是连接错误，要么
更糟，是一台同名的新实例和一个空的 `/work`。而一个别的客户端能猜到或复用的 ID，等于别人文件树的读权限，
本来图方便，最后得到一个授权问题。

### 保持一条连接不关

远端开 `tmux`：

```sh
ssh -t agent@sandbox-gw 'tmux new -A -s work'
ssh agent@sandbox-gw 'tmux send-keys -t work "cd /work && make -j4" Enter'
```

近端用 `ControlMaster` / `ControlPersist` 复用连接，效果类似。

代价是只有走这个会话的命令才被钉住。`scp`、`rsync`、`git push` 和任何自己开 socket 的 SDK 都不经过
`tmux`；`ControlPersist` 也只合并读 `~/.ssh/config` 的客户端，参考实现的 `scp` 会读，Go 或 Python 自己
实现的 SSH 客户端不会。会话在，实例就一直被占着，agent 崩掉之后要等到有人发现：一个遗留的 tmux 会话
就是一台从池子里消失的机器。一个 agent 的两次并行工具调用会被串行进同一个会话，或者开两个会话、回到
原问题。正确性也变成了客户端配置，每一台没配过的客户端都静默地错着。

### 按 identity 分配

记账可以由网关来做，前提是分配依据活得比连接久。认证之后 SSH 携带的这类东西只有一样：客户端证明自己
持有的那把公钥。这就是 byre 的做法，上面四条命令不用改一个字。

```
$ ssh agent@sandbox-gw 'hostname'
byre-a4f2c1
```

代价照实说：客户端任务中途消失后，实例仍会被占到 `ttl + grace` 走完，一个崩掉的 agent 会把一台机器
压在池外。网关其它不做的事在[限制](limits.md)里，包括租约在两条命令之间过期而客户端没察觉的那一种。

## 这些都不适用的时候

任务只有一条连接，或者每条命令都幂等、不携带本地状态时，落在哪台都是对的，按连接分配比租约更省。
完整的论证，以及四种看起来显然、各因不同原因失败的修法，在[为什么不是跳板机](why-not-a-jump-host.md)里。
