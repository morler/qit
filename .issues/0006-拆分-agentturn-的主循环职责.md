---
id: 6
title: 拆分 Agent.Turn 的主循环职责
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。本报告的项目级质量得分为 6.81（fair），102/172 文件有标记；该条目是逐项对照源码后确认的可读性/可维护性缺陷。

真实问题：internal/agent/agent.go:435 的 Agent.Turn 把强锁持有、轮次上限、最多三次自动压缩（进入时、轮中、上下文溢出重试）、图像淘汰、流式请求错误处理、拒绝回复回滚、工具执行、后台作业催促与等待、停止钩子、模式/变更备注等职责放在同一个约 85 行的主循环里。compactFailed / overflowRetried / nudged / stopActive 四个状态彼此关联但散落在循环局部变量里。

影响：这是核心对话循环，任何分支顺序调整都可能改变压缩、取消、重试、作业唤醒的行为；当前形态使这类改动难以局部验证。项目已有 guard test（TestRepair、TestCancelDuringToolsKeepsLogValid、TestSummaryRequestMatchesTurnRequest 等）覆盖协议不变量，但函数结构本身没有边界。

建议：把主循环拆成若干小方法（如 compaction/stream error handling/next-block decision），保持锁顺序（busy 再 mu）和现有消息日志顺序不变；为每条分支补/复用测试。

验收：行为与现有测试一致，函数体明显缩短，新增分支有对应测试。

## Note 2026-12-06

Turn 的四个互相牵连的状态（compactFailed/overflowRetried/nudged/stopActive）收进 turnState，主循环拆成 compactAtStart（进入时压缩）、compactMidTurn（轮中压缩）、retryOverflow（上下文溢出压缩并重试一次）、afterReply（工具执行/后台作业催促与等待/停止钩子，返回 next 或结束），以及 addTurnNotes 保持原样。锁顺序（busy 再 mu）、消息日志顺序、压缩失败只提示一次、拒绝回复回滚等行为均未改变，现有 guard 测试（TestRepair、TestCancelDuringToolsKeepsLogValid、TestSummaryRequestMatchesTurnRequest 等）全绿；task lint/test/security 全绿。
