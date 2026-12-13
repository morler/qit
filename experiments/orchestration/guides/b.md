# B 组说明：jsvm + 编排原语

每次回复是一段 JavaScript cell。顶层变量跨 cell 保留，例如首轮写 let saved = 1，下一轮直接读 saved；新任务开始时状态清空。

## 调用与返回

await call("echo", {value: 42}) 立即提交并返回结果对象。工具 echo 原样返回 value，mark 登记非空字符串 id 并返回 id，fail 用字符串 reason 产生预期失败。结果形如 {ok: true, value: …} 或 {ok: false, error: {code, message}}，工具失败不抛异常；原语参数错误或额度不足则分别抛出带 invalid-request 或 call-limit 的错误（读 e.code）。

task("echo", {value: 42}) 只复制作业参数并创建不可变描述，不调用工具。可保存描述跨 cell 使用。先筛选输入，再用 await runAll([...]) 提交描述数组；先校验整批并预留额度，结果按输入顺序返回。空批得空数组，重复描述会重复执行。每 cell 最多尝试 16 次，同一会话并发上限 2；不自动缓存、重试或回滚。

## cell 输出

显式 return 一个协议值：字符串、有限安全数字、布尔、null、稠密数组或普通对象，无需 JSON.stringify。不要返回描述或 undefined。参数也必须是协议值。取消由宿主控制，不要自行触发；在指定调用前完成需要保留的状态写入。只调用上述三个工具，不用文件、命令或网络。
