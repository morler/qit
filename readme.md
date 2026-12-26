# qit

A small coding agent for the terminal, built just because. It started as a fork of [paul-nameless/qi](https://github.com/paul-nameless/qi) and is now maintained independently.

![qit fixing a failing test, then the command menu and /context](demo.gif)

## Philosophy

- **Minimal.** One Go binary, about 20 MB of RAM, plain scrolling output instead of a fullscreen UI.
- **One dependency**, vendored: `golang.org/x/sys` for the terminal. Everything else is the standard library.
- **Reuse.** One small built-in fuzzy picker serves every menu: the `/` command list, `@` files, ctrl+r prompt history, `/resume` sessions and `/config`; `qit pick` offers it to scripts, and fzf can replace it. `$EDITOR` (long prompts), `$PAGER` (history), `pbcopy` (copy) and `terminal-notifier` (notifications) do the rest. See [External tools](docs/external-tools.md).
- **Shared agent instructions:** reads `~/.agents/AGENTS.md`, then `AGENTS.md` from every directory between the git root and the working directory (outermost first). Global skills, commands and hooks default to `~/.agents/skills`, `~/.agents/commands` and `~/.agents/settings.json`; project `.claude` and qit config-directory locations for these resources are still supported.

## What it does

- Talks to any OpenAI-compatible API, and Anthropic's native API.
- Code mode only: the model's one tool, `run`, executes JavaScript in qit's own VM that calls `read`, `write`, `edit`, `bash`, `jobs`, `workflow`, `subagent`, `subagent_status`, `subagent_cancel`, `tool_search`, `mcp` (plus `jev` and `lsp` when configured), so a whole step (search, read, edit, test) is one call, with independent calls in parallel. Long builds and servers run as background bash jobs; the agent gets a message when one exits instead of polling, and the line after each answer shows how many are still running (`2 bg jobs`). See [Code mode](docs/code-mode.md).
- Prompt caching, sessions saved as JSONL, automatic compaction when the context fills up and idle compaction. After a successful compaction, automatic and idle compaction wait for at least 20% growth from the compacted context size. Manual compaction and context-overflow recovery can still run.
- In a terminal, answers and dimmed reasoning render Markdown as it streams. Tables adapt to the terminal width, wrapping cells without truncation or switching to a vertical key–value list when the columns cannot fit. Non-TTY output keeps the original Markdown.
- MCP servers start on demand, with per-server limits on which tools the agent may use.
- Three modes cycled with shift+tab: yolo (default, no limits), read-only (no edits, bash limited to an allowlist) and project (OS-sandboxed writes and bash inside the working directory, a guard against a careless model rather than a hostile one). See [Modes](docs/usage.md#modes) for the full rules.

## Install

```bash
go install github.com/morler/qit@latest
```

## Quick start

Config lives in `~/.config/qit/config.json` (`$XDG_CONFIG_HOME/qit`, `$QI_CONFIG_DIR`; sessions in `~/.local/share/qit` or `$XDG_DATA_HOME/qit`):

```json
{
  "providers": {
    "openrouter": {
      "base_url": "https://openrouter.ai/api/v1",
      "api_key_shell": "pass show openrouter-api-key"
    }
  }
}
```

```bash
qit                             # interactive
qit -q "fix the failing test"   # one prompt, answer on stdout
```

See [Configuration](docs/configuration.md) for profiles, providers, MCP, Jev, LSP and all keys, and [Usage](docs/usage.md) for CLI flags, keys, slash commands and mode details.

## Documentation

- [Configuration](docs/configuration.md) — config files, providers, profiles, subagent settings, MCP, Jev, LSP, all config keys
- [Code mode](docs/code-mode.md) — the `run` tool, jsvm language subset, functions, hooks, background jobs, subagents, workflow
- [Usage](docs/usage.md) — CLI flags, keyboard shortcuts, modes, OSC 7501, images, slash commands, skills, session JSONL
- [External tools](docs/external-tools.md) — built-in picker, `qit pick`, pager, copy, notify, config keys
