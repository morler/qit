---
id: 79
title: 为 qit 添加 OSC 7501 支持并在 TUIOS 中测试
status: closed
priority: medium
labels:
    - feature
created: "2026-12-22"
updated: "2026-12-22"
closed: "2026-12-22"
change: stwlzwkxouoxrvyzrrnpmukpxxskqsmw
---

## 背景
为 qit 添加 OSC 7501 支持，并在 TUIOS 中验证实际交互。具体行为以 TUIOS 当前支持的协议为准。

## 验收标准
- [x] qit 按 TUIOS 的 OSC 7501 协议约定实现支持，并为新增行为添加自动化测试。
- [x] 使用真实 TUIOS 会话运行 qit，验证预期行为，记录 TUIOS 版本、复现步骤和结果。
- [x] 在不支持 OSC 7501 的环境中，qit 的正常输入、输出和退出不受影响。
- [x] go test ./... 通过。

## 实施步骤
1. 核对 TUIOS 文档或源码中的 OSC 7501 格式、触发条件和预期行为。
2. 找到 qit 的终端集成点，实现协议支持并补充测试。
3. 在 TUIOS 中做端到端验证，再在不支持该协议的环境中检查基本交互。

## 涉及文件
- `internal/ui/`：能力探测、序列生成及测试。
- `internal/app/`：交互轮次、退出及测试；`readme.md` 说明终端集成。

## 验证
在 Linux 上使用 TUIOS 0.13.3（pure-Go；135eb82908f14b9d28362602ba9887077e4ee767）和本地 OpenAI 兼容模拟服务，不使用真实 API。

1. 构建 qit。在隔离的 TUIOS daemon 中用 `tuios new qit-test --detach` 建立会话，以 `tuios new-window -s qit-test --keep-open qit -- /path/to/qit -config /path/to/local.json` 启动交互版。
2. 用 `tuios send-text -s qit-test -w qit "smoke"` 写入提示词，再用 `tuios send-keys -s qit-test -w qit Enter` 提交。让本地服务先挂起响应，再分别返回流式回答、HTTP 400，或通过 `C-c` 取消。用 `tuios get-agent-state -s qit-test -w qit --json` 检查：启动时 `idle`，等待服务时 `working`，随后分别是 `done`、`errored` 和 `idle`。来源均为 `program`，记录的 `id`、`app` 均为 `qit`。
3. 输入 `/exit` 后再查询，确认 `program_status` 不再有 qit 记录；另启一窗发送 SIGTERM，也确认记录清除。
4. 在不回应 OSC/DA 查询的普通 PTY 中用同一模拟服务运行 qit，确认可以输入、得到回答、正常退出，且不写 OSC 7501 状态报告。另验证 `qit -q ... -json` 输出仍为有效 JSONL，且没有 OSC 7501 字节。

`task ch`（包含全量 Go 测试）与 `go test -race ./...` 通过。
