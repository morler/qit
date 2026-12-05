---
id: 2
title: 支持 opencode go api（自定义 provider 请求头，如 x-opencode-session）
status: closed
priority: high
labels:
    - feature
created: "2026-12-05"
updated: "2026-12-05"
closed: "2026-12-05"
---

参考 harness/neo 的 custom provider headers 支持：providers.<name> 增加 headers 配置（支持 {session_id} 占位符），随每个请求发送，使 OpenCode Go 等网关可用。
