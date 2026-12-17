---
title: "参与贡献：编译 byre、跑测试、把补丁提上去"
description: "从源码编译 byre、跑单测与 e2e 闸门、给提交签名，并发出一个能过审的补丁；本页写了本地开发环境、测试入口、CI 检查与提交信息规范。"
---

# 贡献

## 基本原则

1. **客户端契约不可动摇。** 任何可能让一个 identity 的 session 落到两个
   instance 上（或让两个 identity 共用同一个）的东西，都是发布阻断，不是权衡。
2. **不引入第三方服务。** 标准库、`golang.org/x/crypto/ssh`、官方 Kubernetes
   客户端，以及不携带运行时进程的小库（例如 YAML 解析）。代理、网关、缓存和
   sidecar 一律不要。
3. **不写环境细节。** 主机名、namespace、镜像 tag、密钥路径和 identity 名字属于
   配置和示例，绝不进源码或文档。示例用占位符。
4. **尽早失败。** 配置错误必须中止启动，并列出每一处违规。静默的默认值正是
   「昨天还好好的」这类 bug 的起点。

这四条讲的是代码。贡献者彼此怎么对待，见
[`CODE_OF_CONDUCT.md`](code-of-conduct.md) —— Contributor Covenant 2.1，末尾附有中文摘要。

## 一次改动怎么到达 `main`

`main` 由 forge 保护，而且保护对**每个**账号生效，包括 owner：`enable_push: false`、
`enable_force_push: false`。直接 push 对所有人都失败。这是刻意的——特权账号能跳过的
规则只是习惯，不是规则。

```
<account>/<slug>  →  PR  →  四项检查全绿  →  一次批准  →  合并
```

### 分支

`main` 是唯一的长寿分支。工作分支按「谁做什么」命名：第一段是做这件事的账号。
这个 forge 上的账号命名为 `hermes-<role>`，分支去掉 `hermes-` 前缀：

| 账号 | 分支前缀 | 示例 |
|---|---|---|
| `hermes-eng` | `eng/` | `eng/lease-row-phase` |
| `hermes-ops` | `ops/` | `ops/registry-two-tiers` |
| `hermes-reviewer` | `reviewer/` | `reviewer/pr-checklist` |
| `hermes-legal` | `legal/` | `legal/licence-audit` |
| `hermes-research` | `research/` | `research/competitor-scan` |
| `xiyuera`（owner） | `ops/` 或工作所属的角色 | `ops/git-merge-gate` |

owner 没有 `xiyuera/` 前缀：push 的账号不总是拥有它的账号，而分支是以运行它的人
的身份 push 的。这个 PR 就是例子——归 `xiyuera` 所有，从 `ops/git-merge-gate` push。

账号名、凭据文件、token scope 以及每个角色的提交身份记录在仓库的 agent-contributor
笔记里；这个文件讲分支和合并，那份讲它们背后是谁。

前缀的意义在于 `git branch -r` 无需查表就能回答「谁在做什么」——所以它必须是一个
能 push 的账号，而不是 `docs/` 这种读起来像角色、却无法拥有提交的分类。

这是约定，不是门禁：没人拦着你 push `test/whatever`。写这份文件时，21 个工作分支里
有 20 个遵守了——`eng/` 14 个，`ops/` 6 个——唯一没遵守的是 `test/ci-probe`，一个为了
跑通 runner 而 push 的分支。它本该叫 `ops/ci-probe`；为一个改名去 force-push 不值得，
而它也是你能找到的唯一例外。

`dev` 在这里不是分支。如果哪天真需要第二个集成分支，它在创建当天就获得同样的保护
——一个没有保护的 `dev` 只是审查更少的第二个 `main`。

### 四个必需检查

下面的名字就是 job 名。分支保护比对的是**精确字符串**，而每个 job 发布两个
context——`ci / test (pull_request)` 和 `ci / test (push)`——所以保护列表必须写
`(pull_request)` 变体，否则 pull request 会一直等一个永远不来的检查。

