---
id: 69
title: 拆分 modernc 引擎扫描器的 globalize 函数
status: closed
priority: medium
labels:
    - refactor
    - quality
created: "2026-12-15"
updated: "2026-12-15"
closed: "2026-12-15"
---

Supercov 质量快照 q_145e38819a490d49 的源码复核发现：internal/jsvm/bench/eng/modernc/scan.go 的 globalize 负责 JS 词法扫描、模板字符串嵌套、正则与除法消歧以及 const/let/class 改写，多个可分离分支挤在一个 170 行函数里（long_method 0.94，另有 deep_nesting 0.61、complex_conditional 0.60）。该文件是 benchmark 工具，不影响 qit 运行时。

验收：把扫描状态和主循环拆成可独立阅读的步骤（字符串/正则/模板跳过、深度与模板栈维护、声明改写），行为逐字节不变；用现有 bench 测试与语料扫描输出对比确认无差异，bench 模块 go build/vet/test 通过。
