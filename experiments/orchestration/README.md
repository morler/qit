# experiments/orchestration

这是 #69 的独立实验模块，不影响 qit 主模块、生产 run 或发布流程。编排接口与模拟工具见 [协议与共享用例](PROTOCOL.md)（#70），ELPS 持久 cell 见下文（#71）。

## 边界与依赖

- 模块路径 `github.com/paul-nameless/qit/experiments/orchestration`，锁定 `github.com/luthersystems/elps v1.106.0`（上游 tag commit `6cc34df0`），不 fork、不改 reader、不装真实工具，无 replace、无绝对路径。离线构建与测试需要本地已缓存锁定的依赖。
- `mock_tools.go` 提供三组共用的纯 Go 宿主：一个 `MockSession` 对应一次会话（调用方提供唯一会话标识），每轮创建一个绑定运行上下文和 cell 标识的 `MockCell`。`Task` 只构造会话内可复用的描述；`Call` 和 `RunAll` 共用会话并发门及 cell 预算。`MockLimits` 的零值使用协议默认值。同一 cell 可并发提交调用，预算预留由会话锁串行化。
- `elps_cell.go` 实现持久求值：`Session` 持有一个 `lisp.LEnv`，`Eval` 经 `LoadStringContext` 把一个字符串作为一个 cell 求值；测试注册的固定 builtin 不作为外部 API。

## 使用契约

- **C 组入口**：`NewELPSOrchestration(host, maxSteps)` 创建持久求值会话；调用 `Eval(ctx, cellID, src)` 执行一轮并获取协议 Go 值。宿主和评分端统一使用 `float64` 表示 JSON 数字；返回给 Lisp 时，Go `int` 能表示的安全整数使用 ELPS `int`，其余数字使用 ELPS `float`。Lisp 中 `(call "echo" (sorted-map "value" 42))` 立即执行，`task` 只创建会话内的不透明描述，`run-all` 显式提交 vector 或 list 中的描述。可先筛选原始输入再选择对应描述；描述本身不作为 cell 输出。评分端通过 `host.Trace()` 读取轨迹。
- **单 goroutine**：每个 `Session` 或 `ELPSOrchestration` 同一时刻只允许一个 goroutine 求值（ELPS 默认核心运行时未验证并发隔离，本模块不宣称超出此契约的隔离性）。
- 取消测试用受控同步点，不靠 sleep 猜时序。调度器原样返回 `context.Cause`，由适配器区分取消、超时和步数耗尽；已经开始但无法作为整批结果返回的调用会记录 `dropped`，已完成的项仍保留 `finish` 记录。
- 工具宿主接收适配器转换后的 Go 值（`nil`、`bool`、`string`、`int`、`float64`、`[]any`、`map[string]any`），不接收原始 JSON 或语言对象。适配器必须在转换时拒绝无法无损检查的输入，例如重复 JSON 键、未配对代理和语言访问器。
- 默认 ELPS 核心未做能力隔离或累计内存限制。目前只运行固定、受信的测试源码；不要执行模型生成的脚本或接入真实工具。见 [#73 边界探针与放行条件](BOUNDARY.md)。

## 构建与测试

```sh
CGO_ENABLED=0 GOPROXY=off go build ./...
CGO_ENABLED=0 GOPROXY=off go test ./...
GOPROXY=off go test -race ./...
```

纯 Go 宿主测试（`mock_tools_test.go`）读取共享样例的 `cases`；C 组测试（`elps_orchestration_test.go`）通过 Lisp 求值覆盖 `cases` 和 `languageCases`，并验证筛选、跨 cell 描述与取消后的会话隔离。宿主另用通道验证并发上限、乱序完成、取消与迟到结果隔离。

ELPS 求值测试（`elps_cell_test.go`）：同会话全局状态跨 cell 持久、闭包捕获跨 cell 调用、同名重声明保留会话状态、新会话隔离、报错前已完成的写入保留、步数耗尽与 context 取消后同会话可继续执行新 cell。
