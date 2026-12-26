# Code mode

The model gets a single tool, `run`, which executes JavaScript in an in-process VM. The engine is qit's own (`internal/jsvm`): a subset of JavaScript in plain Go with no dependencies. Classes, generators, user-defined getters/setters and `BigInt` are left out. Synchronous `using` with `Symbol.dispose`, `DisposableStack` and `SuppressedError` are supported; `await using` and `AsyncDisposableStack` are not. On qit's benchmarks it is faster than goja and QuickJS in all 16 tests and adds 1.2 MB to the binary. It ran all 501 cells written by real models in testing.

Cells also accept TypeScript type annotations, generics, type aliases, interfaces and assertions. These are erased during parsing; there is no type checking, and enums, namespaces and modules are unsupported. The VM provides `atob` and `btoa` for Latin-1 Base64, `DOMException`, `performance.now()` and `queueMicrotask()`. See [`internal/jsvm/doc.go`](../internal/jsvm/doc.go) for the full language and runtime limits.

The functions `read`, `write`, `edit`, `bash`, `jobs`, `workflow`, `subagent`, `subagent_status`, `subagent_cancel`, `tool_search` and `mcp` (and `jev` when configured) are async JavaScript functions there; each call goes through the mode checks, the stale-file check and your PreToolUse/PostToolUse hooks under Claude Code's tool names (`Read`, `Write`, `Edit`, `Bash`, `Agent`/`Task`, `mcp__server__tool`; `jobs`, `workflow`, `subagent_status`, `subagent_cancel`, `tool_search` and `jev` under their own), and shows as its own line under the `run` line. Hooks follow Claude Code's rules: `"onFailure": "block"` makes a hook that can't start, exits with a code other than 0 or 2, times out or prints invalid JSON block the action (no effect on Stop and async hooks); a PostToolUse hook's `updatedToolOutput` (`updatedMCPToolOutput` for MCP tools), shaped like the `tool_response` it got (`{"output": string, "is_error": bool}`), replaces what the code sees; hook text the model sees over 10,000 characters is cut to its first 2,000 and the rest saved to a file. Hooks run with `QI=1` in their environment, plus `QI_HEADLESS=1` when headless (`-q`, piped stdin, subagents), so a hook can skip what only makes sense interactively, like setting the terminal title. `-no-hooks` runs no hooks at all, in that session and its subagents. Variables stay defined between `run` calls; this state lives in memory only and is dropped on `/clear`, on resume and at exit (not on compaction). `run` itself fires no hooks, so a `*` matcher sees each call once.

Foreground `bash` keeps the first and last 512 KiB of output. When it drops the middle, it saves at most the first 4 MiB of dropped bytes per command in the session scratch directory. `middle` names the archive when available, and `middle_partial: true` means the remaining middle was discarded. This is a per-command limit, not a session-wide quota; existing archives are not rotated.

`subagent(prompt, {kind: "explore", inspect: true})` runs a read-only exploration. `kind` describes the task (`explore`, `review`, or `implement`) and does not affect execution. By default, subagents have no lifecycle deadline; `subagent_hard_limit` can add one. Canceling the parent tool call stops a synchronous subagent. `{wait: seconds}` (up to 86400; omit or use 0 for no limit) limits only how long that call waits: the clock starts at dispatch and includes time queued for a profile slot, and when it elapses the call returns the numeric task ID with its `queued` or `running` status while the task keeps going in the background like one started with `background: true`. A report that arrives sooner is returned as before. The parent `run` timeout pauses while waiting for synchronous subagents; individual model requests and child tools keep their own timeouts.

Give each subagent a self-contained prompt: goal, scope and exclusions, relevant paths or line ranges, and acceptance checks. Send only the context the task needs, not the parent transcript. Ask for findings, evidence and unknowns for `explore`; issues, locations and impact for `review`; or changes, checks actually run and blockers for `implement`. Ask it to report ambiguities that require a change of plan or scope instead of proceeding. For independent calls, use `Promise.allSettled` so you can match each report or error to its task:

```javascript
const results = await Promise.allSettled([
  subagent("List every caller of RunCell, with file:line.", {kind: "explore", refs: [{path: "internal/agent/agent.go"}]}),
  subagent("Review the retry logic in internal/llm/retry.go.", {kind: "review"}),
]);
return results.map(r => r.status === "fulfilled" ? r.value.status + ": " + (r.value.report ?? r.value.error ?? "") : "rejected: " + r.reason.message).join("\n");
```

`subagent(prompt, {refs: [{path: "queue.go", offset: 3, limit: 8}]})` returns a JavaScript object, as does `subagent(prompt)` without options. The synchronous `id` identifies the inner call and is not a background task ID; `status` is `completed`, `no_report`, `canceled`, `failed`, or `timed_out`. Only `completed` includes `report` and only means the worker returned a final answer, not that its work passed acceptance. Runtime failures resolve with a status (and an `error` message when available), not partial text, progress, or child stderr. Bad arguments, denied calls and quota exhaustion still reject. Canceling the entire parent cell stops it, so it cannot consume a cancellation status. Existing code must check `result.status` and use `result.report` instead of treating the result as a string or relying on `catch` for child execution failures.

