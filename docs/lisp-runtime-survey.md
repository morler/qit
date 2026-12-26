# qit 的纯 Go Lisp 基座调查

目标：给模型一页语言规范，以显式工具调用和批量并发完成编排。保留跨 cell 状态、错误与取消，不追求完整 Lisp 或 Scheme 兼容。此次未改 qit 运行时代码。

| 候选 | 适合借用 | 要补的缺口 |
| --- | --- | --- |
| [ELPS v1.106.0](https://github.com/luthersystems/elps/tree/v1.106.0)（BSD-3-Clause） | Lisp-1 求值、闭包、映射及 JSON/正则/字符串库、Go builtin、context、每次求值的步数预算。第一轮原型优先。 | [核心默认装载动态求值入口](https://github.com/luthersystems/elps/blob/v1.106.0/lisp/builtins.go#L65-L210)；不配置 SourceLibrary 只阻断文件加载，不等于关闭动态代码。[MaxAlloc](https://github.com/luthersystems/elps/blob/v1.106.0/lisp/config.go#L170-L180) 限单次操作逻辑尺寸，不是会话堆上限。 |
| [Wile v1.22.0](https://github.com/aalpar/wile/tree/v1.22.0)（Apache-2.0） | R7RS-small 字节码 VM；Tiny profile、可选扩展、带 context 的宿主函数、可重定义顶层。适合保留 Scheme 风格时对照。 | [Tiny 不装 I/O 扩展，但不是通用策略沙箱](https://github.com/aalpar/wile/blob/v1.22.0/docs/security/sandboxing.md#named-profiles-recommended)。[自定义 Dialect 的 InstallForms 参数是 internal 类型](https://github.com/aalpar/wile/blob/v1.22.0/pkg/wile/dialect.go#L24-L53)，外部模块不能借此增删特殊形式。[嵌入选项](https://github.com/aalpar/wile/blob/v1.22.0/docs/embedding/api-design.md) 有栈及解析深度限制；未找到通用指令步数或会话堆上限。 |
| [Bass main @ 6b23e59](https://github.com/vito/bass/tree/6b23e590a23b81d21453a7cf80f0770490950b6d)（MIT） | 专为命令编排设计；Clojure 风格的列表/映射、Go builtin、持久 Scope、可取消的 trampoline；可借鉴把调用描述与执行分开的 Thunk。 | 内建 Thunk 与 OCI、路径、缓存耦合；默认 Ground 不符合 qit 的工具边界。核心嵌入仍有 56 个非标准库模块（含 Bass 自身），未找到求值步数或会话堆上限。详见下节。 |
| [Ale v0.3.1](https://github.com/kode4food/ale/tree/v0.3.1)（MIT） | 面向 Go 嵌入的 Lisp，Clojure 风格，独立的 reader、求值和 FFI 包，适合参考语言表面。 | [公开求值 API](https://github.com/kode4food/ale/blob/v0.3.1/eval/evaluator.go) 没有 context 参数；未确认 VM 有通用取消或指令配额。README 的 go 与 chan 不等于 cell 级结构化并发。 |
| [Zygomys v8.1.0](https://github.com/glycerine/zygomys/tree/v8.1.0) | Clojure 风格语法、JSON、宿主函数，以及 sandbox 构造器。 | [VM 运行循环](https://github.com/glycerine/zygomys/blob/v8.1.0/zygo/environment.go#L628) 未见 context 或步数检查；脚本没有 I/O 不代表可以及时停止。 |
| [SteelSeries GoLisp](https://github.com/steelseries/golisp/tree/387b0d15276197c59ed2fbd70a10fc8109d3e2a9)、[Go MAL](https://github.com/kanaka/mal/tree/2bbfaa54cca4908efc90b4173b1406e260788e8a/impls/go) | 可参考简单 Lisp 数据结构与宿主绑定，或 MAL 的向量、映射和错误语义。 | 不作为第一选择：GoLisp 是否能取消执行尚待核实；MAL 是教学实现（MPL-2.0），不是为受限嵌入提供的现成运行时。 |

## 本机探针

在会话 scratch 的独立模块中导入 ELPS 和 Wile，用 CGO_ENABLED=0 GOPROXY=off go build 生成静态链接的 Linux x86-64 二进制。两者都通过了 Go 模拟函数注册、运行错误前保存的顶层值可复用、重绑定、CPU 循环超时、Go 模拟函数观察到取消，以及取消后原实例继续使用。ELPS 另验证了步数用尽后预算恢复；未配置源库时拒绝脚本加载文件。Wile Tiny 中未绑定 open-input-file。未接真实 qit 工具，未测并发分支、权限完整性、累计内存及模型首次成功率。

## Bass：可嵌入，但优先借鉴编排模型

- 最新正式 tag 是 [v0.12.0](https://github.com/vito/bass/tree/v0.12.0)（2023-04-18）；实测 main 的 6b23e59（2026-03-30）。直接导入 pkg/bass，无须启动 BuildKit 或加载容器后端。独立模块以 CGO_ENABLED=0 GOPROXY=off 生成静态二进制；go list -deps 计到 56 个非标准库模块（含 Bass 自身），其中有 containerd、Docker distribution、gRPC、TUI 依赖，不含 BuildKit 模块。
- [EvalString 与 Trampoline](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/eval.go#L34-L78) 可复用同一 Scope，trampoline 每轮轮询 context。[Func](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/builtin.go#L79-L106) 注入 context。用空 scope 加少量白名单绑定，实测正常调用、映射和列表、错误前保存的状态、重定义、纯脚本递归超时、Go 函数观察到取消与超时后继续求值；未绑定的 eval/read 返回错误。这是可用性探针，不是能力隔离审计。轮询不覆盖整个 reader 或任意宿主函数的内部执行，也不是内存上限。
- [完整 Ground 和标准库](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/stdlib.go#L15-L33) 在包初始化时加载，运行时不暴露这些名字也不会去掉依赖。默认 Ground 包含直接文件操作、代码加载和动态求值。尤其 [fn 本身由 op/eval 构造](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/std/root.bass#L74-L87)，不能把顶层名字没绑定当成这些能力在所有路径都不可达。[JSON 解码](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/json.go#L60-L76) 实测把小数和超 int64 的整数转成字符串，原生转换不保留 JSON 数字类型。
- [Thunk](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/thunk.go#L23-L79) 是描述命令、镜像、输入与挂载的可序列化配方；无平台时 Run 走原生 Bass，会绕过 RuntimePool。不是换一个 Runtime 就能把所有效果统一接入 qit。[Start](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/thunk.go#L335-L373) 在 goroutine 中运行脚本回调，[Scope.Set/Get](https://github.com/vito/bass/blob/6b23e590a23b81d21453a7cf80f0770490950b6d/pkg/bass/scope.go#L339-L374) 使用无锁 map；不直接复用此并发模型。Bass 成功缓存也不能作为 qit 工具的默认语义：同参读可能看到新状态，重复写入可能是用户有意为之。
- 可借鉴的最小实现：task 构造纯数据 {tool,args}，不执行；run-all 由 qit 校验、限并发、执行并按输入顺序返回每项结果。不要继承 Bass 的容器、路径语法、缓存和后台回调；worker 只传数据，不执行共享作用域中的脚本。未验证真实 qit 工具、并行、全量能力边界或公平的性能比较。

## 建议

先用 ELPS 做薄适配，不 fork、不改 reader：模型只见少量表达式、映射构造器、qit 原语和错误语义。先实现同步外观的 call 与数据级 batch-call；并发只给 Go 工具调度层，脚本 VM 不跨 goroutine 共享，返回值按请求顺序组装。工具调用继续经过 qit 权限、钩子和路径锁。带任意闭包的 parallel-map 暂缓，直到确实有用例需要。

原型阶段可用语法子集测可用性；生产阶段需验证白名单也约束别名、动态调用与导入路径，不能仅在提示里说不要使用。若最终必须大改 reader、包与能力系统，再对照一个小型专用求值器的维护成本。引入外部模块前须另外决定是否变更 AGENTS.md 的依赖约定。
