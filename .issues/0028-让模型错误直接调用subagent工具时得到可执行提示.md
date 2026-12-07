---
id: 28
title: 让模型错误直接调用subagent工具时得到可执行提示
status: closed
priority: high
labels:
    - bug
    - subagent
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

## 现象

模型把 `subagent` 当成独立工具直接发起工具调用时，qit 返回 `unknown tool "subagent"`，当前提示虽有 `call await subagent(...) inside run` 的字面指引，但模型仍会重复同类错误或在失败后无法恢复；对于 `run` 是唯一工具的代码模式，这类调用错误的修复路径不够清晰。

## 原因

- `internal/app/run.go:346` 只向模型注册一个工具 `run`；`subagent` 只是 `internal/tools/run.go:166` 注入到持久 JS VM 的全局异步函数。
- 外层工具调用名不是 `run` 时，`internal/tools/tools.go:221` 只生成一行静态文字，没有把可复制的正确调用示例、参数格式或“不要作为独立工具调用”的约束明确写入工具结果。
- 子代理自身不会注册 `subagent`（`internal/app/run.go:338`），`-no-tools` 模式没有工具（`internal/agent/agent.go:227`），这些分支目前共用含糊的 `subagents are not available here` / `unknown tool` 文本。

## 目标

当模型（包括被委派的子代理）把 `subagent` 或任意内层函数当成独立工具调用时，工具结果必须：
1. 明确说明 qit 只暴露 `run`，内层函数必须在 `run` 的 JS 代码里用 `await <name>(...)` 调用；
2. 给出可直接复制的最小 JS 示例，例如 `await subagent("调研 ...")`，并说明 `subagent` 返回字符串且必须使用 `await`；
3. 对子代理进程和 `-no-tools` 模式分别给出准确原因，不再复用误导性的通用提示；
4. 不破坏已有 `TestRequestBodiesPinned`，不能改动固定工具描述字节；提示只放在工具结果文本中。

## 验收

- `internal/tools` 测试覆盖：直接调用 `subagent`、`edit` 等内层函数得到的 tool_result 文本包含正确 JS 调用指引；未知名字仍保持简短错误。
- `internal/app` 或 `internal/agent` 测试覆盖：子代理环境 / `-no-tools` 下对 `subagent` 的错误提示准确。
- `go test ./...`、`go vet ./...`、`task ch`、`go test -race ./...` 通过；`TestRequestBodiesPinned` 与固定地板相关测试不需要更新 golden。
