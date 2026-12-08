---
id: 36
title: 'jsvm: 解析期擦除 TypeScript 类型注解'
status: closed
priority: high
labels:
    - feature
relations:
    related-to:
        - 40
created: "2026-12-08"
updated: "2026-12-08"
closed: "2026-12-08"
---

来源:对 dquickts(QuickJS fork)实现的分析。jsvm 目前遇到模型写的 TypeScript 风格代码(带类型注解、interface、enum 等)直接 SyntaxError,模型产出容错率低。dquickts 的做法是在解析器内擦除类型,无转译步骤、无外部依赖,完全符合 qit 零依赖哲学。

实现要点(参考 dquickts quickjs.c 约 30240-32300 行):
1. 新增解析开关(如 jsvm 选项或 cell 级 flag),默认关闭;.ts 扩展名语义不适用于 qit,只需让 run cell 源码可含类型注解。
2. 类型跳过器:覆盖完整类型文法(联合/交叉、条件类型、映射类型、索引签名、元组),处理正则 vs 除号启发、模板字符串续接、ASI、?: 配对。
3. 歧义消解用"投机解析 + 位置回退"(ts_spec_begin/end 模式),规则对齐 esbuild/tsc:f<T>(x) vs 比较、a ? b : c => d 等。
4. 有运行时语义的构造:enum 编译为普通赋值/闭包调用,const enum 编译期折叠,参数属性在构造函数体开头发射字段赋值;导入按 isolatedModules 语义擦除纯类型绑定。可先只支持类型注解擦除,enum/namespace 后续再评估。

验收:新增单测覆盖常见 TS 注解形态与歧义场景(泛型调用 vs 比较、三目中的箭头函数、装饰性 interface/type 声明);不支持的构造报明确 SyntaxError;doc.go "Language" 段同步更新。
