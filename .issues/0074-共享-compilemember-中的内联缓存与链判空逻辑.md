---
id: 74
title: 共享 compile_member 中的内联缓存与链判空逻辑
status: closed
priority: low
labels:
    - refactor
    - quality
created: "2026-12-15"
updated: "2026-12-15"
closed: "2026-12-15"
---

Supercov 质量快照 q_94d43a7d0a03c515 的源码复核发现：internal/jsvm/compile_member.go（duplicated_logic 0.61）中，namedGet 与 call 的成员 getter 重复实现同一段 shape/holder inline cache 命中逻辑；optional-chain 判空（isShort 或 optional && isNullish）也在 member、namedGet 与 call 多处重复。这是运行期热路径，重复后行为调整容易只改一处。

验收：把 IC 命中与可选的链判空抽成共享辅助函数，保持原有检查顺序与短路语义逐字节不变；jsvm 测试、task lint/test/security 全部通过。
