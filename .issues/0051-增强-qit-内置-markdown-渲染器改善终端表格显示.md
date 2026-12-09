---
id: 51
title: 增强 qit 内置 Markdown 渲染器，改善终端表格显示
status: closed
priority: high
labels:
    - enhancement
    - ui
created: "2026-12-09"
updated: "2026-12-09"
closed: "2026-12-09"
---

## 背景
现有流式 Markdown 渲染器已支持基本表格，但表格超过终端宽度时直接退回原文，省略首部竖线的合法表格也无法识别，影响中文及长内容的阅读体验。

## 实现范围
- 根据终端宽度动态分配列宽，支持单元格自动换行，不截断内容。
- 使用清晰的 Unicode 表格边框，保留列对齐、粗体、行内代码和 ANSI 样式。
- 复用现有显示宽度计算，正确处理中文及宽字符。
- 支持省略首尾竖线的合法 Markdown 表格，避免误识别普通文本及代码块。
- 极窄终端无法容纳表格时，降级为纵向键值列表。
- 保持流式输出兼容、推理内容暗色显示，以及非 TTY 原文输出不变。
- 优先增强内置实现，不引入第三方依赖。

## 验收标准
- 标准表格、宽表格、中文、ANSI 样式及窄终端均正确显示，内容不丢失。
- 覆盖流式分块、表格结束、工具输出前刷新、非 TTY 和非法表格回退的回归测试。
- 运行 go test ./internal/ui 和 task ch，检查通过。

## 相关代码
- internal/ui/table.go
- internal/ui/markdown.go
- internal/ui/markdown_test.go
- internal/ui/printer.go
