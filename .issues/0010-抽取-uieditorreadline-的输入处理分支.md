---
id: 10
title: 抽取 ui.Editor.ReadLine 的输入处理分支
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。该条目经源码复核确认为真实的可读性问题。

真实问题：internal/ui/editor.go:99 的 ReadLine 在一个约 90 行的循环里混合了 prompt 生命周期、中断/唤醒/按键通道选择、提交路径、EOF 的空行去抖、模式切换、外部 $EDITOR、清屏、apply、渲染与唤醒后空行判断；internal/ui/editor.go:232 的 apply 继续处理按键映射。报告给出 long_method 0.73，源码复核确认可读性问题成立。

影响：行编辑器是交互体验的核心，键盘事件与唤醒/中断的顺序敏感；现有结构增加修改输入处理分支的风险。

建议：把 ReadLine 中的按键处理（submit/EOF/mode/editor/clear）提取到独立方法，统一 Prompt 锁定与 FinishPrompt 的生命周期；为中断与唤醒组合补事件驱动测试（不要 sleep）。

验收：现有交互测试通过，ReadLine 函数体明显缩短，新增分支有对应测试。

## Note 2026-12-06

已把 ReadLine 的循环体拆成 nextEvent（等待按键/唤醒/中断）、handleKey（hook、Enter/EOF/模式切换/$EDITOR/清屏分支 + apply）、submitLine、lineEmptyAfterDrain、clearLine；ReadLine 只保留事件分发与唤醒空行判断，锁顺序和 FinishingPrompt 时序不变。新增 TestHandleKeyModeEditorAndClear（模式切换、编辑器成功/失败、Enter、清屏）与 TestClearLine；新增 runEditor 测试注入点。internal/ui、internal/app 测试与 task lint/test/security 全绿。
