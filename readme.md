# qit

A small coding agent for the terminal, built just because. It started as a fork of [paul-nameless/qi](https://github.com/paul-nameless/qi) and is now maintained independently.

![qit fixing a failing test, then the command menu and /context](demo.gif)

## Philosophy

- **Minimal.** One Go binary, about 20 MB of RAM, plain scrolling output instead of a fullscreen UI.
- **One dependency**, vendored: `golang.org/x/sys` for the terminal. Everything else is the standard library.
- **Reuse.** One small built-in fuzzy picker serves every menu: the `/` command list, `@` files, ctrl+r prompt history, `/resume` sessions and `/config`; `qit pick` offers it to scripts, and fzf can replace it. `$EDITOR` (long prompts), `$PAGER` (history), `pbcopy` (copy) and `terminal-notifier` (notifications) do the rest. See [External tools](#external-tools).
- **Shared agent instructions:** reads `~/.agents/AGENTS.md`, then `AGENTS.md` from every directory between the git root and the working directory (outermost first). Global skills, commands and hooks default to `~/.agents/skills`, `~/.agents/commands` and `~/.agents/settings.json`; project `.claude` and qit config-directory locations for these resources are still supported.

## What it does

- Talks to any OpenAI-compatible API, and Anthropic's native API.
- Code mode only: the model's one tool, `run`, executes JavaScript that calls `read`, `write`, `edit`, `bash`, `jobs`, `workflow`, `subagent`, `subagent_status`, `subagent_cancel`, `tool_search`, `mcp` (plus `jev` when the Jev config is set and `lsp` when the LSP config is set), so a whole step (search, read, edit, test) is one call, with independent calls in parallel. The JavaScript engine is qit's own. See [Code mode](#code-mode). Long builds and servers run as background bash jobs; the agent gets a message when one exits instead of polling, and the line after each answer shows how many are still running (`2 bg jobs`).
- Prompt caching, sessions saved as JSONL, automatic compaction when the context fills up and idle compaction. After a successful compaction, automatic and idle compaction wait for at least 20% growth from the compacted context size. Manual compaction and context-overflow recovery can still run.
- In a terminal, answers and dimmed reasoning render Markdown as it streams. Tables adapt to the terminal width, wrapping cells without truncation or switching to a vertical key–value list when the columns cannot fit. Non-TTY output keeps the original Markdown.
- MCP servers start on demand, with per-server limits on which tools the agent may use.
- Three modes, cycled with shift+tab: yolo (default, no limits), read-only (no edits, bash limited to an allowlist) and project (files can only change inside the working directory, plus temp, package and build caches, `~/.Trash` and `project_writable` dirs, and never git's config, hooks or the `.git` entry itself; bash runs in an OS sandbox (and is refused when none is usable) without terminal devices, so tools that need a pseudo-terminal fail, with the network on and, on macOS, no unix sockets outside the project except DNS and ssh-agent). Project mode is for trying models you don't trust with your files yet: it stops them changing things outside the project, not what they read or send, so secrets on disk and your credentials (git push, gh, cloud CLIs) are still reachable, and your hooks and MCP servers run outside it. It is a guard against a careless model, not a boundary against a hostile one: a model can still leave git settings in a nested repo or another worktree inside the project that run when you use git there. On Linux (bwrap) unix sockets are not limited, and git's `commondir` and `config.worktree` are protected only if they exist when the session starts. Since `.git/config` can't change, git can't record branch upstreams there (`push -u`, `--track` print a warning after doing the rest). Extra writable dirs go in `"project_writable"` (a socket in one of them, e.g. a Docker socket's folder, becomes reachable too). `-project`, `-read-only` or `"mode": "yolo" | "project" | "read-only"` in the config (globally or per profile, e.g. project for a model you're trying out) pick the start mode; `/profile` applies a profile's mode.

## Install

```bash
go install github.com/morler/qit@latest
```

## Configure

`~/.config/qit/config.json` (`$XDG_CONFIG_HOME/qit` when set, or `$QI_CONFIG_DIR`; sessions go to `~/.local/share/qit`, or `$XDG_DATA_HOME/qit`):

```json
{
  "providers": {
    "openrouter": {
      "base_url": "https://openrouter.ai/api/v1",
      "api_key_shell": "pass show openrouter-api-key"
    },
    "anthropic": {
      "api": "anthropic",
      "api_key": "sk-i-like-to-keep-api-keys-in-plain-config-files"
    },
    "gemini": {
      "api": "gemini",
      "api_key_shell": "pass show google-api-key"
    }
  },
  "default_profile": "luna",
  "profiles": {
    "luna": {"provider": "openrouter", "model": "openai/gpt-6-luna", "reasoning_effort": "low"},
    "opus": {"provider": "anthropic", "model": "claude-opus-5-5", "subagent_profiles": ["haiku", "opus"]},
    "haiku": {"provider": "anthropic", "model": "claude-haiku-5-5", "use_for": "fast and cheap; search, summaries"}
  }
}
```

Top-level keys apply to every profile; a profile overrides them. `qit -p opus` picks a profile for that run; `/profile opus` switches while running and makes it the default for next time; `-model` overrides the model for one run. A provider's key comes from `api_key` (the key itself), `api_key_shell` (a command that prints it, so the key stays out of the file), or the environment: `ANTHROPIC_API_KEY` for `"api": "anthropic"`, `GOOGLE_API_KEY` for `"api": "gemini"`, `OPENROUTER_API_KEY` only for an openrouter.ai `base_url`, and `OPENAI_API_KEY` for any other host, so an environment key is never sent to a server it doesn't belong to.

`subagent_profiles` lists the profiles the agent may run as subagents (the first is the default); without it subagents run with the agent's own setup. A subagent runs as `qit -p <name>`: the profile gives it the model side (model, provider, effort, limits, `system_prompt_file`, `instruction_files`, `skill_dirs`), never more access; subagents inherit the parent's mode at launch unless called with `{inspect: true}`, which forces read-only mode. The parent's `project_writable`, `read_only_allow`, MCP servers and hook files still apply. Each session can attempt up to 20 subagent calls, including failed calls; the quota survives compaction and resume, and `/clear` starts a new quota. If the project's hooks changed since the parent trusted them, its subagents refuse to start until you restart qit and review them. A profile's `use_for` tells the agent when to pick it. qit prints the menu under the banner at start and after a `/profile` that changes it. `Agent`/`Task` hooks get `tool_input.profile` when the model passes `profile` explicitly (no longer `model`); without it the field is absent, because the default profile is chosen only when the tool runs. Set `"subagent_policy": "proactive"` to add a short per-turn hint that guides the model to delegate independent exploration, searches, reviews and summaries (several at once when they are unrelated), while leaving small edits, connected conversation, turns that already delegated and requests not to delegate alone. It never starts a subagent by itself; `/config subagent_policy` switches it at runtime and saves the change.

Set `"subagent_concurrency": 1` in a subagent profile (for example `profiles.fast`) if its backend only has one slot. A higher number lets that many run in parallel, subject to the session attempt quota. Only excess calls queue. Queued calls can be canceled. Omit the key or set it to `0` for no extra limit. Other profiles and qit sessions do not share this limit.

`"subagent_hard_limit"` sets a lifecycle limit in whole seconds (0–86400; 0 or omitted disables it). The effective parent profile at startup sets it for every task in that qit process, regardless of the child profile; restart qit to change it. It starts at dispatch, includes time queued for a profile slot, and does not reset when a task goes into the background. On expiry qit cancels the task using normal process cleanup and reports `timed_out`, not `canceled` or `failed`. If the deadline fires before the task settles, any late report is discarded. It does not change individual model request or tool timeouts, and is independent of soft `wait` and stall reporting.

`"subagent_stall_after"` sets, in seconds (default 300, minimum 1), how long a running subagent may go without new workflow or tool activity before `subagent_status` reports `stalled: true`. It is observation only: the task keeps running, its `running` status and final report never change, queued tasks never stall, and new activity clears the flag. Only real child activity refreshes `last_activity`; queries, repeated snapshots and timers do not.

To keep loading legacy `CLAUDE.md` files, list them explicitly in `instruction_files`. Use `skill_dirs` and `hook_files` to override their defaults as well.

Some gateways need extra request headers. For example OpenCode Go answers `400 MissingSessionID` unless every request carries `x-opencode-session`. Add `headers` to a provider (or to the top level / a profile); the value `{session_id}` becomes one stable id per run, so retries and turns keep the same routing:

```json
{
  "providers": {
    "opencode-go": {
      "base_url": "http://127.0.0.1:9999/v1",
      "headers": {"x-opencode-session": "{session_id}"}
    }
  }
}
```

The env key is optional for such endpoints: qit runs without an API key when a provider defines headers but no `api_key`/`api_key_shell` (and no env key is set). `Authorization`, `Content-Type`, `Content-Length` and `Host` are reserved and rejected in `headers`.

A provider's `api` picks the wire protocol: `openai` (chat completions, the default; OpenAI, OpenRouter and compatible servers), `responses` (the OpenAI Responses API, which some models need for tools with reasoning, e.g. `openai.gpt-6.2-sol` on Bedrock at `https://bedrock-mantle.us-east-1.api.aws/openai/v1`), `anthropic` or `gemini` (Google Gemini's streaming GenerateContent API; `x-goog-api-key` auth).

`"system_prompt_file": "prompt.md"` (top level or in a profile; relative to the config directory) replaces the built-in base prompt; instruction files, skills and the environment block are still added (not under `-no-tools`, which sends the prompt alone). `/profile` switches to the new profile's prompt and `/reload` re-reads the file after you edit it. `qit -system-prompt-file f` does the same for one run, wins over every profile, and is passed to subagents; for a one-off `-no-tools` run, `-system-prompt-file <(echo "...")` works too (qit reads the file again for subagents, `/profile` and `/reload`, so use a real file elsewhere).

`"request_reduction": true` (top level or in a profile) enables an experimental pilot for the `anthropic` API. qit waits for the prompt cache TTL to elapse before first shortening a complete, successful `go test` or `go build` result of at least 3,000 bytes that it has sent in full on two successful requests. It keeps the original session history and archives the full text in the private session scratch directory. The request gets excerpts and a path for line-range reads. This setting defaults to `false`.

Every key is described in [`internal/config/schema.json`](internal/config/schema.json). `qit -check-config` checks the config without calling any API. Or just ask qit to change a setting: the built-in `qit-config` skill knows the format.

### MCP

```json
{
  "mcp": {
    "github": {
      "command": "github-mcp-server",
      "args": ["stdio"],
      "tools": ["get_*", "list_*", "create_issue"],
      "exclude_tools": ["*_secret*"]
    }
  },
  "profiles": {
    "work": {"mcp": {"jira": {"command": "jira-mcp"}}},
    "offline": {"mcp": {"github": null}}
  }
}
```

The agent finds MCP tools with `tool_search()` and calls them with `mcp()`, so they never fill up the tool list. `tools` and `exclude_tools` are glob patterns; hidden tools don't show up in search and calls to them are refused. Top-level servers are available in every profile, and a profile can add servers, replace one, or drop one with `null`. `/mcp` shows what's running. This keeps the model away from the wrong tools; it's not a sandbox, since `bash` can still run anything.

### Jev

```json
{
  "jev": {
    "endpoint": "https://api.typesafe.ai/v1/systemone",
    "model": "jev-latest",
    "api_key_shell": "pass show typesafe-api-key | head -n 1"
  }
}
```

With `jev` set (or `TYPESAFE_API_KEY` in the environment), code mode also has `jev(state, questions, {model, assets, long_context})`, which asks TypeSafe's System One API typed questions about one state: `state` is non-empty text, an object or an array; `questions` maps ids to `{type, instructions, criteria?}` with type `noul` (gives P(yes)), `choice` (criteria maps options to descriptions), `score` (criteria lists levels) or `box` (asks about images). It returns `{model, answers, usage}`; `model` overrides `jev.model`, `assets` sends image refs (`{type: "image", format: "png"|"jpg"|"jpeg", data_base64}`), `long_context: true` allows a longer state and images, and `assets` or a `box` question sends the `TypeSafe-Danger-Zone-Images: true` header. The defaults are the endpoint `https://api.typesafe.ai/v1/systemone` and model `jev-latest`; the key comes from `jev.api_key`, `jev.api_key_shell` or `TYPESAFE_API_KEY`. A custom endpoint, such as a local DJev server at `http://127.0.0.1:8011/v1/systemone`, works without a key and gets no Authorization header; the default endpoint requires one and fails before sending. The function is registered at startup, so restart qit to enable or disable it (`/profile` updates endpoint, model and key of an already-enabled function); a profile's `jev` replaces the top-level object and `null` resets it. Read-only mode refuses `jev` because it sends data to an external API. Transient failures (408, 429, 5xx, network) retry up to 4 times, and an API key echoed in an error is redacted.

### LSP

```json
{
  "lsp": {"command": "gopls", "args": ["serve"]}
}
```

With `lsp` set, code mode also has `lsp(action, file_path, line, column)`, which asks the configured Go language server (`gopls` by default, installed by you; the command comes from your config and is never discovered from the repository) for Go semantic `definition` or `references` at a 1-based line and column (the column counted in UTF-16 code units like editors). It reads the file from disk and syncs the changed document before each query, so saved edits are never silently stale. The server starts on the first query, is reused within one workspace and mode, and is shut down on exit, mode change, permission narrowing or session switch. It runs inside the same sandbox as `bash` (project mode requires a usable OS sandbox; read-only mode refuses `lsp` because it starts a process). Results are capped at 100 locations with `truncated` and `total` when cut; a missing server, a startup failure, a query timeout or an engine error return `status` values `not_installed`, `not_ready`, `timeout` or `unavailable` (fall back to `rg`); qit never accepts workspace edits from the server. The function is registered at startup: restart qit to enable or disable it, and a profile's `lsp` replaces the top-level object (`null` resets it).

### Code mode

The model gets a single tool, `run`, which executes JavaScript in an in-process VM. The engine is qit's own (`internal/jsvm`): a subset of JavaScript in plain Go with no dependencies. Classes, generators, user-defined getters/setters and `BigInt` are left out. Synchronous `using` with `Symbol.dispose`, `DisposableStack` and `SuppressedError` are supported; `await using` and `AsyncDisposableStack` are not. On qit's benchmarks it is faster than goja and QuickJS in all 16 tests and adds 1.2 MB to the binary. It ran all 501 cells written by real models in testing.

Cells also accept TypeScript type annotations, generics, type aliases, interfaces and assertions. These are erased during parsing; there is no type checking, and enums, namespaces and modules are unsupported. The VM provides `atob` and `btoa` for Latin-1 Base64, `DOMException`, `performance.now()` and `queueMicrotask()`. See [`internal/jsvm/doc.go`](internal/jsvm/doc.go) for the full language and runtime limits.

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
| [`subagent_stall_after`](#configure) (default 300 seconds) | Status queries flag inactivity in a running task; nothing is canceled. |
| [`subagent_hard_limit`](#configure) (default `0`, disabled) | The task is canceled and reports `timed_out` after cleanup. Queueing and time spent in the background both count. |
| Model request timeouts | A request or idle response stream fails and can be retried under the normal model retry rules. This is not a deadline for the whole task. |

Returning a final report is not passing acceptance: `completed` only means the worker returned an answer. For structured tasks, agree on the report format in the prompt and validate it yourself; treat a missing (`no_report`) or non-conforming report as a failure — reject it explicitly or retry under your policy — and never consume progress, partial text or a child's stderr as the result. qit does not check report contents and does not resume or checkpoint a task: a task runs once, and after `/clear`, a session switch or exit its id is gone.

When delegating, the parent should populate `refs` from evidence paths and line ranges already known for the task, and omit it when none are known. qit does not infer paths from arbitrary prompt text. `refs` accepts up to 12 workdir-relative paths with optional `read` offsets and limits (zero uses the read default). The worker's model endpoint receives the reference names, not contents or image attachments; send only paths suitable for that endpoint. Absolute paths, escaping paths and symlinks that point outside the working directory are rejected. qit doesn't promise the target exists or is readable; the worker reads it using its existing tools and permissions. This is a handoff aid, not a filesystem sandbox or a snapshot.

`workflow` keeps an in-memory checklist of the steps of the task (it is gone on resume), and an item marked `requires_evidence` can only be completed after a `bash`, `write` or `edit` succeeded in that turn. The terminal footer shows subagent checklist progress, active steps and recent tool activity. After a task goes into the background (including after a soft `wait` expires), its task-numbered row keeps updating in the interactive terminal, even while you edit the next prompt. Rows disappear when the task ends. These live updates do not enter the parent model’s context or start a turn.

The terminal shows the whole code of each `run` call (dim, up to 200 lines) with its tool calls under it; `"run_code": false`, globally or in a profile, shows one line per call instead, and `/config` switches it.

## Use

```bash
qit                             # interactive
qit -c                          # continue the last session here
qit -r [id]                     # pick a session to resume, or resume <id>
qit -q "fix the failing test"   # one prompt, answer on stdout
qit -q "list files" -json       # stream the session entries (meta, message, compaction, drop, usage) as JSON lines on stdout; with -c or -r <id>, the meta line then this run's entries
git diff | qit -q "review this"
cat notes.md | qit -no-tools -q "summarize"   # no tools: the model answers from the prompt and stdin alone and can't read files or run commands (hooks still run); the system prompt is only qit's short no-tools prompt or your -system-prompt-file, without instruction files or the environment block
```

Keys: shift+tab cycles yolo, read-only and project, ctrl+g opens `$EDITOR`, ctrl+r searches past prompts, `@` picks files, alt+c copies the session id (on macOS the terminal must send Option as Alt), alt+enter adds a newline, esc or ctrl+c stops the agent. Text typed while it works is sent with the next tool results.

In terminals that support [OSC 7501](https://tuios.dev/docs/program-status), such as TUIOS, interactive qit reports when a turn is working, done, or has failed. A canceled turn returns to idle. These reports contain no prompt or reply text and do not require a hook or plugin.

Images: local PNG, JPEG and GIF files whose paths appear in the final answer of a turn are drawn after it (up to 4) in terminals with the kitty graphics protocol (Ghostty, kitty), not inside tmux or screen. `"terminal_images": false` turns this off, globally or in a profile.

Commands: `/help`, `/keys`, `/status`, `/config`, `/clear`, `/context`, `/compact`, `/usage`, `/reload`, `/resume`, `/history`, `/copy`, `/profile`, `/effort`, `/skills`, `/mcp`, `/exit` (alias `/quit`), plus `/<skill or command>`. `/` on an empty line opens the picker. `/config` shows the config file, the external tools and the settings `run_code`, `show_reasoning`, `terminal_images` and `subagent_policy`, then opens the picker: Enter switches the highlighted setting and saves it to the config file (into the active profile when the profile sets it), Esc closes. `/config run_code` does it without the picker.

`/copy` copies the last answer, `/copy code` its last code block and `/copy id` (or alt+c) the session id.

`/usage` shows spend for this session (with its subagents), each of the last 7 days, the last 30 days, and the 30 days by model and by project, from all session files, as styled tables. Cost the provider reports (OpenRouter) is exact; the rest is estimated, marked `~`, from [models.dev](https://models.dev) prices, which qit downloads when `/usage` runs, at most once a day, and caches in its data dir (Ctrl-C stops it). Prices are matched by model id: `vendor/model` ids at OpenRouter's price, other ids at Bedrock's, Anthropic's, OpenAI's or Google's own price, so the same id served by another provider gets that list price; Anthropic cache writes use the TTL recorded for each request. Older sessions without that field use the interactive (1 hour) or headless (5 minute) default. Models models.dev does not list that way (for example Routeway's) show "no price". It counts what the session files recorded: rejected replies, failed summaries and retried attempts are included when the provider reported their usage before failing.

Invoke an installed skill with `$name` anywhere in a prompt or with `/name [args]` at the start. The skill body is added to that user message, not the system prompt; repeated references in one message expand once. Built-in slash commands win over skills, and skills win over same-named command files. Use `$name` to invoke a skill that shares a built-in command name. Skill invocations also work in queued messages and headless user prompts. In a shell, single-quote `$name` to prevent shell expansion. When `-q` is combined with piped data, only the query is scanned for skill invocations.

The session JSONL (also streamed by `-q -json`) includes `usage.request` beside the reported usage for each model stream attempt, including failures with no reported usage. It records the request kind, agent attempt number, HTTP attempt count, duration, tool-result text bytes, estimated input tokens before and after reduction, the reduction reason, and counts of reduced or deferred results and archive failures. `prefix_change` and `shared_prefix_tokens` compare the request with its predecessor within the current run using the system, tools and whole message blocks. Actual cache reads and writes are in `usage.cache_read` and `usage.cache_write`. Each stream entry carries the available usage once, even if the HTTP layer retried before a response.

## External tools

Whenever qit needs you to pick something, it opens its built-in picker: type to filter (fuzzy; a capital letter makes it case-sensitive), up/down to move, Enter to pick, Esc to close (in the `/` menu, Backspace on an empty filter closes it and removes the `/`; in its argument lists it removes the space after the command). In the `/` menu and its argument lists (`/profile`, `/copy`, ...), Tab puts the highlighted item into the input line without running it (`/` then `comp` Tab gives `/compact ` for adding a focus); elsewhere Tab picks like Enter.

| You press | You get |
|---|---|
| `/` on an empty line | command menu: commands and skills with descriptions |
| `@` | file browser: every entry of a folder, folders first; type a path ending in `/` to jump to it, Enter opens a folder, left (or backspace on an empty filter) goes up, tab picks the folder itself. In a prompt, Space ends the path query and returns to typing your message |
| ctrl+r | prompt history, newest first |
| `/resume`, `qit -r` | sessions, searchable by their first message |

`qit pick` is the same picker for scripts: it reads lines on stdin (a tab splits a name from a description, `-d` searches descriptions too), prints the chosen line and exits 1 when cancelled; `qit pick -f` browses files instead, so `vim "$(qit pick -f)"` works.

Other jobs go to the usual tools the same way: `$PAGER` (or `less -R`) for `/history`, `pbcopy`/`wl-copy`/`xclip` for `/copy`, and `terminal-notifier`/`notify-send` to tell you a turn finished while you were in another window.

Each tool is a shell command in the config (`picker`, `file_picker`, `history_picker`, `session_picker`, `pager`, `copy_cmd`, `notify_cmd`), so you can swap in anything that reads lines and prints a choice, or a file manager for files. `"builtin"` is the default picker; with fzf, `/resume` shows a preview of each session but `/config` closes after one switch:

```json
{
  "picker": "fzf --height=40% --reverse --no-multi --bind=ctrl-z:ignore --delimiter='\t' --nth=1 --prompt={prompt}",
  "file_picker": "yazi --chooser-file={file}",
  "notify_cmd": "off"
}
```

`"off"` disables one, and a tool that isn't installed is skipped. `/config` shows which are active. Values like `{file}` and `{msg}` are passed as environment variables, never pasted into the command; [`schema.json`](internal/config/schema.json) has the details and defaults.
