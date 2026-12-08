---
id: 25
title: bash 输出中段截断补恢复地址（归档到会话 spill）
status: closed
priority: high
labels:
    - enhancement
relations:
    related-to:
        - 23
        - 48
created: "2026-12-07"
updated: "2026-12-08"
closed: "2026-12-07"
---

背景：`internal/tools/bash.go` 的 `progressWriter` 只保留 head 512 KB + tail 512 KB，中段仅留一行 `[N bytes dropped]`，被丢的字节永久消失。模型想要中段只能重跑命令，而重跑等于再付一次全量 prompt。外层 `tools.go` 的 `capText` 早已对 cell / MCP / hook 输出做了「超限 head+tail + 全量落盘 + 给出 `Full output: <path>`」，唯独最内层的 bash 没有恢复地址。

参考 neo `internal/tools/outputarchive`（85 行）：在工具输出边界把超限内容写到会话私有目录，marker 里给出路径。qit 不需要内容寻址与去重，直接复用现成的 `Env.Spill` / `Env.outDir` 即可。

## 范围（约 20 行 + 1 测试）

- `progressWriter.trim()` 丢弃字节时追加写入 spill 文件（**不缓存全量输出**，只在真的发生截断时写盘，内存不涨）
- 结果文本的 marker 给出路径、原始字节数与已显示范围，措辞与 `capText` 保持一致
- `CodeSpec.Doc` 里 "redirect to a file for more" 改为指向该路径
- spill 目录不可用时保持现行为（只提示重定向），不报错

## 验收

- 测试：输出超过 head+tail 阈值 → 结果含归档路径、归档文件含中段字节、`truncated` 仍为 true；未截断时不产生文件
- `CodeSpec.Doc` 变化会改 `run` 的描述：跑 `go test ./internal/app -run TestRequestBodiesPinned -update` 并审 diff

## 明确不做

- 内容寻址 / 跨会话去重（neo 的 sha256 命名）：qit 的 spill 目录按会话隔离，重名无意义
- 更聪明的截断（诊断 preview、按语义挑行）：neo #166 实测「诊断 preview」对比「脚本内本地过滤」在 lookup 场景 prompt +67.3%、repeated +211%；#132 的 evidence-only 收益也不一致。qit 是 code mode 优先，本地过滤就是默认路径
- 请求级历史裁剪：#23 已实测为净亏损（未命中输入 +10.1%），维持默认关闭；本 issue 只动输出边界，不改请求历史
