---
id: 16
title: 澄清 primitive obsession：hook payload 的 untyped map
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。报告对 internal/agent/hooks.go 给出 primitive_obsession 0.77，源码复核确认这是真实的轻度设计问题；同文件的 injection/unsafe execution 是用户显式配置的 hook 命令，属于设计预期，不是漏洞。

真实问题：internal/agent/hooks.go:203 的 run() 接收 payload map[string]any，并在 :244 直接写入 session_id/transcript_path/cwd/hook_event_name/permission_mode；工具调用 payload 由 tools.HookCall 构造，键名与值类型没有集中类型表达。命令通过 sh -c 执行，用户配置可见，但 map 结构让 hook 事件字段的兼容性约束只能靠单测和文档推断。

影响：hooks 跟随 Claude Code 的字段语义，键名错误会让 hook 静默拿到错误数据；当前结构难以从签名看出 payload 的必需字段。

建议：引入具名 payload 结构或集中键名常量，保留 JSON 字段顺序/内容与现有测试一致；更新相关注释/文档时说明事件字段契约。

验收：hooks 测试全绿，payload JSON 逐字段与现有输出一致；no comments 约定下用命名而非注释表达契约。

## Note 2026-12-06

已把 hook 的 payload 从 map[string]any 改为具名 hookPayload 结构（含 toolResponse 子结构）：公共字段 cwd/hook_event_name/permission_mode/session_id/transcript_path 恒发，事件字段用指针 + omitempty。JSON 字段集合与内容保持不变，新增 TestHookPayloadFieldContract 固定 PreToolUse/PostToolUse/UserPromptSubmit/Stop 的字段契约；agent 测试与 task lint/test/security 全绿。
