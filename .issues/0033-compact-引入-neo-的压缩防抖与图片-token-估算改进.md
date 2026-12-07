---
id: 33
title: 'compact: 引入 neo 的压缩防抖与图片 token 估算改进'
status: open
priority: low
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-07"
---

参照 neo internal/compact/summarize.go：1) growthFloor 1.2 —— 上下文相对上次压缩点增长不足 1.2 倍时跳过压缩，防抖（对照 qit 现有 thrash pause 决定取舍或简化实现）；2) 图片按固定 token 估算（约 1500/张）而非 base64 长度，避免大图误触发压缩（neo summarize.go:222-256）；3) 确认摘要失败路径的 usage 已记入 TypeUsage。改动集中在 internal/agent/compact.go。
