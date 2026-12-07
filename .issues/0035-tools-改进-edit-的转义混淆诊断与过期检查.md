---
id: 35
title: 'tools: 改进 edit 的转义混淆诊断与过期检查'
status: closed
priority: medium
labels:
    - bug
created: "2026-12-07"
updated: "2026-12-07"
closed: "2026-12-07"
---

分析发现模型反复 edit 失败主要是传参错误：把 JS 源码里的字面 \n 当成真实换行来匹配，或 old 内容与当前文件不一致；现有错误信息只说 old not found，不说明原因，模型会重复同类错误。建议：在 internal/tools/fs.go 的 applyEdit 失败前增加安全的归一化（检测 old 含字面 \n 而文件含真实换行时自动尝试一次），失败信息明确指出转义/上下文问题；并给 edit 加与 write 相同的 env.files.check 过期检查，避免其他进程改文件后被旧内容覆盖。另评估并行 edit 同一文件的快照/写入绑定：run cell 已按 pathKey 串行化同一路径的工具调用，配合 env.files.check 过期检查可避免并行 edit 互相覆盖，本次无需额外快照绑定。验收：新增单测覆盖字面 \n 归一化、明确错误提示、stale 检查；内部已有测试通过。
