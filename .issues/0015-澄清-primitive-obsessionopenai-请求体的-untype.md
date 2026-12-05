---
id: 15
title: 澄清 primitive obsession：OpenAI 请求体的 untyped map
status: closed
priority: low
labels:
    - quality
    - refactor
created: "2026-12-05"
updated: "2026-12-06"
closed: "2026-12-06"
---

来源：supercov 全量质量评审（快照 q_f3a4b4fc6af8e69a，liquid/d1.2；复核时以现有源码为准）。报告对 internal/llm/openai.go 给出 primitive_obsession 0.90，源码复核确认这是真实的轻度设计问题；同文件的 destination_from_input 0.60 是用户配置的 provider base_url，不是漏洞。

真实问题：internal/llm/openai.go:48 的 buildMessages()、:114 的 assistantMessage()、:149 的 buildBody() 直接用 map[string]any 和 []any 搭建请求体。这些结构承载模型消息、工具调用、缓存标记、推理配置等领域概念，但键名、类型与组合规则散落在多个函数中，只有 goldens（TestRequestBodiesPinned）能兜住整体形状；缺少中间类型让分支条件与字段含义难以一眼核对。

影响：provider 适配器的请求体必须 byte-stable，当前 map 结构让重构时很难看清“哪些字段属于哪一层”；新增字段时也容易遗漏某个分支。

建议：引入局部类型（如 oaMessage/oaContentPart/oaToolCall/oaRequestBody）或者至少集中键名常量，保持 JSON 序列化结果逐字节不变；更新 goldens 仅在有意为之时进行。

验收：TestRequestBodiesPinned 不改 golden 仍通过，provider 相关测试与 -race 测试通过。

## Note 2026-12-06

已用局部具名类型替换 buildMessages/assistantMessage/buildBody/imagePart 里的 map[string]any：oaMessage/oaTextPart/oaImagePart/oaImage/oaTool/oaToolFunction/oaBody/oaReasoning/oaStreamOptions/oaUsageFlag。字段按 JSON 键的字典序排列（encoding/json 对 map 键排序），因此输出逐字节不变：TestRequestBodiesPinned 未改 golden 通过，internal/llm 测试与 task lint/test/security 全绿。
