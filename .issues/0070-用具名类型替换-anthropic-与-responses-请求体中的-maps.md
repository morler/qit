---
id: 70
title: 用具名类型替换 Anthropic 与 Responses 请求体中的 map[string]any
status: closed
priority: medium
labels:
    - refactor
    - maintainability
created: "2026-12-15"
updated: "2026-12-15"
closed: "2026-12-15"
---

Supercov 质量快照 q_145e38819a490d49 的源码复核发现：internal/llm/anthropic.go（primitive_obsession 0.88）与 internal/llm/responses.go（primitive_obsession 0.85）仍用 map[string]any 构造请求体、消息与内容块，与 #15 已修掉的 openai.go 是同一模式。源码复核确认这是轻度的设计问题，不是漏洞。

验收：按现有 #15 的做法，用局部具名类型替换 buildBody/messages/content 等路径上的 map[string]any，字段保持原有 JSON 键与字典序，请求体逐字节不变；TestRequestBodiesPinned 不修改 golden 通过，internal/llm 测试与 task lint/test/security 全绿。
