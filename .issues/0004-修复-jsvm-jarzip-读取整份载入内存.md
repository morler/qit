---
id: 4
title: 作废：原描述误判仓库存在 jsvm jar/zip 包
status: wontfix
priority: medium
labels:
    - bug
created: "2026-12-05"
updated: "2026-12-05"
closed: "2026-12-05"
---

作废：原描述误判仓库存在 jsvm jar/zip 包

核实记录：此前的描述基于对源码的误读，已作废。

来源：supercov 全量评审（quality q_f3a4b4fc6af8e69a / security q_36308d0998f92dfe）。逐项核对源码后，仅在 jsvm 的 jar/zip 包里确认这是真实的可扩展性缺陷；其余质量与 security 报告里的发现均为设计预期或误报，不另建 issue。

现状：
- 多处使用 os.ReadFile 把整份 jar/zip 读到内存（例：internal/jsvm/zip/reader.go:19、internal/jsvm/zip/zip.go:19、internal/jsvm/jar/reader.go:21）；
- 读取一个条目也要分配并保持整份存档的字节，包本身只暴露“一次性读完”的接口，没有流式/按条目读取的 API；
- 对大 jar/zip 来说内存峰值与存档大小成正比，多个存档同时打开时更明显。

建议：提供按条目读取（ReaderAt/SectionReader 或等价）的接口，让调用方只读需要的部分；读取入口限制可接受的存档大小或按需懒加载；补充大文件/多条目并发的内存回归测试。

验收：正常 jar/zip 行为不变（现有测试通过），打开并读取一个条目的内存不再与整个存档大小线性相关。

## Closed
核实失败：仓库中不存在 internal/jsvm/zip 与 internal/jsvm/jar 包，super cov 的这条发现不适用于本仓库，误报。
