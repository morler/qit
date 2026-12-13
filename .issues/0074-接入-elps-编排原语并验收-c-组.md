---
id: 74
title: 接入 ELPS 编排原语并验收 C 组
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

在 ELPS cell 上绑定 call、task、run-all。调度与轨迹复用 Go 宿主；不 fork ELPS、不改 reader、不接真实工具。

## 验收

- 运行共享契约用例：从 Lisp 描述任务，先筛选再显式执行，检查参数、输出顺序和逐项错误；调用轨迹证明未选中的任务从未执行。
- 覆盖值往返精度边界、跨 cell 持久状态、执行中取消，以及旧批次迟到后同一会话仍正常运行。验证 worker 不恢复或执行 Lisp 求值。
- 交付可由对照测试统一调用的 C 组入口；本任务仅执行确定性用例，不以通过契约测试代替能力审计。
