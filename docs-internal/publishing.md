# 什么文档发布，什么不发布

站点 https://byre.xiyuera.site:8443/ 由 `mkdocs.yml` 从 **`docs/` 一个目录**构建。`docs_dir: docs`
是这条边界的全部机制：**`docs/` 下的一切都会发布，`docs-internal/` 下的一切都不会。**

这条边界不是靠人记得，是靠目录：一个文件放在哪，就等于它的可见性。所以下面每个重要判断都落成
「放哪里」+「怎么自动发现放错了」。

## 两个维度：读者 × 可见性

`docs-internal/` 不是「一堆杂项」，它按读者分了三类，和 `docs/` 里发布的东西一一对应：

| 读者 | 他们的问题是 | 公开（`docs/`，构建进站点） | 私有（`docs-internal/`，只在仓库里） |
|---|---|---|---|
| **用户** | 「我怎么用它解决我的问题」 | `getting-started/`、`examples/`、`handbook/operations.md`、`handbook/troubleshooting.md`、`limits.md`、`roadmap.md`、`integrations/` | —（用户文档一律公开） |
| **开发者** | 「我要改这段代码，改之前必须知道什么」 | `contributing.md`（怎么提交）、`handbook/architecture.md`、`handbook/backends.md`（系统怎么组成） | **`adr/`**（每个决策及其反转条件）、`acceptance/`（验收记录）、`release.md`、`rename-to-byre.md`、`tag-map.md` |
| **Agent** | 「我要在这个仓库里干活」 | — | `agents/`、`contributing-from-agents.md`、`i18n.md`、`ci-mirror.md` |

## 判据一句话

> **它回答「怎么用」，还是回答「为什么是这样 / 我们当时怎么想的」？**

前者公开。后者私有。

这条判据能一次解释所有已定的边界：

- `handbook/architecture.md` **公开** —— 它讲「系统由哪些部分组成」，读者要评估它是否符合自己的环境。
- `adr/` **私有** —— 它讲「当时的备选方案是什么、为什么否决、代价是什么、什么条件下会反转」。这是给改代码的人的，不是给用工具的人的。
- `acceptance/` **私有** —— 它是某一天某台集群的实测记录，随环境失真，且含内网细节。
- `limits.md` **公开** —— 「明确不做什么、为什么」，这是用户决定要不要采用的关键信息，而且它诚实。
- `agents/` **私有** —— 它描述的是 agent 在这个仓库里的行为约定。

## ADR 为什么不发布（具体理由，不只是分类）

1. **读者不对。** `adr/index.md` 自己写着 "read the one named in a code comment if you are changing
   that piece" —— 是给改那一块代码的人。
2. **它含缺陷历史与内部名。** 例如 "two identities lost their terminals for 28 minutes on 2026-11-27"、
   profile 名、pod 名。对用户没用，对维护者是关键上下文。
3. **它是证据，翻译与改写都会使它失真。** 这条已经写在 `i18n.md` 里：decision record 和 acceptance
   log 是 evidence，a translated quote is not evidence —— 所以 ADR **保持英文单语**，也不为 SEO 改写。
4. **ADR 的价值不因不发而减少。** 认真评估的人会去读仓库；把设计理由放在站点首页附近，反而会稀释
   「这是给使用者看的」这个信号。

## 边界怎么自动守住

三条门禁，任何一条红都说明边界被破坏：

1. **`mkdocs build --strict` 零告警。** 公开文档里出现指向 `adr/` 的链接会在这里红 —— 因为它们已经
   不在 `docs_dir` 里了。这条同时保证了「公开文档不会给读者一个点不进去的链接」。
2. **产物断言：构建出的站点里不得存在 `adr/` 路径。** `check-doc-links.py` 与 CI 都跑；`docs_dir`
   只有 `docs/`，所以这条只在有人把目录放回去（或加 `exclude_docs` 写错）时才红。
3. **每个 `docs/**/*.md` 都必须在 `mkdocs.yml` 的 nav 里出现，或者被显式列为「有意不导航」。**
   这条抓的是反方向：一个页面被发布了但没有入口 —— 2026-12-03 的 `adr/index.md` 正是这种
   `navigation.indexes` 造成的形态。**要么给它一条路，要么把它移出去。**

第 3 条的精神值得写下来：**「发布」与「可达」是两件事，站点上一次真实的失败是前者成立而后者没有。**

## 什么时候该把东西从 `docs/` 移到 `docs-internal/`

- 它开始积累**内部专有名词**（profile 名、集群名、pod 名、内网地址）。
- 它记录的是**某一次**的实测，而不是稳定的行为。
- 它回答的是「为什么」而不是「怎么用」。
- 有人在一次性的对话里问出了它，而面向用户的页面其实不需要它。

## 翻译范围跟着这条边界走

`i18n.md` 里的翻译表与本文件同源：**只翻译 `docs/` 里公开、且用户先会打开的那些页面**。
`docs-internal/` 下的任何东西都不翻译 —— 包括 ADR，即使它很长、看起来很值得翻。

理由不是工作量，是**证据不能转述**，以及**没人维护的翻译比诚实回退到英文更糟**。
