---
id: 29
title: 'llm: Google Gemini 原生适配器'
status: closed
priority: medium
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

参照 neo 项目 internal/llm/google/client.go：x-goog-api-key 头认证；effort 映射到 thinkingBudget（:176）；保留 thoughtSignature 块供后续轮回放（:234）。复用 qit 现有 SSE/重试/流式基础设施，新增 internal/llm/gemini.go。完成后按 CLAUDE.md Provider adapter change 流程：单测 + 更新 TestRequestBodiesPinned goldens（internal/app/testdata）。config 需新增 gemini provider 相关键（schema.json、validate.go、applyDefaults、readme Configure、qit-config SKILL.md）。
