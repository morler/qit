---
name: qit-config
description: Read and change qit's own settings. Use when the user asks about qit's config: profiles, providers, models, effort, compaction, MCP, Jev, hooks, skills or the picker.
---

# qit config

qit is the agent you are running in. Its settings are JSON files.

## Files

- `~/.config/qit/config.json`: the main config. The directory is `$QI_CONFIG_DIR` when set, else `$XDG_CONFIG_HOME/qit` when `XDG_CONFIG_HOME` is set; `~/.config/qit` below means that directory. `qit -config path.json` uses another file. Sessions live in `$QI_SESSION_DIR`, else `$XDG_DATA_HOME/qit/sessions`, else `~/.local/share/qit/sessions`.
- Profiles live under `profiles` in the config (selected with `-p name`, `default_profile` or `/profile name`).
- `system_prompt_file` (top level or in a profile; relative to the config directory) replaces the built-in base prompt; instruction files, skills and the environment block are still added.
- Related files that are not JSON config: hooks in `~/.config/qit/settings.json` (Claude Code settings format), skills in `~/.config/qit/skills/<name>/SKILL.md`, commands in `~/.config/qit/commands/*.md`.
- `qit://skills/qit-config/schema.json` is the JSON Schema (draft 2020-12) for every key: types, allowed values, defaults and what each key does. Read it before adding a key you are not sure about.

## Format

- Plain JSON: no comments, no trailing commas. Pretty-print with 2-space indentation and end the file with a newline.
- Change only what the user asked for with edit, keeping the existing key order. Write a whole file only when creating it.
- Unknown keys are errors, so use the exact names from the schema. An optional `"$schema"` key is allowed and ignored.
- Token counts are numbers or strings: `150000`, `"150k"`, `"1.5m"`. `compact_at` and `compact_idle_at` also take a share of the window: `"80%"`.

## How settings combine

1. The top-level keys are the shared settings.
2. The profile is `-p name`, else `default_profile`. Every key a profile sets replaces the top-level value as a whole, including objects (`providers`) and arrays (`subagent_profiles`); `mcp` is the exception (see MCP servers). `null` resets a key to its default. A profile cannot contain `profiles` or `default_profile`. Relative `instruction_files` are looked up in every directory from the git root down to the working directory (outermost first); duplicate paths and identical contents are skipped.
3. `provider` names an entry in `providers` (or the built-ins `claude`, `anthropic`, `openai`, `gemini`) and sets `api`, `base_url`, `api_key`, `api_key_shell` and `cache_control` from it. Connection keys set in the profile itself win over the provider's. A provider's `api` is `openai` (chat completions, default), `responses` (OpenAI Responses API), `anthropic` or `gemini` (Google Gemini). `api_key` defaults to `GOOGLE_API_KEY` for `gemini`, `ANTHROPIC_API_KEY` for `anthropic`, `OPENROUTER_API_KEY` for an OpenRouter `base_url`, and `OPENAI_API_KEY` otherwise.
4. The flags `-provider`, `-model`, `-effort` and `-system-prompt-file` override everything for one run; `-system-prompt-file` also holds across `/profile` and reaches subagents. `/effort` switches at runtime without saving anything. `/profile <name>` switches and also saves it as `default_profile` in the config file (only that value changes; formatting is kept); `-p` never saves.

## Subagents

`subagent_profiles` lists the profiles the agent may run as subagents, by name; each must exist in `profiles`, and the current profile may be listed. A subagent runs `qit -p <name>`: from that profile it takes only the model side (model, provider, effort, limits, `system_prompt_file`, `instruction_files`, `skill_dirs`); from the parent it takes the mode (unless `{inspect: true}` forces read-only), `project_writable` and `read_only_allow` as they are when the subagent starts, and the MCP servers and hook files the parent loaded at its start, so a listed profile never widens access. If the project's hooks changed since the parent trusted them, subagents fail until qit is restarted. Listed profiles are validated at startup like the active one. Give each listed profile a `use_for` saying when to pick it; the menu shows it with the profile's model and effort. Without `subagent_profiles`, subagents run the parent's own setup (`current`). `Agent`/`Task` hooks see `tool_input.profile` instead of the old `model` when the model passes `profile` explicitly; without it the field is absent, because the default profile is chosen only when the tool runs. The old `subagent_models` key is gone: move each entry into a profile with its model, provider and `use_for`, then list the profile's name in `subagent_profiles`.

Set `"subagent_concurrency": 1` in a subagent profile to serialize its calls within one parent session. Queued and running calls are cancelable. `0` (default) adds no per-profile limit. This is not a backend-wide limit shared with other profiles or qit sessions.

Set `"subagent_hard_limit"` in the parent's effective startup config to limit every task in that qit process, regardless of the child profile. Use whole seconds from `0` to `86400`; `0` (default) disables it. Time starts at dispatch, includes queueing, and continues after soft `wait` detaches. Expiry cancels the task and gives `timed_out` after cleanup. It is independent of stall reporting and model or tool timeouts.

