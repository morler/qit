---
id: 82
title: 'fix(docs): Agent/Task hook tool_input.profile 文档过度承诺'
status: closed
priority: medium
labels:
    - bug
    - docs
created: "2026-12-26"
updated: "2026-12-26"
closed: "2026-12-26"
change: ukovrzkosoxzvxtnyxvlqvnrlrtsrzwq
---

readme.md:60 与内嵌 qit-config SKILL.md:34 无条件声称 Agent/Task hook 能看到 tool_input.profile，但 HookCall 只透传原始参数（Function.Unwrap 为 nil），默认 profile 在 tool 执行时才计算（tools/subagent.go:102-107），模型不传 profile 时该字段缺失。修正两处文档措辞，并补充测试覆盖该行为。
