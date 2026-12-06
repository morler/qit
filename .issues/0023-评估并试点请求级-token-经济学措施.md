---
id: 23
title: 评估并试点请求级 token 经济学措施
status: open
priority: high
labels:
    - enhancement
created: "2026-12-06"
updated: "2026-12-06"
---

## 背景

长时间编码会话中，测试日志、构建输出和搜索结果首次进入历史后，后续请求仍可能重复发送完整内容。qit 已在 run 返回前限制输出，并支持持久 JS VM、缓存统计和上下文压缩。需要评估请求级裁剪的净收益，同时保护缓存前缀和信息可恢复性。

## 目标

为 qit 引入一套可验证的 token 经济学措施，优先完成请求级用量诊断，再试点可恢复的旧工具结果裁剪。

## 范围

- 记录单次请求的工具结果体积、裁剪前后 token 估算、缓存前缀变化和裁剪原因
- 区分普通请求、重试、压缩请求及其费用归因
- 在请求发送前对已完整呈现、明确可识别的旧成功测试或构建长日志生成可恢复摘要
- 将完整内容保存到会话私有目录，并在摘要中保留按范围读取的引用
- 首版保护失败结果、当前文件读取、diff、图片和混合输出
- 保持持久会话历史原样，裁剪只作用于当前请求
- 保留 provider 缓存语义，并在必要时根据缓存重建成本延迟应用裁剪

## 验收

- 短会话、长会话、热缓存和冷缓存均有覆盖
- 使用相同模型、端点、推理档位和任务完成 A/B 对比
- 以每个成功任务的总费用作为主要指标，同时记录成功率、耗时、缓存读写、缓存前缀重建、额外重读和压缩次数
- 有测试覆盖摘要可恢复、保护规则、请求历史不变、缓存边界和失败路径
- 明确报告实测节省比例。若收益不足或影响任务成功率，保留诊断并关闭默认裁剪

## 参考实现

- Chord 请求级上下文裁剪：/var/home/msc802/code/go/chord/internal/agent/request_reduction_prepare.go
- Chord 缓存重建成本判断：/var/home/msc802/code/go/chord/internal/agent/context_reduction_cost.go
- Chord 上下文管理说明：/var/home/msc802/code/go/chord/docs/context-management.md
- qit 请求入口：internal/agent/agent.go
- qit 工具结果：internal/tools/cellout.go、internal/tools/rundoc.go
- qit usage 统计：internal/app/usage.go

## 实施顺序

1. 先增加请求级诊断和指标
2. 基于指标选择 provider 和裁剪阈值
3. 实现最小可恢复裁剪试点
4. 完成 A/B 测量后决定是否默认启用
