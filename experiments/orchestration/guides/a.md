# A 组说明：jsvm + 生产 run 工具 API

每次回复是一段 JavaScript cell。顶层变量跨 cell 保留，例如首轮写 let saved = 1，下一轮直接读 saved；新任务开始时状态清空。

## 调用与返回

工具调用返回 Promise。await echo({value: 42}) 原样得到数字 42；await mark({id: "x"}) 将字符串登记到账本并返回 "x"。await fail({reason: "示例"}) 拒绝 Promise，错误名是 ToolError，message 形如 "tool-failure: 示例"。参数用对象传递。用 try/catch 处理工具级失败；不要让预期失败中断其他调用。额度不足也会拒绝，消息以 "call-limit:" 开头。

对相互独立的工作，可以先筛选输入，再 map 成调用，最后 await Promise.all(...)。Promise.all 的结果顺序等于输入顺序；处理部分失败时，可在每个异步项内部捕获错误。若后一个调用依赖前一个结果，先 await 前一个。每 cell 最多尝试 16 次，同一会话并发上限 2；不自动缓存、重试或回滚。

## cell 输出

写 return JSON.stringify(value)，它会把字符串、数字、布尔、null、数组或普通对象返回为单行 JSON。不要用 console，也不要返回 undefined。用于工具和输出的值应当能用 JSON 表示。取消由宿主控制，不要自行触发；在指定调用前完成需要保留的状态写入。只调用上述三个工具，不用文件、命令或网络。
