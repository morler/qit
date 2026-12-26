# External tools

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

`"off"` disables one, and a tool that isn't installed is skipped. `/config` shows which are active. Values like `{file}` and `{msg}` are passed as environment variables, never pasted into the command; [`schema.json`](../internal/config/schema.json) has the details and defaults.
