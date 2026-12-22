---
id: 79
title: 为 qit 添加 OSC 7501 支持并在 TUIOS 中测试
status: open
priority: medium
labels:
    - feature
created: "2026-12-22"
updated: "2026-12-22"
change: sklqlqstpmnmlklzpzntppormxwxsvun
---

## 背景
为 qit 添加 OSC 7501 支持，并在 TUIOS 中验证实际交互。具体行为以 TUIOS 当前支持的协议为准。

## 验收标准
- [ ] qit 按 TUIOS 的 OSC 7501 协议约定实现支持，并为新增行为添加自动化测试。
- [ ] 使用真实 TUIOS 会话运行 qit，验证预期行为，记录 TUIOS 版本、复现步骤和结果。
- [ ] 在不支持 OSC 7501 的环境中，qit 的正常输入、输出和退出不受影响。
- [ ] go test ./... 通过。

## 实施步骤
1. 核对 TUIOS 文档或源码中的 OSC 7501 格式、触发条件和预期行为。
2. 找到 qit 的终端集成点，实现协议支持并补充测试。
3. 在 TUIOS 中做端到端验证，再在不支持该协议的环境中检查基本交互。

## 涉及文件
- internal/ui/：终端集成和相关测试；具体文件待确认。
- 如需从应用层接入，检查 internal/app/；如需用户配置或使用说明，更新 README.md 对应章节。

## 验证
运行 Go 测试；在真实 TUIOS 会话和不支持 OSC 7501 的终端环境中分别验证，记录观察结果。
