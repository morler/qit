---
id: 71
title: 搭建无 cgo 实验模块和 ELPS 持久 cell
status: closed
priority: high
labels:
    - enhancement
relations:
    blocks:
        - 69
        - 72
        - 73
    related-to:
        - 69
created: "2026-12-12"
updated: "2026-12-12"
closed: "2026-12-12"
---

## 范围

新建独立实验模块，锁定 ELPS v1.106.0。只实现 ELPS 求值适配和测试入口，不 fork、不改 reader、不装真实工具；不改 qit 的主模块、生产 run 或发布流程。

## 验收

- 提供 CGO_ENABLED=0 的构建和测试命令；记录模块边界和依赖版本。
- 用确定性测试覆盖同一会话的全局状态、闭包跨 cell 调用、同名重声明及新会话隔离；验证报错前已经完成的写入保留。
- 覆盖求值步数耗尽与 context 取消；两者后续均能在同一会话执行新 cell。用受控同步点触发取消，不靠 sleep 猜测时序。能力与累计内存不在本任务宣称已收口。