| 检查 | 含义 |
|---|---|
| `ci / test` | `make fmt vet`、`go test ./...`、`go test -race ./...`（整个 module，不是子集）、`make build` |
| `ci / manifests` | `make render` —— kustomize 树能渲染，而 job 前面那步 `kustomize version` 才让它有意义：kustomize 不在时 `make render` 打印 `skipped` 并退 **0**，所以本地绿了也要先自己跑一遍 `kustomize version` 再信。它**不**对输出做 schema 校验 |
| `ci / dco` | 改动**新增**的每个提交都带匹配的 `Signed-off-by` —— pull request 上是 `base..HEAD`，push 上是 `before..sha` |
| `ci / i18n` | 翻译清单与它索引的文件一致 |

红的检查是信息，不是障碍：重跑之前先读 job log。

### 每个提交都需要 `Signed-off-by`

`git commit -s`。`dco` job 拿每个提交的 trailer 与*该提交自己的* author 比对，并且
只读本次运行新增的范围——merge commit 在按钮被按下时才创建，不带 trailer，所以即使
分支上每个提交都签了，`main` 的那次运行依然失败。**用 rebase**，它不自己产生提交。

完整规则——job 跑的脚本、三种合并策略各自对 `main` 历史做了什么、以及为什么策略
之前的 merge commit 不构成反例——在 [Developer Certificate of Origin](#developer-certificate-of-origin)
下面。

### 谁来审查

forge 要求一次批准，来自任何有写权限、且不是作者的账号。机器能查的就这些——它没有
「谁是 reviewer」的概念。在此之上的约定：

* `hermes-reviewer` 审触及行为的改动；它的批准才是算数的那个。
* 改动由 `hermes-reviewer` 本人写时，`hermes-eng`、`hermes-ops` 和 owner 可以批准。

任何有写权限的账号都能查这一项：

```sh
curl -sS -H "Authorization: token ***" \
  "$HOST/api/v1/repos/byre/byre/branches/main" | grep -o '"required_approvals":[0-9]*'
# required_approvals:1     and separately: user_can_push:false
```

forge **不**强制的是*谁*来审查——批准白名单是关的。那个开关在 `/branch_protections/main`，
需要 owner 或 admin token（`write:repository` 会得到 403 `user should be an owner or have admin
permission of the repository`）。所以 reviewer 读不到它，这正是下面的角色分工写成约定的
原因，本文也没有任何东西依赖它。

reviewer 在评论里回答三个问题，而不是「looks good」：

1. 改动是否做到了描述里说的事，能否从 diff 里验证？
2. 它是否破坏了当前成立的东西——配置键、已文档化的行为、部署树？
3. 有没有未经验证的东西：没有命令支撑的断言，没有来源的数字？

### Tag 与发布

tag 从已在 `main` 上的提交创建。push 一个 `v*` tag 本身就是触发发布 workflow 的动作
（`on: push: tags`），所以「等发布 job 通过再打 tag」不可执行——tag 存在之前什么都不
会跑。可行的顺序是：合并 → push tag → 看 job → 失败就向前修并移动 tag，而不是留下一套
半发布的资产。

移动 tag 要两条命令，因为 `git tag -f` 只改本地 ref——远端仍指向旧提交，workflow 不会
再跑：

```sh
git tag -f v0.3.2 <new-commit>
git push --force origin v0.3.2      # the local move alone changes nothing remotely
```

tag 从来不是把代码送上 `main` 的途径。

发布资产必须能从它命名的 tag 重建。如果历史被重写过，每一份点名某个提交的已发布
`build-info.txt` 都会失效，不动点变成 **tag**，而不是提交哈希——这里当时是什么样子，
`docs/tag-map.md` 里记着；不要就地编辑已发布的资产。

### 两个不能走 PR 的操作

两者都作用于仓库本身，所以都需要在这份文件之外记录一个明确决定（工单、任务、评论串），
期间解除保护，事后立即恢复。

* **重写历史。** 重写过的 `main` 会让每一个记录在案的提交哈希失效；tag map 就是交付物。
* **恢复一个从 `main` 不可达的已删除分支。**

两种情况下要留下的证据，都是一次*失败*的 push——证明保护已经回来了。

### `main` 的历史现在是什么样 {#what-mains-history-already-looks-like}

从 `main` 可达的有 18 个 merge commit，其中 17 个不带 `Signed-off-by`。它们不是反对
上面那条规则的理由；它们正是这条规则被加进来的原因。`dco` job 早已在 `ci.yml` 里时，
其中两个（`6f54b7a`、`9ed7076`）在 17:40 和 17:41 落地——用按钮合的，那时保护还不存在。
现在不重写它们，是因为再动一次 `main` 会又让一批已发布的哈希失效，而没有任何好处
（第一次这样做付出了什么，`docs/tag-map.md` 记着）。

策略之后处于同样境地的提交不止一个，而且并非都是 merge commit。按从 `main` 可达的
一切来数——与上面计数用的同一全可达口径——策略提交到 `9352915` 之间有 39 个提交不带
`Signed-off-by`：16 个 merge commit，23 个普通提交。在 first-parent 线上，也就是
`git log --first-parent` 显示的那条，20 个不带：13 个 merge commit，7 个普通提交。

不存在某个窗口里策略已经存在而检查还没有：`dco` job 在 `94d5b52` 进入 `ci.yml`，与写下
策略的是同一个提交，所以这些计数里的每个提交落地时，job 都已在文件里。计数不说明其中
任何一个为什么被放过；那要逐提交查 API，不是这份文件能断言的事实。

这里给一整段的，范围比「所有未签名提交」窄，因为写一段的唯一理由，是重写那个提交会
损失仓库之外已经存在的东西。tag 恰好如此：从该提交构建的发布会记录一个哈希，重写会
同时让哈希和这份记录失效。策略之后有三个提交被 tag 点名——`0ee8c66`（`v0.2.0`）、
`76489ee`（`v0.3.1`）和 `9352915`（`v0.3.3`）——下面各有段落。其余 36 个在这里只计数、
不叙述：16 个 merge commit 和 20 个普通提交，没有一个被 tag 点名。

`0ee8c66` 是 `v0.2.0`，策略之后构建的第一个发布。它的 `build-info.txt` 点名 `d5b87cc`，
一个被 2026-11-17 的重写删掉的提交，于是 tag 和 `0ee8c66` 成了这个发布唯一还能重建的
依据（那次重写付出了什么，`docs/tag-map.md` 记着）。重写它会让 `v0.2.0` 什么都不指向。

`76489ee` 是 `v0.3.1`，2026-11-17 18:08 作为一个只有单个父提交 `9ed7076` 的普通提交
落地，没有 trailer。它自己的 push run 从未执行 `dco`：run 155 被下一次 push 取消，四个
job 都停在 `steps=0`，Gitea 在 commit-status 层把它报成 `failure`，描述是
`Canceled after 0s`。只看那一层会说门禁跑过了并拒绝了它；门禁其实从未跑过。让它成为
例外的是缺失的 trailer，不是一次红的运行——不像下面的 `9352915`，它的 run 243 确实
执行了 `dco`，并以 `missing or mismatched Signed-off-by` 失败。不重写它的理由同上：
`v0.3.1` 的发布资产是从 tag 构建的，把 tag 移到重写过的提交上，等于重新发布一个内容变了、
名字没变的东西。

第三个，`9352915`，是 2026-11-18 的 pull request #26 的 squash。它由 `hermes-ops` 撰写
并提交，消息带 `Co-authored-by`，不带 `Signed-off-by`，所以它的 push run 在 `dco` 上失败。
squash 是写这个分支的账号 `hermes-ops` 在 01:22:28 按下的——与审查账号的 rebase 请求
返回 HTTP 500 的同一秒。内容就是被批准的那个 head：`9352915^{tree}` 和 `f3360da^{tree}`
相等，所以改动本身没有问题。

三个事实决定拿它怎么办。重写 `main` 会又让一批已发布的哈希失效，那是上一段已经拒绝
支付的成本。重写也是 owner 的动作而不是贡献者的，因为它意味着解除分支保护：
`hermes-ops` 在这个仓库上读到的是 `permissions.admin=false`，所以执行 squash 的账号
无法重写它 squash 出来的东西。而放着不管在运行时没有任何代价——push run 以先前的 tip
为基线跑 `dco`，所以下一次 push 到 `main` 会从 `9352915` 往后检查，把 tip 变绿，这个
提交本身不用改。所以它留着，在这里登记。

本节每个数字都来自以 `9352915` 结尾的那个范围，所以 `main` 移动之后仍然可复现：

```sh
pol=$(git log -S 'Developer Certificate of Origin' --format=%H -- CONTRIBUTING.md | tail -1)
count_unsigned() { git rev-list "$@" | while read c; do
  git log -1 --format=%B "$c" | grep -qi '^Signed-off-by:' || echo x; done | wc -l; }

count_unsigned "$pol..9352915"                        # 39
count_unsigned --merges "$pol..9352915"               # 16
count_unsigned --no-merges "$pol..9352915"            # 23
count_unsigned --first-parent "$pol..9352915"         # 20  (13 merge + 7 ordinary)

# the three commits the paragraphs above are about: unsigned, after the policy, named by a tag
git tag | while read t; do
  c=$(git rev-list -n1 "$t")
  git merge-base --is-ancestor "$c" "$pol" && continue
  git log -1 --format=%B "$c" | grep -qi '^Signed-off-by:' || echo "$t $c"
done                                                  # v0.2.0 / v0.3.1 / v0.3.3
```

### 合并之后

删掉分支。写这份文件时，forge 上还留着十五个已合并的分支；内容已从 `main` 可达的分支
只是杂物，还让 `git branch -r` 无法用来发现真正在飞的东西。把它当作合并的一部分删掉，
不要「以后再说」。

如果历史被重写过，旧到新的 **tag map** 属于 `docs/tag-map.md`——在仓库里，而不是某个
运维的笔记里。一旦它点名的提交哈希不再存在，这份映射是唯一能让已发布的 `build-info.txt`
保持可追溯的东西。

### 当任务看板派生出你

分支、PR 和审查都是交付这个任务的一部分。一个以「提交到 main 了」结束的任务并没有交付：
它把工作留在没人能审查、下个改动就会覆盖它的地方。开 PR，把编号写进任务，让审查循环
把它关掉。

## 开 PR 之前

```sh
make fmt vet test
make lint          # uses golangci-lint when installed
go test -race ./...
```

### 如果 `ci / test` 失败在*下载*上

job 的 `GOPROXY` 来自仓库 secret `GOPROXY`（值不在这份文件里，因为能用的代理通常是
内网主机）。没有设置时，Go 回退到 `proxy.golang.org`，在这个集群里它拉较大的 module
zip 时会间歇性在中途返回 `EOF`：

```
internal/backend/kubernetes.go:15:2: k8s.io/api@v0.31.4:
  Get "https://proxy.golang.org/k8s.io/api/@v/v0.31.4.zip": EOF
internal/backend/kubernetes.go:24:2: k8s.io/client-go@v0.31.4:
  Get "https://proxy.golang.org/k8s.io/client-go/@v/v0.31.4.zip": EOF
... 19 such lines over 5 modules: k8s.io/api (1), apimachinery (8),
    client-go (7), gopkg.in/yaml.v3 (1), golang.org/x/crypto (2)
```

那是一处网络故障，不是你的改动：同一个提交在连续的运行里通过过也失败过。**重跑可能
就过了**，这也正是它容易被误诊成 flaky 代码的原因。

**区分修复与运气，看的是下载窗口，不是红变绿。** 在 job log 里，那一块
`go: downloading …` 行就是全部依赖拉取；给它计时：

| job | GOPROXY | 下载窗口 | 结果 |
|---|---|---|---|
| 623 | unset | 368.4 s | success |
| 639 | unset | 86.2 s | success |
| 643 | unset | 30.5 s | success |
| 627 | unset | 5.1 s, then `EOF` | **failure** |
| 655 | secret | **2.4 s** | success |

差两个数量级，才说明代理生效了。仅仅成功不算——网络恰好正常时，未设置的 `GOPROXY`
也会成功。

#### 设置它

`GET`/`PUT` `/actions/secrets` 需要 **owner 或 admin** token；`write:repository` 会得到
`403 user should be an owner or have admin permission`。所以贡献者既查不了也设不了，
也不该去试——用上面的下载窗口，需要改就找 owner。

```sh
# owner/admin only
curl -sS -X PUT -H "Authorization: token ***" -H 'Content-Type: application/json' \
  -d '{"data":"<proxy-a>|<proxy-b>|direct"}' \
  "$HOST/api/v1/repos/byre/byre/actions/secrets/GOPROXY"
```

**用 `|`，不要用 `,`。** Go 的规则（`go help goproxy`，以及
`src/cmd/go/internal/modfetch/proxy.go`）：逗号只在 **404 或 410** 之后才回退到下一条；
管道在**任何**错误之后都回退，包括本节讲的 `EOF` 和超时。用逗号，这个确切的故障会去试
第一个代理、死掉、永远到不了第二个——修复看起来生效了，实际什么都没变。对一个故意做死
的首个代理两种写法都测过：逗号退 1，管道到达第二个源并成功。

两件它修不了的事：

* **来自 fork 的 pull request 拿不到 secret**，于是 `GOPROXY` 为空，`proxy.golang.org` 的
  故障又回来了。从本仓库的分支提交，或者接受偶发的红。
* **失败时代理 URL 会出现在 CI log 里**（`Get "https://<host>/…"`），而 job log 仓库成员
  都能读。secret 让地址不进树，但不让它不进失败消息。

`make fmt` 就地重写文件（`gofmt -l -w .`），无论改没改都退 0——它格式化，不检查。
`make lint` 是**本地**门禁，不是机器门禁——CI 跑 `fmt vet`、`test`、`-race ./...`、`build`、
`render`、`dco` 和 `i18n`，golangci-lint 不在其中。CI 干净不等于 lint 干净。

## 添加一个 backend driver

1. 实现 `internal/backend.Backend`（`Acquire`、`Release`、`List`、`Adopt`）。
2. 在 `internal/config/config.go` 的校验里加上新的 `provision` 值及其必需字段——未知值
   必须继续失败。
3. 用假的 API 客户端加单元测试（单元测试里不连真集群）。
4. 加一个 `examples/<driver>/` 目录，放最小的、填好占位符的 manifest。
5. 在 `docs/handbook/architecture.md` §5 里写文档；如果它需要新的可调项，再写到
   `docs/handbook/backends.md` 和 `docs/handbook/operations.md`。

## 改动 lease 语义

任何触及 `ttl`、`grace`、续期或 adoption 的东西都需要 ADR（见 `docs-internal/adr/`）和一个对旧
行为失败的测试。两个永不回归的行为：

- `grace` 内的重连返回**同一个** instance；
- 过期的 lease 绝不把它的 instance 交给另一个 identity。

## 提交信息

`<area>: <imperative summary>` —— 例如 `lease: renew on channel open, not only on data`。
正文：先说为什么，再说改了什么，最后说怎么验证的。适用的地方引用 ADR。

## 报告 bug

包含：byre 版本（`byre -version`）、相关日志行（identity 前缀可以，完整密钥永远不行）、
provision 值，以及客户端是否使用 `ControlMaster`。

## 安全

不要为漏洞开公开 issue。把描述和复现步骤发到 `SECURITY.md` 里列出的维护者私密地址
（待该文件存在，M5）；在那之前，直接联系维护者。

## Developer Certificate of Origin

每个提交都必须签名（`git commit -s`），声明遵守 DCO 1.1：

```
Developer Certificate of Origin
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I have the right to submit it under the
    open source license indicated in the file; or
(b) The contribution is based upon previous work that, to the best of my knowledge, is covered under an
    appropriate open source license and I have the right under that license to submit that work with
    modifications, whether created in whole or in part by me, under the same open source license (unless
    I am required to submit under a different license), as indicated in the file; or
(c) The contribution was provided directly to me by some other person who certified (a), (b) or (c) and I
    have not modified it.
(d) I understand and agree that this project and the contribution are public and that a record of the
    contribution (including all personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with this project or the open source
    license(s) involved.
```

签名是一份声明，说明该贡献可以在 Apache-2.0 下分发（许可证 §5 已经授予了入站权利）；
它是记录，不是许可。

### 检查做了什么

CI 在每次运行新增的每个提交上跑这段：

```sh
base="${GITHUB_BASE_SHA:-${GITHUB_BEFORE:-HEAD~1}}"
bad=0
for c in $(git rev-list "$base..HEAD"); do
  author="$(git log -1 --format='%ae' "$c")"
  if ! git log -1 --format='%B' "$c" | grep -qi "^Signed-off-by: .*<$author>"; then
    echo "missing or mismatched Signed-off-by: $(git log -1 --format='%h %s' "$c")"
    bad=1
  fi
done
[ "$bad" = 0 ]
```

重写提交可能丢掉 trailer：`git commit --amend` 保留消息，但会改写消息的 rebase 不会，
所以两种操作之后都要再查一次 `git log -1 --format=%B`。

当提交消息里有一行 `Signed-off-by:`，点名与同一提交的 author 相同的地址时，该提交通过。
`-s` 从 author identity 写入那一行，所以它主要抓到的不是忘了加参数，而是一个谁都不认的
identity：`x <x@x>`、最初几个提交用的共享占位账号，或者一个由两个不同地址写成的分支。
以 agent-contributor 笔记里描述的角色账号提交，让 `-s` 去写 trailer，不要用
`-c user.name=` 或 `-c user.email=` 覆盖 identity。

范围是本次运行新增的，不是整段历史。pull request 运行以合并目标为基线，所以检查的是
分支自己的提交；push 运行以被 push 分支先前的 tip 为基线，所以在 `main` 上检查的就是
这次 push。

### 合并

merge commit 是一个新提交，所以它像别的提交一样被检查。forge 合并按钮写出的提交由点击
它的人撰写，不带 `Signed-off-by`，所以即使分支上每个提交都签了，`main` 的那次运行也
失败。2026-11-17，`main` 里十八个 merge commit 有十七个正因为这个原因失败。

`main` 受保护，贡献者对它的 push 会被拒绝（`user_can_push: false`），所以改动不是靠
本地合并再 push 结果落地的：决定 `main` 那次运行的是在 pull request 上选的合并策略。
为一次例外改动解除保护的操作账号自己写那个提交，它必须带自己的签名，因为 `main` 的
运行会像检查其他提交一样检查它。

- **Rebase 然后 fast-forward** 不自己产生提交：分支提交带着它们的 author 和 trailer
  到达，运行检查的范围全是已签名提交。用这一个。
- **Squash** 写一个新提交，由执行 squash 的人撰写，所以当该提交的消息带一个点名同一
  author 的签名时它通过门禁；只带贡献者 trailer 的 squash 消息不通过。
- **普通 merge** 写出上面那个未签名的 merge commit，把 `main` 上的 `dco` 变红。

分支保护只拦四个 `(pull_request)` context——`ci / test`、`ci / dco`、`ci / i18n`、
`ci / manifests`。所以「rebase，不要 merge」让 `main` 的历史保持已签名；它不阻止任何人
按合并按钮。抓这件事的是事后的 `main` push run。

带自己签名的 merge commit 会通过，但做一个就意味着直接写 `main`，那是分支保护禁止的
——那是运维动作，不是正常贡献的一部分。

### 策略之前

签名成为策略，是在加入 licence 和 NOTICE 文件的那个提交里（用
`git log -S 'Developer Certificate of Origin' -- CONTRIBUTING.md` 找它）。它之前的 31 个
提交全部未签名：24 个由 `keypod contributors`，项目改名前的占位账号；6 个由 owner 账号；
1 个由早期 reviewer 账号。最后七个没有一个按逐角色表的定义算角色账号——它们早于命名
规则。签名是作者本人作出的声明，所以现在无法代他们作出。策略之前的构建，可以从它
`build-info.txt` 里记录的 `commit` 认出来。

那段历史在运行时也重要，不只是整洁问题。计数以及不重写它们的理由，在下面的
[`main` 的历史现在是什么样](#what-mains-history-already-looks-like) 里；从这里推出来的是：
一个把 `main` 合并进来的分支会把未签名历史拉进范围并失败。改成 rebase 到合并目标上，
push 前先看 pull request 会看到什么：

```sh
git rev-list --count "origin/main..HEAD"
```

这数的是分支自己的提交——当 pull request 运行的 base 是分叉点时，它检查的就是这些。

策略从那个提交开始；在它之后无签名落地的提交是例外，而不是策略从未覆盖的情况，而这份
文件怎么处理一个例外，取决于有没有 tag 点名它。每个被 tag 点名的这类提交，都在
[`main` 的历史现在是什么样](#what-mains-history-already-looks-like) 里有一段，说明落地了
什么、怎么发生的、为什么不重写——写这份文件时存在三个，第四个就需要第四段。没有 tag
点名的那些在该节里计数，附上能复现计数的命令，不逐个叙述。
