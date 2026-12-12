---
id: 68
title: 共享请求用量与压缩的 token 估算公式
status: closed
priority: low
labels:
    - maintainability
relations:
    related-to:
        - 23
        - 33
created: "2026-12-12"
updated: "2026-12-12"
closed: "2026-12-12"
---

Supercov 质量快照 q_c16caa63e6a7f8e2 的源码复核发现：internal/agent/requestusage.go:81–87 的 measureBlock 与 internal/agent/compact.go:169–175 的 msgTokens 分别实现了 blockChars 加 Raw/Input 字节数后除以 4 的估算。重复公式可能导致未来修改只覆盖一条路径，目前未发现计算错误。

验收：共享计数字节规则，保留请求前缀按块取整、压缩按消息取整的现有行为；验证普通文本、Raw/Input 以及图片的估算不变。
