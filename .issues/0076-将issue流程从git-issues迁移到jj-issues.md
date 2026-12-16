---
id: 76
title: 将issue流程从git-issues迁移到jj-issues
status: closed
priority: medium
labels:
    - enhancement
created: "2026-12-16"
updated: "2026-12-16"
closed: "2026-12-16"
change: nzyoxszqzxnlnowpyunmnowmlsvtwvmm
---

将本仓库的 issue 跟踪从 git-issues 切换到 jj-issues：初始化 jj 仓库与 .issues/.config.yml、.agent.md，启用 change 跟踪，并确保既有 75 个 issue 可继续被 jji 读写与校验。验收：jji check 无问题，jji list/prime 正常，新写入的 issue 记录当前 jj change。
