---
id: 38
title: 'jsvm: 补齐 atob/btoa、DOMException、performance、queueMicrotask'
status: closed
priority: low
labels:
    - feature
created: "2026-12-08"
updated: "2026-12-08"
closed: "2026-12-08"
---

来源:对 dquickts 实现的分析。模型常写的 Web 平台 API 在 jsvm 里缺失,导致 run cell 里调用即 ReferenceError。这些都是几十行级别的小补齐:
1. atob/btoa:按规范做 base64 与 latin1 互转,非法输入抛 InvalidCharacterError(DOMException)。
2. DOMException:name + message,继承 Error 语义(或至少 name 可读),至少覆盖 InvalidCharacterError 等常用 name。
3. performance.now:单调时钟(参照 dquickts:快照/恢复语义不适用,只需 process 内单调)。
4. queueMicrotask:入队微任务,与现有 RunJobs 模型对齐。

注意:逐个补齐时保持 Value 24 字节约定与宿主字符串约定(doc.go 的 sanitise 规则),btoa 对非 latin1 字符抛错而非静默替换。

验收:新增单测覆盖各 API 的正常与非法输入;doc.go "Language" 段同步更新。
