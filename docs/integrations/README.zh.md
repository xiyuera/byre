---
title: "集成：把 byre 接进 agent runtime 与 CI 流水线"
description: "把 byre 接进 agent runtime 或 CI 作业的产品相关笔记——单独放这里，核心文档保持通用；含一个带增量文件同步的完整集成。"
---

# 集成

与具体产品相关的说明只放在这里。核心（代码、配置 schema、示例）保持通用：读者应该能在不知道有哪些客户端存在的情况下使用 byre。

## 一篇集成说明必须包含什么

1. **客户端在每个 session 里做什么**——它开几条 TCP 连接、是否用 `ControlMaster`、空闲超时是多少。这是唯一决定 `lease.ttl` 的东西。
2. **它怎么维持远端状态**——增量文件同步、一个工作目录、一份 env 快照。这决定了「一个 identity 一个 instance」这条规则是锦上添花还是硬性要求。
3. **它怎么认证**——用哪把密钥，以及这把密钥在重启之间是否稳定（不稳定的密钥在每次运行时都像一个新 identity）。
4. **配置**——精确的 `backends`/`identities` 块，带占位符。
5. **验证**——两次连接的测试（`hostname` 必须一致），加上一条真实的 workload 命令。

## 规则

- 不写真实主机名、namespace、镜像 tag、密钥路径或 identity 名。用 `<placeholder>`。
- 核心里不能有客户端专属的代码路径。如果某个客户端需要特殊处理，集成说明必须先证明光靠配置表达不出来。
- 每篇说明都要短到能在调 `ttl` 之前读完：如果读者看不出客户端的空闲超时是多少，这篇说明就是失败的。

## 现有的集成

| 客户端 | 说明 | 验证依据 |
|---|---|---|
| 带增量文件同步的 agent runtime（按调用 spawn 的 SSH backend、`ControlMaster`、300 s 空闲） | [`agent-runtime.md`](agent-runtime.md) | 真实集群里一个部署好的网关、非默认 identity、`docs/acceptance/2026-11-17-deploy.md` |
