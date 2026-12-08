---
id: 34
title: 'config: openai 适配器支持自定义 OpenAI 兼容 endpoint'
status: closed
priority: low
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-08"
closed: "2026-12-08"
---

参照 neo custom/client.go:50-110 与 openrouter/client.go:31：允许 provider 配置自定义 baseURL 和 header，接入 vLLM/Ollama/反向代理等 OpenAI 兼容端点。qit openai 适配器改 baseURL + header 即可覆盖。config 键、schema.json、validate.go、readme Configure、TestSchemaMatchesConfig 同步。

核对：OpenAI Chat Completions 已支持 provider 级 base_url 与 headers，配置结构、校验、schema 和 README 均已有覆盖。新增 TestHeadlessOpenAICompatibleProvider，使用本机模拟服务验证无 API key 时仍可根据配置向自定义路径发送请求，自定义头与会话占位符正确传递，并解析流式回复。全量未缓存测试、定向竞态测试和请求体 golden 测试通过。未修改运行时代码。
