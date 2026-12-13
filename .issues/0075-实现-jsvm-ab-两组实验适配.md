---
id: 75
title: 实现 jsvm A/B 两组实验适配
status: closed
priority: high
labels:
    - enhancement
relations:
    blocks:
        - 69
        - 77
    depends-on:
        - 72
    related-to:
        - 69
created: "2026-12-12"
updated: "2026-12-13"
closed: "2026-12-13"
---

## 范围

在实验环境接入同一模拟工具集：A 组保留当前 jsvm/run API（含异步、错误和并发用法）；B 组用 jsvm 调用与 C 组同语义的 call、task、run-all。不改生产入口，不为让 A 通过而改写现有 API。

## 验收

- 用现有 run 契约和测试核对 A 组行为；明确记录模拟替身与生产工具环境的差异。
- B 组运行与 C 组共用的语言无关契约用例；三组工具输入、输出、轨迹可用同一评分器，工具协议不按组偷换。
- 提供 A/B 统一实验入口，验证 per-task 重置、允许的跨 cell 状态、预算与迟到结果隔离。
