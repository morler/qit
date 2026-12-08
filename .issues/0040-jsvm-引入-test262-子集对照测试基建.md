---
id: 40
title: 'jsvm: 引入 test262 子集对照测试基建'
status: closed
priority: low
labels:
    - quality
relations:
    related-to:
        - 36
        - 37
created: "2026-12-08"
updated: "2026-12-08"
closed: "2026-12-08"
---

来源:对 dquickts 实现的分析。dquickts 带完整 test262 harness(run-test262.c + test262.conf,按特性分组的已知失败清单)和 fuzz/ 目录。jsvm 已有自建 harness 与 fuzz 测试,但缺少"对照标准测试套件圈定子集"的机制。

建议:写一个脚本(可放 internal/jsvm/testdata 或独立 cmd),用 test262 跑 jsvm 子集(排除已知不支持特性:classes、generators、modules、Symbol、BigInt 等),把结果按"通过/已知不支持/真实失败"三类归档成清单文件。价值:后续扩张语言子集(如引入 class、generator、using——见相关 issue)时,有现成的验收基线,能区分"规范行为差异"与"引擎 bug"。

注意:test262 套件本身是外部大依赖,只作为开发期工具,不进 vendor、不进发布产物;脚本默认离线(套件不存在时跳过)。

验收:脚本可重复运行并输出统计;清单文件入库;在 CLAUDE.md 或 doc.go 记录使用方法。
