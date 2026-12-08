---
id: 32
title: 'subagent: 只读 inspect 模式与会话级配额'
status: closed
priority: medium
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-08"
closed: "2026-12-08"
---

参照 neo internal/subagent/supervisor.go:76,163：1) subagent() 增加可选参数（如 {profile, effort, inspect}），inspect 时以只读模式运行子代理（复用现有 -read-only 路径/mode flag），供探索类任务安全并行；2) 会话级子代理计数上限（neo 每会话 20 个）防失控。改动 internal/tools/subagent.go、internal/config/subagent.go（SubagentChoices），需更新 rundoc goldens。
