---
id: 37
title: 'jsvm: 支持 using 声明与 DisposableStack(ERMS)'
status: closed
priority: medium
labels:
    - feature
relations:
    related-to:
        - 40
created: "2026-12-08"
updated: "2026-12-08"
closed: "2026-12-08"
---

来源:对 dquickts 实现的分析。jsvm doc.go 将 using 列为 unsupported,但模型越来越多地生成 using/DisposableStack 风格代码。dquickts 用 4 个新 opcode + DisposableStack/AsyncDisposableStack 实现,约 600 行,语义封闭、体量小,适合移植到 jsvm。

实现要点:
1. using 声明:离开作用域时按声明逆序 dispose,dispose 抛错按规范处理(后续 dispose 仍执行,首个错误抛出);语法挂在变量声明上。
2. 配套内建:DisposableStack、AsyncDisposableStack(await using 涉及,可评估是否首期只做同步 using)。
3. 与现有中断/AbandonPending 交互:doc.go 已声明中断会 unwind 挂起的 async,需明确 using 清理在中断路径下的行为(建议:不保证执行,写入契约)。

验收:新增单测覆盖正常退出、异常路径、嵌套作用域、dispose 抛错;doc.go "Language"/"Unsupported" 段同步更新(移除 using 条目)。
