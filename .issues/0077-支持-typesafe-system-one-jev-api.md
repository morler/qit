---
id: 77
title: 支持 TypeSafe System One (Jev) API
status: closed
priority: medium
labels:
    - feature
created: "2026-12-16"
updated: "2026-12-16"
closed: "2026-12-16"
change: xoyolwvokqlwuxnxtknmouunukkklkpw
---

添加 jev(state, questions, {model, assets, long_context}) code-mode 函数，通过 TypeSafe System One API 对状态做类型化分类判断。配置节 jev 支持自定义 endpoint 和 model，api_key / api_key_shell / TYPESAFE_API_KEY。未配置或在默认官方 endpoint 无 key 时行为、错误处理、只读模式拒绝、重试与密钥脱敏均需测试；更新 schema、readme、qit-config skill 及 guard tests。