Use `await subagent(prompt, {background: true})` to get a numeric task `id` and an initial `queued` status immediately, even when every profile slot is full. The task uses the parent mode and access settings at dispatch and keeps running after the cell or turn ends. Use `await subagent_status(id)` in a later cell or turn to read the current status (`queued`, `running`, or a terminal status), the `child_session_id` once known, a bounded `progress` line and the `last_activity` time of its last workflow or tool activity (`stalled` marks a running task with no activity for `subagent_stall_after` seconds), and the final `report` only if completed. `await subagent_cancel(id)` cancels a queued or running task and waits for it to stop; it leaves an existing terminal result unchanged. Both functions reject unknown IDs. Tasks do not survive clearing, switching sessions, or exiting; headless mode waits for running background tasks before the run ends. A background task that finishes on its own posts one notice with its id and status, and never logs, tool output or a partial answer: an interactive session starts a turn for the notice (within the same cap as finished jobs), and a headless run picks it up after its reply. A task whose lifecycle limit expires posts a `timed_out` notice after cleanup. A canceled task posts nothing; the report itself still comes from `subagent_status(id)`. A synchronous task whose `wait` elapsed behaves the same way from then on: it posts the notice when it finishes, and a later `subagent_status(id)` returns its final report. Dispatch one task and keep working in the same cell:

```javascript
const task = await subagent("Full test suite plus a coverage report.", {background: true});
// task.id is numeric, task.status is "queued"; the run keeps going.
const draft = await bash("go build ./...");
return draft.exit_code === 0 ? "built while task " + task.id + " runs" : "build failed";
```

When the task finishes, the parent session gets one notice with its id and status; fetch the report in a later turn:

```javascript
// after the completion notice for task 7:
const done = await subagent_status(7);
return done.status === "completed" ? done.report : done.status + ": " + (done.error ?? "");
```

A synchronous call can bound only its own waiting with `{wait: seconds}`; when the deadline elapses the call detaches instead of cancelling the task, and the parent keeps the task id to query or cancel later:

```javascript
const r = await subagent("Check integration test coverage; report the gaps with file:line.", {wait: 30, inspect: true});
if (typeof r.id === "number") return "Continue without this report; fetch task " + r.id + " after its notice";
if (r.status !== "completed") throw new Error(r.error ?? r.status);
return r.report;
```

The four clocks have different jobs:

| Clock | What happens when it expires |
| --- | --- |
| `wait` (default `0`, unlimited) | The parent stops waiting; the task keeps running in the background. Time spent queued counts. |
| [`subagent_stall_after`](configuration.md) (default 300 seconds) | Status queries flag inactivity in a running task; nothing is canceled. |
| [`subagent_hard_limit`](configuration.md) (default `0`, disabled) | The task is canceled and reports `timed_out` after cleanup. Queueing and time spent in the background both count. |
| Model request timeouts | A request or idle response stream fails and can be retried under the normal model retry rules. This is not a deadline for the whole task. |

Returning a final report is not passing acceptance: `completed` only means the worker returned an answer. For structured tasks, agree on the report format in the prompt and validate it yourself; treat a missing (`no_report`) or non-conforming report as a failure — reject it explicitly or retry under your policy — and never consume progress, partial text or a child's stderr as the result. qit does not check report contents and does not resume or checkpoint a task: a task runs once, and after `/clear`, a session switch or exit its id is gone.

When delegating, the parent should populate `refs` from evidence paths and line ranges already known for the task, and omit it when none are known. qit does not infer paths from arbitrary prompt text. `refs` accepts up to 12 workdir-relative paths with optional `read` offsets and limits (zero uses the read default). The worker's model endpoint receives the reference names, not contents or image attachments; send only paths suitable for that endpoint. Absolute paths, escaping paths and symlinks that point outside the working directory are rejected. qit doesn't promise the target exists or is readable; the worker reads it using its existing tools and permissions. This is a handoff aid, not a filesystem sandbox or a snapshot.

`workflow` keeps an in-memory checklist of the steps of the task (it is gone on resume), and an item marked `requires_evidence` can only be completed after a `bash`, `write` or `edit` succeeded in that turn. The terminal footer shows subagent checklist progress, active steps and recent tool activity. After a task goes into the background (including after a soft `wait` expires), its task-numbered row keeps updating in the interactive terminal, even while you edit the next prompt. Rows disappear when the task ends. These live updates do not enter the parent model’s context or start a turn.

The terminal shows the whole code of each `run` call (dim, up to 200 lines) with its tool calls under it; `"run_code": false`, globally or in a profile, shows one line per call instead, and `/config` switches it.
