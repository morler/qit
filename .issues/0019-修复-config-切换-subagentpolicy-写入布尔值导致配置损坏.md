---
id: 19
title: 修复 /config 切换 subagent_policy 写入布尔值导致配置损坏
status: closed
priority: high
labels:
    - bug
created: "2026-12-06"
updated: "2026-12-06"
closed: "2026-12-06"
---

在 /config 菜单或 /config subagent_policy 切换 subagent_policy 时，toggleSetting 传给 config.SetValue 的是布尔值 true/false，写入配置文件的也是布尔值；但 Config.SubagentPolicy 是字符串枚举（off/proactive），严格解码失败，导致后续所有 qit 子进程（包括 subagent）启动即报 key "subagent_policy": expected a string, got a boolean。修复：切换时保存 config.PolicyValue(v) 字符串；加回归测试确认写出的配置可被重新加载、值随切换变化。
