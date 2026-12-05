---
id: 17
title: 检查 regex stepBack 的槽位索引越界风险
status: in-progress
priority: high
labels:
    - bug
    - security
created: "2026-12-05"
updated: "2026-12-05"
---

来源：supercov 全量安全评审（快照 q_36308d0998f92dfe，liquid/d1.2；复核时以现有源码为准）。这处是核对 24 条 flagged 文件后认为值得验证的真实边界条件；其他安全命中均为 shell/JS/MCP 的显式执行能力、本地 CLI 路径或终端输出，属于设计预期或误报，不另建 issue。

待验证问题：internal/jsvm/regex/machine.go:82 的 stepBack(s, i) 先执行 i--，再在循环中最多检查 3 个后续字节；若调用方传入 i == 0，会写成 s[-1] 并 panic。该函数在 internal/jsvm/regex/subject.go:209 的 cursor.back 和 internal/jsvm/regex/machine.go:661 的回溯路径上被调用；目前未证明存在可达输入，因此先用“检查”而非“修复 bug”立项。

建议：为 stepBack 增加 i <= 0 的防御分支并写回归测试；同时检查所有调用点（用 rg 'stepBack' internal/jsvm/regex）是否已保证 i > 0，若已有不变量则把不变量写入测试名/辅助函数命名；确认 panic 不会泄漏到 JS 层成为未捕获异常。

验收：加入越界输入测试（空串、索引 0、代理对边界）后 regex/jsvm 测试全绿；若确认不可达，记录不变量并关闭 issue。
