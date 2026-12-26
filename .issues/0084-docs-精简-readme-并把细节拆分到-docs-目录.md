---
id: 84
title: 'docs: 精简 README 并把细节拆分到 docs 目录'
status: closed
priority: medium
labels:
    - docs
created: "2026-12-26"
updated: "2026-12-26"
closed: "2026-12-26"
change: txywqyvuxxzzwrnrkkrqsroppuwuyvnr
---

README 258 行过于繁杂，拆分出 docs/configuration.md、docs/code-mode.md、docs/usage.md、docs/external-tools.md，README 只保留概览、安装、最小配置、用法和文档链接；.gitignore 解除 docs/ 忽略；AGENTS.md 中的 readme 章节引用改为对应 docs 路径。保留来源说明。
