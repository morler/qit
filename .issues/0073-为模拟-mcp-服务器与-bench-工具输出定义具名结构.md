---
id: 73
title: 为模拟 MCP 服务器与 bench 工具输出定义具名结构
status: closed
priority: low
labels:
    - refactor
    - quality
created: "2026-12-15"
updated: "2026-12-15"
closed: "2026-12-15"
---

Supercov 质量快照 q_145e38819a490d49 的源码复核发现：internal/mcp/mcptest/fake.go（primitive_obsession 0.96，另有 complex_conditional 0.77）与 internal/jsvm/bench/harness/tools.go（primitive_obsession 0.96）用嵌套 map[string]any 构造 JSON-RPC 响应、工具定义和假议题节点。二者都是测试替身，暂未发现行为问题，只影响可读性与修改成本。

验收：为响应、工具定义与调用结果定义具名结构体或复用已有类型，输出的 JSON 字段集合与内容保持不变；internal/mcp 与 bench 模块测试通过，bench 模块 go vet 通过。
