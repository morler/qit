---
id: 3
title: 修复子代理测试偶发 text file busy
status: closed
priority: medium
labels:
    - bug
created: "2026-12-05"
updated: "2026-12-05"
closed: "2026-12-05"
---

子代理测试把 shell 脚本以 0o700 写入临时目录后立即直接 exec，在 Linux 上偶发 ETXTBSY（text file busy）——尤其在 lefthook pre-push 并行跑测试与安全扫描时。已用 500 次并发实验复现：直接 exec 失败 278/500，改为 /bin/sh 执行脚本失败 0/500。方案：给 SubagentRunner 增加测试用的参数字段，测试通过 /bin/sh <script> 执行，生产默认行为不变。
