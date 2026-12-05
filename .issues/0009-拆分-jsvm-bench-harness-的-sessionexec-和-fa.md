---
id: 9
title: 拆分 jsvm bench harness 的 Session.exec 和 fakeTools
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。这两处是逐项对照源码后确认的真实可读性问题；报告中的其他 bench 相关“magic values/unescaped output”多为基准脚本常量或终端输出，不单独立项。

真实问题：
- internal/jsvm/bench/harness/session.go:141 的 Session.exec 在同一函数里处理超时监听、goroutine 状态机、Eval、Drain、队列事件、结果事件、epoch 过滤、取消、VM Reset 与输出汇总，是典型的长方法（报告 long_method 0.87）；
- internal/jsvm/bench/harness/tools.go:51 的 fakeTools 把 sleep/read/write/edit/bash 全部塞进一个 switch，路径解析、行切片、写入权限与进程组清理混在一起（报告 injection/path/exec 均为设计预期，但结构可读性差）。

影响：harness 是 JS 语义基准的可信基础；执行器逻辑难以局部验证会让基准结果的可信度下降。

建议：将 Session.exec 的事件循环按职责拆成 eval/drain/handleEvent/finish；给 fakeTools 每个工具一个独立函数并集中 resolve() 的路径约束；保留现有输出格式与 epoch 语义。

验收：bench 自测和现有 jsvm 测试通过，拆分后函数体明显缩短。

## Note 2026-12-06

Session.exec 已拆成 newInterruptWatch（ctx 取消时只中断一次）+ finish/interrupted、settle（Drain/结束/待决/事件循环）、settleDeterministic（虚拟工具队列）、settleResult（共享结果通道，含 epoch 过滤）；exec 只保留状态重置、Eval 与收尾。fakeTools 的 switch 改为 fakeToolFuncs 表 + toolSleep/toolRead/toolWrite/toolEdit/toolBash/toolMCP/toolFail（路径解析统一走 resolve，bash 超时时长命名为 bashTimeout）。bench 模块 build/vet/test 与根模块 task lint/test/security 全绿。
