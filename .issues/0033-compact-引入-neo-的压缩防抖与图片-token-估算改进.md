---
id: 33
title: 'compact: 引入 neo 的压缩防抖与图片 token 估算改进'
status: closed
priority: low
labels:
    - feature
relations:
    related-to:
        - 68
created: "2026-12-07"
updated: "2026-12-12"
closed: "2026-12-08"
---

参照 neo internal/compact/summarize.go：1) growthFloor 1.2 —— 上下文相对上次压缩点增长不足 1.2 倍时跳过压缩，防抖（对照 qit 现有 thrash pause 决定取舍或简化实现）；2) 图片按固定 token 估算（约 1500/张）而非 base64 长度，避免大图误触发压缩（neo summarize.go:222-256）；3) 确认摘要失败路径的 usage 已记入 TypeUsage。改动集中在 internal/agent/compact.go。

实现：自动和空闲压缩在已有阈值之外，还要求上下文比上次成功压缩后的估算值增长至少 20%。保留原有的压缩抖动暂停机制，手动压缩和溢出恢复不受增长条件限制。图片沿用现有的按尺寸、有上限的估算，不改成固定 1500 token；回归测试验证内联图片和工具附图的估算均不随 base64 长度变化。现有记账测试确认摘要失败写入 TypeUsage。
