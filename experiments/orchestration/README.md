# experiments/orchestration

这是 #69 的独立实验模块，不影响 qit 主模块、生产 run 或发布流程。编排接口与模拟工具见 [协议与共享用例](PROTOCOL.md)（#70），ELPS 持久 cell 见下文（#71）。

## 边界与依赖

- 模块路径 `github.com/paul-nameless/qit/experiments/orchestration`，锁定 `github.com/luthersystems/elps v1.106.0`（上游 tag commit `6cc34df0`），不 fork、不改 reader、不装真实工具，无 replace、无绝对路径、不联网（`GOPROXY=off` 下构建与测试通过）。
- `elps_cell.go` 实现持久求值：`Session` 持有一个 `lisp.LEnv`，`Eval` 经 `LoadStringContext` 把一个字符串作为一个 cell 求值；测试注册的固定 builtin 不作为外部 API。

## 使用契约

- **单 goroutine**：一个 `Session` 同一时刻只允许一个 goroutine 求值（ELPS 默认核心运行时未验证并发隔离，本模块不宣称超出此契约的隔离性）。
- 取消测试用受控同步点（builtin 内 `close(entered)` / `<-release`），不靠 sleep 猜时序。
- 默认 ELPS 核心未做能力隔离或累计内存限制。目前只运行固定、受信的测试源码；不要执行模型生成的脚本或接入真实工具。

## 构建与测试

```sh
CGO_ENABLED=0 GOPROXY=off go build ./...
CGO_ENABLED=0 GOPROXY=off go test ./...
```

测试覆盖（`elps_cell_test.go`）：同会话全局状态跨 cell 持久、闭包捕获跨 cell 调用、同名重声明保留会话状态、新会话隔离、报错前已完成的写入保留、步数耗尽与 context 取消后同会话可继续执行新 cell。
