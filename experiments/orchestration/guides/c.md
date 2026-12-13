# C 组说明：ELPS + 编排原语

每次回复是一段 Lisp cell。用 (set 'saved 1) 保存全局变量，之后的 cell 直接读 saved；新任务开始时状态清空。

## 调用与返回

(call "echo" (sorted-map "value" 42)) 立即提交。echo 返回 value，mark 登记非空字符串 id 并返回 id，fail 用字符串 reason 产生预期失败。结果是 sorted-map，通过 (get r "ok") 判断成败，成功用 (get r "value") 取值，失败用 (get r "error") 取 code 和 message。工具失败不抛 condition；原语误用或超额报 invalid-request 或 call-limit。

(task "echo" (sorted-map "value" 42)) 创建不可变描述、快照参数但不调用，可跨 cell 保存。先筛选输入，再用 (run-all (vector d1 d2)) 或 list 提交。先校验整批并预留额度，返回按输入排序的 vector，允许空批或重复描述。每 cell 最多尝试 16 次，并发上限 2；不自动缓存、重试或回滚。

## cell 输出

最后一个表达式的值就是输出。协议值用 nil（null；也可写 ()）、true/false、有限安全数字、字符串、vector 和字符串键的 sorted-map。不要返回描述或非空 list。(nth xs 0) 取首项；(slice 'string s i (+ i 1)) 取一个 ASCII 字符；(concat 'string a b) 拼接文本。取消由宿主控制；在指定调用前写好要保留的状态。只调用上述三个工具，不用文件、命令或网络。
