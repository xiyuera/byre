---
title: "byre exec：在租约里跑一条命令，退出码说得清是哪一层失败"
description: "byre-cli 是 ssh 的薄包装：一次连接一个 lease 跑一条命令，输出原样流回，退出码透传，255 表示命令失败而不是连接失败。"
---

# 一条命令、一个租约、一个你信得过的退出码

`byre-cli` 是 byre 网关的客户端。它开一条 SSH 连接，拿到一个租约，在租约所属的实例上跑你给的那条命令，
把输出流回来，然后用命令自己的退出码退出。

```sh
byre-cli exec -- uname -a
```

界面只有这些。没有队列，没有并发上限，没有重试，不协商 ttl，也没有后台模式。如果你在找这些，
这里就是找不到，而且是有意的。

## 为什么不是直接 ssh

裸 `ssh` 当然能用，本站别处也是这么写的：

```sh
ssh -o StrictHostKeyChecking=no -o IdentitiesOnly=yes -p 2222 -i key sandbox@gateway hostname
```

发第一条命令之前，使用者要先理解三件事：端口、密钥、用户名。`byre-cli` 把它们收在一个地方，
而不是一行里，这对「同一条命令要粘进 CI、Makefile 和同事的终端」这件事有区别。

更大的区别在退出码。OpenSSH 用它自己的失败也报 255，而远端命令的状态走的是同一个通道，于是：

```sh
ssh -p 2222 -i key sandbox@gateway -- make
```

无法说明是 `make` 退出了 255，还是连接根本没建起来。按 255 分支的构建脚本就是在猜。`byre-cli`
把两者分开，因为它从 SSH 协议本身读退出状态，而不是从 ssh 进程的退出码里读。

## 退出码

| 退出码 | 含义 |
|---|---|
| 0–255 | 命令自己的状态，原样透传。这里的 255 就是命令退出了 255。 |
| 125 | byre-cli 没能把命令跑起来：密钥不可读或带口令、DNS/连接/握手/认证失败、会话被拒，或者连接在状态到达前断掉。 |
| 2 | 用法错误：未知参数、没给命令、或配置文件不可用（包括「没有配置 gateway」）。 |

125 选在 shell 约定里表示「包装器自身失败」的位置，并写在这里，而不是每个版本现编。它不是 126/127：
那两个是 shell 给命令用的「找到但不可执行」和「找不到」，命令自己退出 127 时必须仍然是 127。

## 输出、stdin 与引号

stdout 和 stderr 是命令自己的，逐字节、分两个流。stdin 也转发，所以管道能用：

```sh
cat payload.tar.gz | byre-cli exec -- sha256sum
```

不申请 pty，等价于 `ssh -T`。程序不会上色、不会分页、不会回显输入，这正是构建日志想要的。
交互式会话是另一件事，用 ssh。

参数用单个空格拼接后交给远端 shell，和 ssh 一样。引号因此在你这一侧的 shell 里生效，不会作为结构保留下来：

```sh
byre-cli exec -- sh -c "'cd /work && make -j4'"   # 一个参数，引号在参数内部保留
```

### 经网关时的 stderr，实测

stderr 走自己的流，不和 stdout 混在一起，退出码跟着一起到：

| 命令 | stdout | stderr | 退出码 |
|---|---|---|---|
| `ssh … 'echo e 1>&2'` | 空 | `e` | 0 |
| `byre-cli exec -- sh -c "'echo e 1>&2'"` | 空 | `e` | 0 |
| `byre-cli exec -- sh -c "'echo out; echo err 1>&2; exit 3'"` | `out` | `err` | 3 |

编译器报错、测试失败和 traceback 都写在这个流里，所以经网关跑失败的 `make`、`go test` 或 Python
脚本，读起来和在实例上跑一模一样，不需要用 `2>&1` 合流。

两个流都转发了。更早构建的网关会把命令的 stderr 整个丢掉，失败的构建只表现为「退出码非零、没有输出」；
`ssh … 'echo e 1>&2'` 能判断手里是哪种网关，在那种网关上 `2>&1` 是绕法。

## 配置

命令行参数高于环境变量，环境变量高于 `~/.config/byre/config.toml`。文件里只有四个值：

```toml
gateway = "127.0.0.1"
port    = 2222
key     = "~/.ssh/byre_client"
user    = "sandbox"
```

| 值 | 参数 | 环境变量 | 默认 |
|---|---|---|---|
| gateway | `-g`、`--gateway` | `BYRE_GATEWAY` | 无，必填 |
| port | `-p`、`--port` | `BYRE_PORT` | 2222 |
| key | `-i`、`--key` | `BYRE_KEY` | `~/.ssh/id_ed25519` |
| user | `-u`、`--user` | `BYRE_USER` | `sandbox` |

网关按公钥授权，不看 SSH 用户名，所以这个默认值只是形式，填什么都一样。

host key 会校验。第一次见到某个网关时把它的 key 记进 `~/.ssh/known_hosts`，之后 key 变了就拒绝连接，
策略等于 `ssh -o StrictHostKeyChecking=accept-new`。临时本地实例可以加 `--insecure` 跳过校验；
不要把它写进任何连真东西的脚本。

## 什么时候仍然用 ssh

`byre-cli` 是包装，不是替代。以下情况请用裸 `ssh`：

- **连接复用。** `ControlMaster` 让多条命令共用一条 TCP 连接。这里的每次 `exec` 都是新连接、新租约，这是设计。
- **交互式 shell。** 不分配 pty，`top`、`vim`、shell 提示符都该走 ssh。
- **端口转发。** `-L` 和 `-R` 没实现，实现了就是第二套功能。
- **ssh-agent，或带口令的密钥。** byre-cli 只读一个密钥文件，也没法提示输入口令；它会直接说明，而不是卡住。
- **`scp` 或 `rsync`。** 它们是独立客户端；只要流的语义够，用 `exec` 接管管道即可。

## 它有意不做的事

有队列就要回答「我的任务排到第几」、优先级和取消，那是 job scheduler，不是租约。并发控制在网关已经
用租约表达过一次，客户端再来一层就是第二个真相。重试意味着替你跑两遍 `make`。协商 ttl 会把客户端和
网关版本绑在一起。这几件事各自都是产品决定，属于别的程序，不属于这里的一个开关。
