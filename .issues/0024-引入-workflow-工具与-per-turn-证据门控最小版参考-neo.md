---
id: 24
title: 引入 workflow 工具与 per-turn 证据门控（最小版，参考 neo）
status: closed
priority: medium
labels: []
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

背景：参考 ../harness/neo 的可见性工作流实现（internal/workflow，189 行工具 + TUI 聚合块 + per-turn 证据门控），讨论后结论如下。

## 结论

- 值得移植的是**证据门控**（防模型没跑检查就宣称完成），不是 TUI 聚合块。qit 已有 dim 内层调用行 + steering + /history 覆盖「可见」诉求。
- 最小版不破坏缓存前缀：qit 请求里永远只有一个 run 工具，内层 JS 函数不进请求体。

## 最小版范围（约 200 行 + 测试）

1. internal/tools 新增 workflow JS 函数：action create/start/complete/fail/skip/clear，条目 id/text/requires_evidence；按 CLAUDE.md「Adding X → Code-mode function」路径：构造函数返回 *tools.Function（CodeSpec），在 buildAgent 注册。
2. 证据门控：tools.Env 或 ctx 挂 per-turn atomic bool；bash/write/edit 成功处置位；agent 在 turn 边界重置；requires_evidence 条目无证据时 complete 返回 {ok:false, next:...} 引导模型（参考 neo internal/tools/execution.go 的 WithTurnEvidence/HasTurnEvidence/recordTurnEvidence）。
3. 可见性白捡：每次 workflow 调用以 dim 行出现在 run 行下，与现有内层调用一致；不做聚合块、不做会话持久化（证据本就只活一个 turn，/resume 后清单消失语义自洽）。
4. 配套：rundoc 描述变化 → TestRequestBodiesPinned -update 刷新 goldens 并审 diff；readme「Code mode」函数清单；TestRunDescriptionReservedNames 覆盖新名字。

## 先验证再动手

目标模型（尤其 OpenRouter 小模型）是否稳定使用 workflow 工具：先只加工具、不加 prompt 引导，跑几天看使用率，再决定是否加引导。

## 明确不做（等真实反馈再说）

- ui.Printer 常驻聚合 checklist 块（大头工作：新渲染 + 测试）
- session 新 entry 类型及五处 reader 同步（Replay/Load、list.go、usage.go、render.go、subagent.go）

## 待确认

- qit 的 ctx 在 turn 边界的确切流向（做证据门控前需确认 Turn 传给 Tool.Execute 的 ctx 生命周期）。

风险：若模型不用 workflow 工具，最小版等于白加一个函数，故先观察使用率再补 prompt。
