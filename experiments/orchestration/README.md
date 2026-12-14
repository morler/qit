# experiments/orchestration

这是 #69 的独立实验模块。它复用 qit 的内部包，但未接入生产 run 或发布流程。编排接口与模拟工具见 [协议与共享用例](PROTOCOL.md)（#70），ELPS 持久 cell 见下文（#71）。

## 边界与依赖

- 模块路径 `github.com/paul-nameless/qit/experiments/orchestration`，锁定 `github.com/luthersystems/elps v1.106.0`（上游 tag commit `6cc34df0`），ELPS 不 fork、不改 reader、无 replace；只有 qit 使用相对路径 replace。不注册真实工具。离线构建与测试需要本地已缓存锁定的依赖。
- `mock_tools.go` 提供三组共用的纯 Go 宿主：一个 `MockSession` 对应一次会话（调用方提供唯一会话标识），每轮创建一个绑定运行上下文和 cell 标识的 `MockCell`。`Task` 只构造会话内可复用的描述；`Call` 和 `RunAll` 共用会话并发门及 cell 预算。`MockLimits` 的零值使用协议默认值。同一 cell 可并发提交调用，预算预留由会话锁串行化。
- `elps_cell.go` 实现持久求值：`Session` 持有一个 `lisp.LEnv`，`Eval` 经 `LoadStringContext` 把一个字符串作为一个 cell 求值；测试注册的固定 builtin 不作为外部 API。

## 使用契约