Each parent session has up to 20 subagent attempts, including failed calls. The quota survives compaction and resume; `/clear` resets it. `kind` is a per-call task label, not a config key.

`subagent_policy` is `off` by default, so only the model decides when to delegate. Set it to `proactive` to add a short, per-turn note that guides the model to call `subagent()` for independent exploration, searches, reviews and summaries, and to start several at once when they are unrelated. It never starts a subagent by itself and leaves small edits, connected conversation, turns that already delegated and requests not to delegate alone. `/config subagent_policy` switches it immediately and saves it in the config file, into the active profile when that profile sets the key.

## Request reduction

`request_reduction` defaults to `false`. Set it globally or in an `anthropic` profile to try reducing old successful Go build and test output in model requests once the prompt cache TTL has elapsed. qit keeps the original session history and puts the full log in the session scratch directory for line-range reads. The session JSONL records request diagnostics under `usage.request`.

## Check your change

Run `qit -check-config` (add `-config path.json` when relevant). It loads the config and every profile without calling any API, checks allowed values, and prints the file and key of the first problem.

When a change takes effect in a running session:
- Most keys, including `system_prompt_file`, `skill_dirs`, `instruction_files` and `builtin_skills`: after `/profile <name>`, which re-reads the file and rebuilds the system prompt.
- Edits inside the system prompt file, skills, commands or instruction files: `/reload`.
- `mcp`, `hook_files`: only after restarting qit.
- `jev`: enabling or disabling `jev()` needs a restart (it is registered at startup when `jev` is set or `TYPESAFE_API_KEY` is in the environment); `/profile` updates endpoint, model and key of an already-enabled `jev()`.
- `mode` (`yolo`, `project`, `read-only`; globally or per profile) and `read_only`: at start, and on `/profile` to a profile that sets one; shift+tab switches the mode in a running session.
- `run_code`, `show_reasoning`, `terminal_images` and `subagent_policy`: the user can also switch them with `/config`, which saves the change to the file (into the active profile when the profile sets the key).

## MCP servers

- Top-level `mcp` servers are global: every profile gets them. A profile's `mcp` is merged by server name: a new name adds a server for that profile, an existing name replaces that server's whole entry (repeat `command` and everything else), `"name": null` removes a global server, `"mcp": null` removes all.
- `tools` (allow list) and `exclude_tools` (deny list) are glob patterns on the tool name: `*`, `?`, `[a-z]`, `[^a-z]`; case-sensitive; `*` crosses `/`. A tool is enabled when `tools` is unset or matches, and `exclude_tools` doesn't. Omit `tools` instead of writing `[]`. Change them only when the user asks: they are the user's decision.
- After a restart, `/mcp` shows each server's status, enabled tools and hidden count. `/profile` doesn't change MCP servers, and subagents keep their parent's setup.
- Filters are a guard rail, not a sandbox: `bash` can still run anything.

## Jev

- The optional top-level (or profile) `jev` object configures TypeSafe's System One (Jev) API for the `jev()` code-mode function: `endpoint` (full URL, default `https://api.typesafe.ai/v1/systemone`), `model` (default `jev-latest`), `api_key` or `api_key_shell`. The key can also come from `TYPESAFE_API_KEY`; the order is `api_key`, `api_key_shell`, then the environment.
- A profile's `jev` replaces the top-level object as a whole; `"jev": null` resets it (and turns the function off unless `TYPESAFE_API_KEY` is set). An endpoint, if set, must be an http or https URL with a host.
- qit registers `jev()` at startup when `jev` is set or `TYPESAFE_API_KEY` is in the environment; restart qit to enable or disable it. In read-only mode `jev()` is refused.
- A custom endpoint such as a local DJev server works without a key: qit sends no Authorization header when no key is set. The default endpoint requires a key and reports an error before sending.

## LSP

- The optional top-level (or profile) `lsp` object enables the `lsp()` code-mode function: `command` (default `gopls`) and `args` (default `["serve"]`). It is explicit user configuration; never guess a language server command from the repository.
- Restart qit to enable or disable it. A profile's `lsp` replaces the top-level object and `null` resets it. `lsp()` is refused in read-only mode and runs in the current sandbox in project mode.

## Secrets

- Treat `api_key` values (including `jev.api_key`) and every value under `mcp.<name>.env` as secrets: never print, copy or move them, and never put one in a file that did not have it. Prefer `api_key_shell` (for example `"pass show openrouter-api-key | head -n 1"`) over `api_key`.
- Before reading a config file, check for secrets with `grep -cE '"api_key"|"env"' FILE`. If there are any, don't read the whole file: look at only the lines you need (for example `grep -n '"model"' FILE` or a read with offset and limit) and keep `api_key` lines and the contents of `env` objects out of your output and edit strings.

## Turning this skill off

Set `"builtin_skills": false` in the config.
