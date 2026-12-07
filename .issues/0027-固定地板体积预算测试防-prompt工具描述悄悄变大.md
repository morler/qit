---
id: 27
title: 固定地板体积预算测试（防 prompt/工具描述悄悄变大）
status: closed
priority: low
labels:
    - enhancement
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

背景：qit 用 `TestRequestBodiesPinned` 钉住了请求字节的**稳定性**，但没有钉住**体积**。系统提示、技能目录、工具描述的增长不会被任何测试拦下，而是每一轮悄悄付费。neo 在 `cmd/neo/performance_test.go` 卡了四道字节门（核心 prompt 1,400 / chat prompt 3,000 / 固定地板 8,500，实测 8,259 B ≈ 2,065 tok / 开 script 10,000），并把同一组数字抄进文档，让门禁与文档不会各自漂移。

## 范围（约 15 行测试）

- `internal/app` 新增一个测试：断言「静态系统块 + 生成的 `run` 描述 + 内建技能目录」总字节 < 阈值
- 阈值取首次实测值加余量，写死在测试里；增长即 review 失败
- 在 CLAUDE.md 的「Invariant → guard test」表加一行

## 验收

- 正常仓库通过；临时加一段长 prompt 会使测试失败（确认阈值真的生效，而不是永不过界的常数）

## 明确不做

- 逐组件细分预算：qit 是单工具 + code mode，一层就够
- 引入 neo 的 `scripts/bench.py` fixture 双臂跑测框架：本 issue 只要一道静态门禁

相关：neo 同一原则下否掉了「给压缩摘要请求的加工具结果预算」（#134，摘要请求 −98% 输入但 3/3 丢掉失败原因），qit 现在只在 overflow 重试时 clip，属折中，勿动。