- **A/B 组入口**：`NewJSOrchestration(JSBaseline, host)` 或 `NewJSOrchestration(JSPrimitives, host)`；和 C 组都调用 `Eval(ctx, cellID, src)`，评分端用 `host.Trace()` 读取同一结构的提交、结果和轨迹。每个实验任务新建宿主和适配器，任务内复用适配器。每个适配器同一时刻只允许一个 goroutine 调用 Eval。
- **A 组**：直接执行生产 `tools.Run`，保留参数转换、Promise、ToolError、console、sleep 和原生 run 输出文本；脚本可用 `await echo({value: null})` 或 `Promise.all(...)`。只替换 echo、fail、mark 的实现；不装钩子、真实工具或落盘目录；超长输出仍由生产 runner 截断，但不落盘。参数仍经生产 JS JSON 序列化，例如 undefined 字段可能丢失，无法调用未注册的工具；这些 API 层失败不进入模拟宿主。到达模拟宿主的尝试受统一预算和并发门限制：生产 runner 上限为每 cell 500 次、并发 8，模拟宿主默认再限制为 16 次、并发 2。单次调用的轨迹位置总是 0，worker 开始顺序不代表 JS 提交顺序。为后续评分，固定脚本可返回单行 JSON 字符串；本适配器不剥离 console 或 run 附加的诊断。
- **B 组**：`await call("echo", {value: 42})` 立即提交并返回结果，`task("echo", {value: 42})` 只快照参数，`await runAll([description])` 原子预留额度并按输入顺序返回结果。描述不可伪造，不可作为工具输入或 cell 输出。cell 返回协议 Go 值；顶层 undefined 记为 nil，工具参数中的 undefined 拒绝。cell 结束后丢弃未完成的 async 求值；迟到的宿主结果不再驱动 JS。已写入的全局变量和描述仍保留。取消会等待批调度和结果交接结束，不等待已经启动的模拟 worker 退出；旧 worker 在退出前仍占并发槽。A/B 都使用外层 context 控制时限；统一运行时限应短于 A 组生产 run 自带的 300 秒默认值。jsvm 的步数统计不是硬预算，A/B 不产生 `step-limit`；C 的步数预算由 `maxSteps` 控制。
- **C 组入口**：`NewELPSOrchestration(host, maxSteps)` 创建持久求值会话；调用 `Eval(ctx, cellID, src)` 执行一轮并获取协议 Go 值。宿主和评分端统一使用 `float64` 表示 JSON 数字；返回给 Lisp 时，Go `int` 能表示的安全整数使用 ELPS `int`，其余数字使用 ELPS `float`。Lisp 中 `(call "echo" (sorted-map "value" 42))` 立即执行，`task` 只创建会话内的不透明描述，`run-all` 显式提交 vector 或 list 中的描述。可先筛选原始输入再选择对应描述；描述本身不作为 cell 输出。评分端通过 `host.Trace()` 读取轨迹。
- **ELPS 并发边界**：底层 `Session` 也只允许一个 goroutine 求值。本模块未验证 ELPS 默认核心运行时的并发隔离。
- 取消测试用受控同步点，不靠 sleep 猜时序。调度器原样返回 `context.Cause`，由适配器区分取消、超时和步数耗尽；已经开始但无法作为整批结果返回的调用会记录 `dropped`，已完成的项仍保留 `finish` 记录；若结果未能交给求值器，随后也会记录 `dropped`。
- 工具宿主接收适配器转换后的 Go 值（`nil`、`bool`、`string`、`int`、`float64`、`[]any`、`map[string]any`），不接收原始 JSON 或语言对象。B 直接读取 VM 自有数据属性，不调用访问器或 toJSON。jsvm 在到达该边界之前可能已把未配对代理替换为 U+FFFD，或折叠了 JS 对象与内置 JSON.parse 中的重复键，适配器无法追溯原值；无效 UTF-8 cell 源码会被拒绝。正式输入仍须符合协议，这一差异尚未通过试跑放行。
- 默认 ELPS 核心未做能力隔离或累计内存限制。不得在隔离 worker 外运行模型生成的脚本，也不得接入真实工具。见 [#73 边界探针与放行条件](BOUNDARY.md)。

## 配对对照

[#76 预注册](PAIRED.md)冻结任务、评分、语言说明、模型设置和分析规则。离线验收使用固定源码；正式执行模型源码前，须复验实际入口隔离并取得外部请求授权。

正式对照前，可用离线命令生成计划清单。从本目录运行：

```sh
"$SCRATCH/paired-dry" --plan > "$SCRATCH/paired-v1-plan.json"
```

清单校验并记录冻结件的 SHA-256，列出按执行顺序排列的 72 个配对、216 个样本及各样本请求上限（合计 576 次）。这不是执行日志：不读取模型凭据、不启动 worker、不发送请求。

可再用同一清单演练日志写入及验收：

```sh
"$SCRATCH/paired-dry" --matrix-dry > "$SCRATCH/paired-v1-matrix-dry.jsonl" &&
  "$SCRATCH/paired-dry" --check-matrix-dry-log "$SCRATCH/paired-v1-matrix-dry.jsonl"
```

这是调度与日志演练，不执行 cell、不启动 worker，也不调用模型。日志头绑定清单 SHA-256，216 样本的终态均为 `simulated`，不能用作正式结果。校验比较原始日志，不接受重排、重写或截断的日志。

还可用固定回复贯通整个矩阵的回环 Responses、隔离 worker 和评分：

```sh
"$SCRATCH/paired-dry" --matrix-fixture > "$SCRATCH/paired-v1-matrix-fixture.jsonl"
PAIRED_PILOT_BIN="$SCRATCH/paired-dry" go test -run '^TestPairedMatrixFixture$' -count=1
```

此模式每条样本使用新的隔离进程和回环假端点；只执行编进二进制且逐字匹配的固定源码，不读取真实模型凭据，也不向外部发送请求。日志模式为 `paired-matrix-fixture`，保留请求与求值终态，但不得计入正式矩阵。测试核对全部 216 个结果、360 次假请求和 36 次计划取消。

## 正式矩阵（#78）

正式运行必须单独授权：只把冻结的合成任务和本次对话发送给 OpenAI Responses（`gpt-5-mini-2025-08-07`）；最多 576 次请求，每次最多 4096 个输出 token。不发送用户历史。凭据由宿主从 `OPENAI_API_KEY` 读取，不传给 worker，不写日志。禁用代理、重定向和自动重试，不回退到其他快照。

在本目录、从已提交的干净 Git 修订构建，先离线复验实际 worker 入口：

```sh
CGO_ENABLED=0 GOPROXY=off go build -buildvcs=true -o "$SCRATCH/paired-dry" ./cmd/paired-dry
"$SCRATCH/paired-dry" --check-formal-sandbox
"$SCRATCH/paired-dry" --plan > "$SCRATCH/paired-v1-plan.json"
```

取得端点、数据和费用授权后，用新的日志路径运行（不要覆盖旧记录）：

```sh
(umask 077; set -C; "$SCRATCH/paired-dry" --matrix-formal --allow-model-requests=576 \
    > "$SCRATCH/paired-v1-formal.jsonl" 2> "$SCRATCH/paired-v1-formal.stderr")
"$SCRATCH/paired-dry" --report-matrix "$SCRATCH/paired-v1-formal.jsonl" > "$SCRATCH/paired-v1-report.json"
```

保留清单、正式日志和聚合报告。中断或模型快照不符时，不补跑或拼接其他日志；报告保留可核对的前缀和缺失数，但不作继续建议。正式日志不保存源码、诊断正文或对话。报告中的基础设施原因是按失败阶段划分的粗粒度来源，不是预算终止证据。隔离针对本实验的模拟工具，不构成生产接入许可。

## Basalt 本地完整矩阵（paired-basalt-v1）

本次 #78 只使用 Basalt 完整矩阵，放弃 OpenAI 矩阵。见[结果和决策](PAIRED-BASALT.md)。

复用冻结的 paired-v1 计划、任务、评分和配置，冻结文件不改；变体文件 `testdata/paired-basalt-v1.json` 只绑定基础计划清单的 SHA-256 并替换模型端点与快照：本机 Basalt（`http://127.0.0.1:8009/v1/responses`），模型 `Qwen4-35B-A3B`。样本 ID 前缀为 `paired-basalt-v1-`，日志头模式为 `paired-matrix-basalt-v1`。日志独立保存，不与 OpenAI 正式日志、Basalt 试跑或其他变体合并，也不计入 `paired-v1` 正式样本。端点为本机回环，不需要 API 密钥；其余授权、预算（最多 576 次请求，每次最多 4096 个输出 token）、禁用代理与自动重试、中断处理规则与正式矩阵相同。构建、离线复验和干净修订要求同上文。

从本目录运行：

```sh
(umask 077; set -C; "$SCRATCH/paired-dry" --plan-basalt > "$SCRATCH/paired-basalt-v1-plan.json")
(umask 077; set -C; "$SCRATCH/paired-dry" --matrix-basalt --allow-model-requests=576 \
    > "$SCRATCH/paired-basalt-v1-matrix.jsonl" 2> "$SCRATCH/paired-basalt-v1-matrix.stderr")
"$SCRATCH/paired-dry" --report-basalt "$SCRATCH/paired-basalt-v1-matrix.jsonl" > "$SCRATCH/paired-basalt-v1-report.json"
```

报告按同一冻结计划（样本 ID 带 `paired-basalt-v1-` 前缀）核对样本、终态和评分，输出缺失与基础设施原因；中断或模型声明不符时不补跑、不拼接其他日志。保留清单、日志和报告。

## 离线入口（#77）

在本目录运行（Linux x86_64，需要 /usr/bin/bwrap、支持 close_range 的内核和已缓存的依赖；SCRATCH 是已存在的绝对路径）：

```sh
CGO_ENABLED=0 GOPROXY=off go build -o "$SCRATCH/paired-dry" ./cmd/paired-dry
"$SCRATCH/paired-dry" --faults > "$SCRATCH/paired-dry.jsonl" &&
  "$SCRATCH/paired-dry" --check-fault-log "$SCRATCH/paired-dry.jsonl"
```

默认运行两项独立合成任务，每项三组；加上故障场景共 12 条样本。该命令只执行编进二进制的固定源码，不接收源码输入，不读取历史、凭据，也不请求模型。每条正常样本启动一个独立 worker；允许跨 cell 保留状态。评分和假请求失败注入在外层完成。实际入口先自检空环境、文件描述符、根目录、网络命名空间与 1 GiB 地址空间限制。

JSONL 字段：header 记录实验版本、配置 SHA-256、Go 版本、组次、工具和预算；start/end 记录任务 ID、样本 ID、组别及组内位置，只有 end 有终态；complete 记录样本数及与预期不符的数量。使用独立文件保存每次运行。验收要求命令退出 0 后再校验日志，不能只统计 end：最后一整行必须是 complete，unexpected 为 0，且每个 start 有唯一匹配的 end。截断到最后一个 end 也算未完成。不加 `--faults` 的日志用 `--check-log FILE` 检查；两种日志不可互换。

| 核对项 | 预期 |
| --- | --- |
| 固定回复 | 两项任务的六条样本全部 success，包括三组计划取消后续跑 |
| 假请求失败 | infrastructure-failure，不计通过 |
| 资源超限 | source-limit、result-limit、cell-timeout、step-limit、worker-timeout 各一次，不计通过 |
| worker 清理 | 构建后运行 `python3 testdata/check-timeout.py "$SCRATCH/paired-dry"`；观测本次派生的 worker 和 bubblewrap，超时后不再运行 |
| 记录中断 | 单测覆盖写失败和上下文取消；无可用终态或完整运行记录 |
| 真实小样本 | 见下文独立试跑入口；须验证隔离与记录并取得端点、数据和费用授权，试跑不能充作正式样本 |

固定探针通过不等于模型源码获放行。冻结件未修改；若为试跑修改配置或评分，须记录原因、提升版本并重新冻结。

## 本地 Responses 假端点验收（#77）

用上面构建的二进制执行：

```sh
PAIRED_PILOT_BIN="$SCRATCH/paired-dry" GOPROXY=off go test -run '^TestLocalPilot' -count=1 -v
python3 testdata/check-pilot-timeout.py "$SCRATCH/paired-dry"
```

测试启动回环 SSE 假端点，向 **实际隔离 worker** 发送固定的受信源码，验证组次、12 次请求、任务间对话重置、加密推理项回传、反馈、计划取消及跨 cell 恢复；另测请求期间中断，日志不能通过验收。手动使用 `--local-pilot URL` 时，只能指定数字回环地址上的 `/v1/responses`；只发送合成令牌，不使用代理、重定向或重试。外层逐字校对源码，只把当前 fixture 的固定源码传给 worker；模型请求、对话与评分均留在外层。

超时探针需要支持 pidfd 的 Linux 和 Python 3.9+。它在假端点收到首个请求后暂停已经通过握手的 worker，再返回固定源码。它核对 10 秒操作超时、确认同一个样本不会请求下一条 cell，并检查已观测到的 worker 和 bubblewrap 在下一样本发请求前已退出。探针要求日志记录 `worker-timeout`，并确认该日志不能通过校验。

本地日志使用 `--check-pilot-log FILE` 校验；日志头为 `local-model-pilot`，样本 ID 带 `pilot-` 前缀，与离线日志和正式样本分开。此入口不支持真实端点或语言错误修复，不放行任何真实模型源码。`TestLocalPilotRepair` 另用回环假响应和实际隔离 worker 验证 Basalt 修复路径，不访问 Basalt。

## Basalt 本地模型试跑（#77）

使用已启动的本机 Basalt（`127.0.0.1:8009`），模型固定为 `Qwen4-35B-A3B`。先按上文构建静态二进制并运行隔离探针，再执行：

```sh
"$SCRATCH/paired-dry" --basalt-pilot > "$SCRATCH/basalt-pilot.jsonl"
```

只发送两项合成试跑任务的提示和本次对话，不读取用户历史或 API 密钥。模型声明不匹配时停止；不自动重发网络请求，不复用其他任务的对话。每项每组最多发三次请求（两个 cell，各一次首次请求；整个任务最多一次语言修复），六条样本最多 18 次。只有语言错误触发修复；资源超限、格式失败、语义失败、计划取消和基础设施失败都不会触发修复。修复在同一隔离 worker 中执行，保留运行状态和账本；错误反馈只含状态和最多 512 字节的有效 UTF-8 原生诊断。仅通过源码格式和大小检查的单一文本回复才进入隔离 worker，且只连接模拟工具。日志模式为 `basalt-model-pilot`，记录模型 ID；失败时命令退出非零。该日志不适用于固定回复校验器，也不能作为正式配对样本。

`end.stats.requests` 按发送顺序记录尝试 ID、状态、模型与 worker 耗时（毫秒）及报告的输入、输出、缓存和推理 token。未报告字段省略，报告的零保留；没有执行 worker 的请求没有 `workerMs`。`-repair` 标识修复请求。`firstFailure` 保留首次失败分类，即使修复后终态为 `success`；`failedCalls` 单列首次失败尝试的模拟工具提交数；未注册的工具名统一计入 `other`。评分只采用成功尝试的轨迹，仍核对真实累计账本，不会忽略失败尝试的写入。日志不写入源码、诊断正文或对话。

## RustingStrata 本地模型试跑（#77）

使用本机 `127.0.0.1:8009/v1/chat/completions` 和 `Swift-Qwen4-35B-A3B`。先按上文构建静态二进制并运行隔离探针，再执行：

```sh
"$SCRATCH/paired-dry" --strata-pilot > "$SCRATCH/strata-pilot.jsonl"
```

沿用 Basalt 试跑的两项合成任务、隔离、评分、修复和请求总量上限。请求使用非流式 Chat Completions（`reasoning_effort: low`、`max_tokens: 4096`），只回传本任务的提示和助手文本，不回传模型推理内容。日志模式为 `strata-model-pilot`，样本 ID 带 `strata-pilot-` 前缀；不要与 Basalt 日志合并，也不能计入正式矩阵。

也可分别用当前 qit 的 `fast`（HTTP 回环）和 `reviewer`（HTTPS）配置试跑：

```sh
"$SCRATCH/paired-dry" --profile-pilot fast --allow-model-requests > "$SCRATCH/fast-pilot.jsonl"
"$SCRATCH/paired-dry" --profile-pilot reviewer --allow-model-requests > "$SCRATCH/reviewer-pilot.jsonl"
```

只支持 Chat Completions，使用各 profile 的模型、推理档和认证设置；每个 profile 最多 18 次请求。调用线上 profile 前须授权，运行时用 `--allow-model-requests` 显式确认。入口使用与试跑探针相同的隔离 worker 和启动检查；认证只留在宿主。不将两个模型的日志混合，也不计入 `paired-v1`。

## 构建与测试

```sh
CGO_ENABLED=0 GOPROXY=off go build ./...
CGO_ENABLED=0 GOPROXY=off go test ./...
GOPROXY=off go test -race ./...
```

纯 Go 宿主测试读取共享样例的 `cases`；B、C 组使用同一组断言覆盖 `cases` 和 `languageCases`。A 组验证生产 run 的 Promise.all、ToolError、sleep 和输出文本。受控通道测试覆盖并发上限、取消及迟到结果隔离。

ELPS 求值测试（`elps_cell_test.go`）：同会话全局状态跨 cell 持久、闭包捕获跨 cell 调用、同名重声明保留会话状态、新会话隔离、报错前已完成的写入保留、步数耗尽与 context 取消后同会话可继续执行新 cell。
