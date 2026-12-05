---
id: 8
title: 复核 regex subject 的阈值命名与重复引用
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。该条目经源码复核确认为真实的命名/可读性问题；同报告中其他多数“magic values”是对 UTF-16/正则/字节级算法常量的误报，不单独立项。

真实问题（已更正）：subjCacheMin 实际定义在 internal/jsvm/regex/subject.go:16，并在 internal/jsvm/regex/regex.go:335 使用，不是未使用常量；checkEvery 与 backSteps 在 subject.go:218、223、263 三处直接使用，其中 checkEvery 同时是缓存检查间隔和锚点距离阈值，语义有重叠但不重复。step() 中的 0xED/0xA0/0xB0 是 CESU-8 边界编码常量，不应作为普通 magic value 处理。真正值得做的是确认 checkEvery 的双重职责是否影响锚点判断，必要时拆成两个具名常量。

影响：regex subject 的锚点缓存与 CESU 转换依赖字节级不变量；命名不清或未使用的常量增加修改风险。

建议：复核 checkEvery 的两处用法；若语义确实相同，仅做命名澄清，无需改动算法；若不同，拆分为 cacheCheckEvery 与 anchorMaxDistance，并分别验证 regex 的锚点选择与缓存写入行为。不要删除 subjCacheMin。

验收：零未使用常量，阈值语义可从名字直接读出；regex 测试与 oracle 保持全绿。

## Note 2026-12-06

复核结论：checkEvery 的两处用途语义不同——start() 中它是“距上次锚点足够近则直接复用”的按单位距离阈值，seek() 中它是“每推进多少字节保存一个检查点”的工作索引步长。已拆为 anchorReuseDistance 与 checkpointStride（值保持 1024，行为不变），regex 测试全绿；subjCacheMin 保留并确认在 regex.go 使用。
