---
id: 41
title: 'tools: 修复沙箱诊断与测试的语言环境依赖'
status: closed
priority: medium
labels:
    - bug
created: "2026-12-08"
updated: "2026-12-08"
closed: "2026-12-08"
---

在 Linux 中文环境下，`go test ./...` 的三个沙箱测试失败：`TestProjectModeSandboxesBash`、`TestReadOnlySandboxBlocksWrites`、`TestLinuxSandboxDeniesExec`。日志显示沙箱仍拒绝写入和执行，但 shell 返回「只读文件系统」或「权限不够」，与代码匹配的英文文本不同。

`internal/tools/project.go:334` 依赖英文错误文本添加 `project mode:` 提示，中文环境下会漏掉该提示。`internal/tools/readonly_test.go:183` 和 `internal/tools/readonly_test.go:307` 也依赖英文诊断，导致误报。临时验证命令：`LC_ALL=C go test -count=1 ./...` 和 `LC_ALL=C go test -race ./...`，本地均已通过。

验收：在中文和 `C` 语言环境下，三个测试均通过，且仍验证越界写入和执行确实被拒绝；项目模式在两种环境下都显示拒绝提示。不改变现有沙箱权限策略。

修复：同步项目模式命令以正退出码失败时显示通用写入限制提示，不依赖 shell 的诊断语言，也不把所有失败归因于沙箱。只读测试使用退出状态和文件是否存在来验证拒绝。Linux 上，中文和 C 环境下的三个定向测试均通过，中文环境的全量未缓存测试和 C 环境的全量竞态测试也通过。
