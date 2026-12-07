---
id: 34
title: 'config: openai 适配器支持自定义 OpenAI 兼容 endpoint'
status: open
priority: low
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-07"
---

参照 neo custom/client.go:50-110 与 openrouter/client.go:31：允许 provider 配置自定义 baseURL 和 header，接入 vLLM/Ollama/反向代理等 OpenAI 兼容端点。qit openai 适配器改 baseURL + header 即可覆盖。config 键、schema.json、validate.go、readme Configure、TestSchemaMatchesConfig 同步。
