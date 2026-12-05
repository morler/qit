---
id: 5
title: 作废：原描述误判 bwrap 沙箱分支
status: wontfix
priority: medium
labels:
    - bug
created: "2026-12-05"
updated: "2026-12-05"
closed: "2026-12-05"
---

作废：sandboxCmd 与 projectSandbox 已按 GOOS 分支

核实记录：此前的描述基于对源码的误读，已作废。

来源：supercov 全量评审（quality q_f3a4b4fc6af8e69a / security q_36308d0998f92dfe）。逐项核对源码后，仅在 internal/tools 的沙箱探测路径确认这是真实的平台缺陷；其余报告里的质量与安全发现均为设计预期或误报，不另建 issue。

现状：
- internal/tools/bash.go:139 之后的 findSandbox() 在 runtime.GOOS == "darwin" 时查找 sandbox-exec，并用 macOS 专用的 profile 探测；
- internal/tools/project.go:56 的 projectSandbox() 在 bwrap 分支把 bwrap 二进制路径传给 sandboxCmd()，但 sandboxCmd() 只看 darwin 分支；
- 在非 macOS 平台（Linux）上，findSandbox() 会查找 bwrap 并探测成功，随后 sandboxCmd() 却把它当 macOS sandbox-exec 调用（例如传入 -D TMP=... -p <profile>），导致 bash 工具与 project 模式的沙箱启动失败；
- 同时，internal/tools/project.go:24 的 sandboxProfile 常量在 Linux 上也没有实际作用，容易造成误解。

建议：将沙箱探测与实际命令构造按所选后端（sandbox-exec / bwrap / 无沙箱）统一起来：findSandbox() 返回后端类型，sandboxCmd() 与 projectSandbox() 都按该类型构造参数；移除或明确限定 macOS-only profile 常量；补充在非 macOS 上安装 bwrap 时的测试（可用 fake bwrap + probe 注入），确保 bash 与 project 模式都能启动。

验收：Linux 上有可用 bwrap 时，read-only 与 project 模式的 bash 都能正常执行；macOS 行为不变；沙箱缺失时的降级路径仍按现有规则处理。

## Closed
核实失败：sandboxCmd 与 projectSandbox 都按 runtime.GOOS 分支，Linux 走 bwrap 参数构造；不存在所报的 macOS profile 误用于 bwrap 的问题。
