---
id: 78
title: 试点 qit 原生 Go LSP 语义查询
status: closed
priority: medium
labels:
    - feature
relations:
    related-to:
        - 80
        - 81
created: "2026-12-20"
updated: "2026-12-24"
closed: "2026-12-24"
change: stwmqlnuzztoqqxlutmxqoomopkrzntv
---

## 背景

文本搜索不能可靠地区分同名符号，也不能直接确定跨包引用。已在本仓库用 gopls v0.25.0 验证：从 internal/app/run.go 的 tools.Run 调用能准确跳到 internal/tools/run.go 的定义。这个结果只证明语义查询可用，还没证明常驻接入比 rg 或 gopls 命令行更划算。

## 验收标准

- [x] 用户自行安装 gopls 并显式启用；首次查询才启动。同一工作区和权限模式内复用进程，退出、切换会话或权限收紧时不复用旧进程。
- [x] 沿用唯一的 run 工具入口，支持基于文件和行列的 definition、references 查询，返回结构化位置。不增加顶层工具，不返回无界引用列表；截断时明确标记。
- [x] 查询使用磁盘已保存内容。qit 或外部工具写入之后，下一次查询不得悄悄使用旧文档；覆盖非 ASCII 文本与位置编码转换。
- [x] 明确区分没有结果、未安装、尚未就绪、超时和权限拒绝；失败可回退到 rg。取消查询和退出时不能遗留进程。
- [x] 服务进程不绕过当前模式的沙箱；模式收紧不沿用更宽权限的进程。不能安全启动时拒绝，不接受服务端发起的工作区编辑。命令来自可信用户配置，不从仓库自动发现或执行。
- [x] 用跨包追定义、同名方法查引用、签名修改前确认影响面三类任务，对照 rg 加读文件；记录定位正确率、工具调用数、输出量以及冷启动/热查询耗时。只有重复语义查询明显受益，才扩大范围；否则优先保留 gopls 命令行方案。

## 实现思路

1. 先验证 gopls 在 qit 的 project 和 read-only 沙箱约束下能否工作，尤其是 Go 缓存和依赖可见性；不要为启动服务放宽现有权限。
2. 实现最小 stdio LSP 客户端，处理初始化、文档同步、两类查询、取消与退出；复用现有进程清理机制，不把 MCP 协议或其启动权限直接套过来。
3. 接入 run，保持请求前缀在运行时配置之间稳定。先不做自动安装、多语言发现、后台诊断、重命名或应用编辑。

## 涉及范围

- `internal/app/run.go`、`internal/tools/`：工具注册、权限与查询接入。
- `internal/agent/agent.go`、`internal/proc/`：会话生命周期与进程收尾。
- `internal/config/`、`readme.md`：显式启用、配置校验及文档。

## 验证

用可控的假 LSP 服务测试协议、超时/取消、文档变更与进程生命周期；用真 gopls 验证当前仓库的三个对照任务。跑 task ch、请求字节黄金测试和竞态测试；独立复核沙箱与权限切换。

## Note 2026-12-24

## 实测对照（gopls v0.25.0 stdio vs rg + read）

在仓库临时副本中，以 config.ModeProject + bwrap 沙箱、真实 gopls serve 运行 internal/tools 的 LSP()、Bash()、Read() 与 run cell：

| 任务 | lsp 定位 | rg+read 定位 | lsp 调用/输出/耗时 | rg+read 调用/输出/耗时 |
|---|---|---|---|---|
| 跨包追定义 tools.Run | 精确 1/1，26 B | 需 rg+read 两步，618 B | 1 / 26 B / 234 ms 冷、0.5 ms 热 | 2 内调用 / 618 B / 10 ms |
| Config.validate 引用 | 精确 4/4，133 B | 5 行含 2 误报（40%），470 B | 1 / 133 B / 55 ms 冷 | 1 内调用 / 470 B / 13 ms |
| Env.project 引用 | 精确 10/10（含定义），293 B | 9 行 0 误报但缺定义，620 B | 1 / 293 B / 126 ms 热 | 1 内调用 / 620 B / 17 ms |
| runLSP 影响面 | 精确 2/2，56 B | 2 行 0 误报，262 B | 1 / 56 B / 2.2 ms 热 | 1 内调用 / 262 B / 14 ms |

结论：lsp 在跨包定义、同名方法消歧与热查询延迟、输出紧凑度上明显受益；冷启动 180–1042 ms 慢于 rg 一个数量级，宽查询受 100 条上限截断。保留为显式启用（lsp 配置项）的试点，仅 project 模式、不默认启用、不扩多语言，失败可回退 rg。

## 实现要点

- 配置：顶层 lsp {command, args}，默认 gopls serve；仅显式配置时注册 lsp() 函数，请求前缀/黄金请求字节保持不变。
- 权限：read-only 拒绝；project 模式经 projectSandboxProgram 与 bash 同一 bwrap/sandbox-exec 沙箱启动，XDG_CACHE_HOME 指向会话 scratch 下的 gopls-cache，GOCACHE 保持原值；无可用沙箱拒绝。
- 生命周期：按 mode/cwd/scratch/writable/allow 复用进程；SetMode/Reset/Load/Reconfigure/Close 关闭旧进程并取消初始化，启动临界区用 spawnMu 与 SetMode 互斥。
- 文档同步与错误：每次查询从磁盘读文件，didOpen/didChange 经 orderMu 串行；写入超时/取消标记 dirty 并驱逐客户端；结果上限 100（truncated/total），错误状态 not_installed/not_ready/timeout/unavailable，拒绝服务端 workspace/applyEdit。
- 测试：internal/tools/lsptest 假 LSP 覆盖协议、UTF-16 列、文档同步、并发首查、超时取消、沙箱包装、启动期间模式切换与脏客户端驱逐；internal/agent/lsp_test.go 覆盖 Reconfigure/SetMode/Reset 停进程。
- 验证：go vet、go test ./...、go test -race ./internal/tools ./internal/agent、task test（约 4.1s，限 5s）、task security 全部通过；task ch 的 lint 因网络下载 golangci-lint 失败（proxy.golang.org EOF），非代码问题。独立 reviewer 多轮只读复核后未发现阻断项。
