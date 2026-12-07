---
id: 30
title: 'prompt: 项目指令文件按仓库根到 cwd 的祖先链发现（monorepo）'
status: closed
priority: medium
labels:
    - feature
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

当前 ProjectRoots（internal/agent/prompt.go:63）只取 git 根 + cwd 两级。参照 neo internal/projectctx/projectctx.go:40,136：收集仓库根到 cwd 链上每一级的指令文件（CLAUDE.md/AGENTS.md 等），按外层→内层顺序拼接注入，monorepo 子目录任务能带上前层约定。loadInstructions（prompt.go:194）已按内容 hash 去重可复用。注意：祖先链内容必须仍落在项目缓存块，不得进 static 块（TestStaticPromptIsDirectoryFree、TestSystemPromptStaticPartIsDirectoryFree 需通过）。
