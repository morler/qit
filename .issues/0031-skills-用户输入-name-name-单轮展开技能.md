---
id: 31
title: 'skills: 用户输入 $name / /name 单轮展开技能'
status: closed
priority: medium
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-08"
closed: "2026-12-08"
---

当前技能全文进缓存块，模型需自觉读取。参照 neo internal/skills/skills.go:252-282：用户输入中的 $name 正则匹配已加载技能名，把技能正文注入本轮 user 消息；/name args 形式附带 Arguments 段。注入目标是消息而非 system prompt，不破坏缓存前缀。与现有 slash command 命名冲突时需定义优先级。
