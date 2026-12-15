---
id: 72
title: 消除正则 subject 的 hasCesu 临时状态
status: closed
priority: low
labels:
    - refactor
    - quality
created: "2026-12-15"
updated: "2026-12-15"
closed: "2026-12-15"
---

Supercov 质量快照 q_145e38819a490d49 的源码复核发现：internal/jsvm/regex/subject.go 的 subject.hasCesu 只在 cursor() 懒计算 cesu 字段后置位，属于只在对象部分生命周期有效的临时字段（temporary_field 0.85）。源码复核确认这是轻微的状态表达问题，目前未发现并发或计算错误；注意 sharedSubject 会复用 subject 对象，reset 已清空该字段。

验收：用空串表示尚未计算的 cesu 或在 reset 时一次性计算，去掉独立布尔字段；验证共享 subject 复用、非 Unicode 模式下的 astral 字符与复位行为不变，internal/jsvm/regex 与 jsvm 测试、task lint/test/security 全绿。
