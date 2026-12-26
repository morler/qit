# Configuration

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

Every key is described in [`internal/config/schema.json`](../internal/config/schema.json). `qit -check-config` checks the config without calling any API. Or just ask qit to change a setting: the built-in `qit-config` skill knows the format.

## MCP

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

## Jev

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

## LSP

```json
{
  "lsp": {"command": "gopls", "args": ["serve"]}
}
```

With `lsp` set, code mode also has `lsp(action, file_path, line, column)`, which asks the configured Go language server (`gopls` by default, installed by you; the command comes from your config and is never discovered from the repository) for Go semantic `definition` or `references` at a 1-based line and column (the column counted in UTF-16 code units like editors). It reads the file from disk and syncs the changed document before each query, so saved edits are never silently stale. The server starts on the first query, is reused within one workspace and mode, and is shut down on exit, mode change, permission narrowing or session switch. It runs inside the same sandbox as `bash` (project mode requires a usable OS sandbox; read-only mode refuses `lsp` because it starts a process). Results are capped at 100 locations with `truncated` and `total` when cut; a missing server, a startup failure, a query timeout or an engine error return `status` values `not_installed`, `not_ready`, `timeout` or `unavailable` (fall back to `rg`); qit never accepts workspace edits from the server. The function is registered at startup: restart qit to enable or disable it, and a profile's `lsp` replaces the top-level object (`null` resets it).
