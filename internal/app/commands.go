package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/morler/qit/internal/agent"
	"github.com/morler/qit/internal/llm"
	"github.com/morler/qit/internal/mcp"
	"github.com/morler/qit/internal/session"
	"github.com/morler/qit/internal/tools"
	"github.com/morler/qit/internal/ui"
)

const keysText = `Keys:
  shift+tab          cycle yolo / read-only / project
  ctrl+g             edit the prompt in $EDITOR
  ctrl+r             pick a prompt from history
  @                  pick files to insert (at the start of a word)
  alt+c              copy the session id
  alt+enter, ctrl+j  newline
  ctrl+c, esc        cancel the running turn (ctrl+c twice at the prompt quits)
  typing during a turn queues a message that is sent after the next tool results`

type command struct {
	name    string
	args    string
	help    string
	short   string
	quit    bool
	run     func(r *repl, args string)
	pickArg func(r *repl) (text string, submit bool)
}

var copyItems = []pickItem{{"answer", "the last answer"}, {"code", "its last code block"}, {"id", "the session id"}}

var commandList []command

func init() {
	commandList = []command{
		{name: "help", help: "this help", short: "show commands", run: func(r *repl, _ string) { r.display.Info(helpText()) }},
		{name: "keys", help: "key bindings", short: "show key bindings", run: func(r *repl, _ string) { r.display.Info(keysText) }},
		{name: "status", help: "model, effort, profile, mode, context, session id and file", short: "show the current session status", run: func(r *repl, _ string) { r.display.Info(r.status()) }},
		{name: "config", args: "[setting]", help: "config file, external tools and settings; switch a setting and save it (picker without a name)", short: "show the config and switch settings", run: (*repl).configCmd},
		{name: "goal", args: "[objective]", help: "automatically pursue an objective; omit it to show progress, Ctrl-C or Esc to stop", short: "automatically pursue an objective", run: (*repl).goalCmd},
		{name: "clear", help: "start a new session", short: "start a new session", run: func(r *repl, _ string) { r.clear() }},
		{name: "usage", help: "spend of this session (with its subagents), each of the last 7 days and the last 30 days, by model and by project, from all session files; cost the provider reported is exact (OpenRouter), the rest is estimated (~) from models.dev prices, refreshed daily; models it does not list show no price", short: "show spend: session, days, models, projects", run: (*repl).usage},
		{name: "context", help: "show what takes space in the context", short: "show what takes space in the context", run: func(r *repl, _ string) { r.display.Info(r.agent.ContextReport()) }},
		{name: "reload", help: "re-read skills, commands and instruction files (rebuilds the cached prompt)", short: "re-read skills, commands and instruction files", run: func(r *repl, _ string) { r.reload() }},
		{name: "compact", args: "[focus]", help: "summarize the conversation to free context (optional focus for the summary)", short: "summarize the conversation to free context", run: (*repl).compact},
		{name: "resume", args: "[id]", help: "switch to another session of this directory (picker without id)", short: "switch to another session", run: func(r *repl, args string) { r.report(r.resume(args)) }},
		{name: "history", help: "open the whole conversation in the pager", short: "open the conversation in the pager", run: func(r *repl, _ string) { r.report(r.showHistory()) }},
		{name: "copy", args: "[answer|code|id]", help: "copy the last answer, its last code block or the session id (alt+c) to the clipboard", short: "copy the answer, code or session id", run: func(r *repl, args string) { r.report(r.copyAnswer(args)) }, pickArg: func(r *repl) (string, bool) { return r.pickArg("copy", copyItems) }},
		{name: "profile", args: "[name]", help: "show or switch the profile", short: "switch the profile", run: (*repl).profile, pickArg: (*repl).pickProfile},
		{name: "effort", args: "[level]", help: "show or switch the reasoning effort (" + strings.Join(effortNames(), ", ") + ")", short: "switch the reasoning effort", run: (*repl).effort, pickArg: func(r *repl) (string, bool) { return r.pickArg("effort", r.effortItems()) }},
		{name: "skills", help: "list skills (use $name or /name [args] to run one)", short: "pick a skill", run: func(r *repl, _ string) { r.display.Info(r.skillList()) }, pickArg: (*repl).pickSkill},
		{name: "mcp", help: "start MCP servers and show their status and enabled tools", short: "show MCP servers and their enabled tools", run: func(r *repl, _ string) { r.showMCP() }},
		{name: "exit", help: "quit", short: "quit", quit: true},
		{name: "quit", help: "alias for /exit", short: "quit (alias for /exit)", quit: true},
	}
}

func findCommand(name string) *command {
	for i := range commandList {
		if commandList[i].name == name {
			return &commandList[i]
		}
	}
	return nil
}

func helpText() string {
	width := 0
	for _, c := range commandList {
		width = max(width, len(usageOf(c)))
	}
	var b strings.Builder
	b.WriteString("Commands:")
	for _, c := range commandList {
		fmt.Fprintf(&b, "\n  %-*s  %s", width, usageOf(c), c.help)
	}
	return b.String()
}

func usageOf(c command) string {
	return strings.TrimSpace("/" + c.name + " " + c.args)
}

func pickerItems() []pickItem {
	var items []pickItem
	for _, c := range commandList {
		items = append(items, pickItem{c.name, c.short})
	}
	return items
}

func (r *repl) handleInput(line string) (string, bool) {
	if !strings.HasPrefix(line, "/") || strings.HasPrefix(line, "//") {
		return strings.TrimPrefix(line, "/"), false
	}
	name, args := splitInvocation(line[1:])
	if strings.Contains(name, "/") {
		return line, false
	}
	if c := findCommand(name); c != nil {
		if c.quit {
			return "", true
		}
		c.run(r, args)
		return "", false
	}
	if findSkill(r.skills, name) != nil {
		return line, false
	}
	text, err := r.expandCommand(name, args)
	switch {
	case err != nil:
		r.display.Error(err.Error())
	case text != "":
		return text, false
	default:
		r.display.Error("unknown command /" + name + " (try /help)")
	}
	return "", false
}

func (r *repl) clear() {
	if err := r.newSession(); err != nil {
		r.display.Error(err.Error())
		return
	}
	r.display.Info("new session " + r.agent.Session().ID)
}

func (r *repl) compact(focus string) {
	err := r.cancellable(func(ctx context.Context) error { return r.agent.Compact(ctx, focus) })
	if errors.Is(err, context.Canceled) {
		r.display.Info("compaction cancelled")
	} else if err != nil {
		r.display.Error(err.Error())
	}
}

func (r *repl) switchThen(args string, switchTo func(string) error, show func() string) {
	if args == "" {
		r.display.Info(show())
		return
	}
	if err := switchTo(args); err != nil {
		r.display.Error(err.Error())
		r.display.Info(show())
		return
	}
	summary, _, _ := strings.Cut(show(), "\n")
	r.display.Info(summary)
}

func (r *repl) profile(args string) { r.switchThen(args, r.switchProfile, r.profileInfo) }

func (r *repl) effort(args string) {
	r.switchThen(args, r.setEffort, func() string { return "effort: " + effortName(r.agent.Config().ReasoningEffort) })
}

func (r *repl) skillList() string {
	var lines []string
	for _, s := range r.skills {
		lines = append(lines, "  /"+s.Name)
	}
	for _, c := range r.commands {
		lines = append(lines, "  /"+c.Name+" (command)")
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func (r *repl) showMCP() {
	if r.mcp == nil {
		r.display.Info(r.noMCP())
		return
	}
	var errs map[string]error
	_ = r.cancellable(func(ctx context.Context) error {
		errs = startMCP(ctx, r.mcp, r.display.Info)
		return nil
	})
	r.display.Info(mcpReport(r.mcp.Status(), errs))
}

func (r *repl) noMCP() string {
	if len(r.agent.Config().MCP) > 0 {
		return "qit started without MCP servers; restart to use the ones in this profile"
	}
	return "no MCP servers configured (add \"mcp\" to " + r.configFile() + ")"
}

func startMCP(ctx context.Context, m *mcp.Manager, info func(string)) map[string]error {
	errs := map[string]error{}
	for _, name := range m.Names() {
		if ctx.Err() != nil {
			errs[name] = ctx.Err()
			continue
		}
		info("starting " + name + "…")
		if err := m.Start(ctx, name); err != nil {
			errs[name] = err
		}
	}
	return errs
}

func mcpReport(servers []mcp.Status, errs map[string]error) string {
	lines := make([]string, len(servers))
	for i, s := range servers {
		lines[i] = mcpLine(s, errs[s.Name])
	}
	return strings.Join(lines, "\n")
}

func mcpLine(s mcp.Status, startErr error) string {
	switch {
	case errors.Is(startErr, context.Canceled):
		return s.Name + ": cancelled"
	case errors.Is(startErr, context.DeadlineExceeded):
		return s.Name + ": timed out"
	case startErr != nil:
		return fmt.Sprintf("%s: failed: %v", s.Name, startErr)
	case s.Err != nil:
		return fmt.Sprintf("%s: failed: %v", s.Name, s.Err)
	case s.State != mcp.Started:
		return s.Name + ": " + s.State.String()
	}
	line := fmt.Sprintf("%s: started · %d tools", s.Name, len(s.Tools))
	if len(s.Tools) > 0 {
		line += ": " + strings.Join(s.Tools, ", ")
	}
	if s.Hidden > 0 {
		line += fmt.Sprintf(" · %d hidden", s.Hidden)
	}
	return line
}

func (r *repl) loadPrompt() error {
	cfg := r.agent.Config()
	if err := cfg.ReadSystemPrompt(); err != nil {
		return fmt.Errorf("system_prompt_file: %w; the system prompt is unchanged", err)
	}
	scratch := ""
	if s := r.agent.Session(); s != nil {
		scratch = agent.ScratchDir(s.ID)
	}
	skills, sys := agent.LoadPrompt(r.agent.Cwd(), cfg, scratch)
	r.agent.SetSystem(sys)
	r.skills = skills
	return nil
}

func (r *repl) reload() {
	before := r.agent.System()
	if err := r.loadPrompt(); err != nil {
		r.display.Error(err.Error())
		return
	}
	r.commands = agent.LoadCommands(agent.ProjectRoots(r.agent.Cwd()))
	note := "unchanged"
	if r.agent.System() != before {
		note = "changed; the next request rewrites the prompt cache"
	}
	r.display.Info(fmt.Sprintf("reloaded %d skills, %d commands; system prompt %s · %s", len(r.skills), len(r.commands), note, "context "+r.agent.ContextUsage()))
}

func (r *repl) usage(string) {
	src := r.prices
	if src == nil {
		src = defaultPrices()
		r.prices = src
	}
	if src.willFetch() {
		r.display.Info("fetching prices from " + src.url + " (Ctrl-C skips it)")
	}
	var book *priceBook
	var priceErr error
	_ = r.cancellable(func(ctx context.Context) error {
		book, priceErr = src.load(ctx)
		return nil
	})
	var text string
	err := r.cancellable(func(ctx context.Context) error {
		var err error
		text, err = usageReport(ctx, usageOptions{root: session.Root(), session: r.agent.Session(), subagent: session.Dir(r.agent.Cwd()), now: time.Now(), book: book, nameMax: r.display.Width() - 45})
		return err
	})
	switch {
	case errors.Is(err, context.Canceled):
		r.display.Info("usage cancelled")
		return
	case err != nil:
		r.report(err)
		return
	}
	if r.display.TTY {
		text = ui.Markdown(text, r.display.Width())
	}
	r.display.Line(strings.TrimRight(text, "\n"))
	if book != nil {
		r.display.Info("~ is estimated from " + src.url + " prices (fetched " + book.Fetched.Local().Format("01-02 15:04") + "); amounts without ~ are what the provider reported")
	}
	r.report(priceErr)
}

func (r *repl) report(err error) {
	if err != nil {
		r.display.Error(err.Error())
	}
}

func (r *repl) expandCommand(name, args string) (string, error) {
	for _, c := range r.commands {
		if c.Name == name {
			body, err := readBody(c.Path)
			if err != nil {
				return "", err
			}
			return expandArgs(body, args, true), nil
		}
	}
	return "", nil
}

func readBody(path string) (string, error) {
	data, ok := tools.Embedded(path)
	if !ok {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return "", err
		}
	}
	_, body := agent.ParseFrontmatter(string(data))
	return strings.TrimSpace(body), nil
}

func expandArgs(body, args string, positional bool) string {
	placeholder := strings.Contains(body, "$ARGUMENTS")
	body = strings.ReplaceAll(body, "$ARGUMENTS", args)
	if positional && args != "" {
		fields := strings.Fields(args)
		for i := 9; i >= 1; i-- {
			key := fmt.Sprintf("$%d", i)
			if strings.Contains(body, key) {
				placeholder = true
				v := ""
				if i <= len(fields) {
					v = fields[i-1]
				}
				body = strings.ReplaceAll(body, key, v)
			}
		}
	}
	if args != "" && !placeholder {
		body += "\n\nArguments: " + args
	}
	return body
}

type notifier interface {
	Info(string)
	Error(string)
}

func userBlocks(cwd, sessionPath string, ui notifier, text, scan string, images []string) []llm.Block {
	blocks := []llm.Block{{Type: llm.BlockText, Text: text}}
	for _, tok := range pathTokens(scan) {
		if tools.ImageType(tok) == "" {
			continue
		}
		p := tok
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		if img, note, err := attachImage(sessionPath, ui, p); err == nil {
			blocks = append(blocks, img, note)
		}
	}
	for _, p := range images {
		img, note, err := attachImage(sessionPath, ui, p)
		if err != nil {
			ui.Error("image " + p + ": " + err.Error())
			continue
		}
		blocks = append(blocks, img, note)
	}
	return blocks
}

func attachImage(sessionPath string, ui notifier, path string) (llm.Block, llm.Block, error) {
	img, note, err := tools.LoadImage(keepTempImage(sessionPath, path))
	if err != nil {
		return llm.Block{}, llm.Block{}, err
	}
	info := "attached " + filepath.Base(path)
	if img.Width > 0 {
		info += fmt.Sprintf(" (%d×%d)", img.Width, img.Height)
	}
	ui.Info(info)
	return img, llm.Block{Type: llm.BlockText, Text: llm.AttachedImage(note)}, nil
}

func keepTempImage(sessionPath, path string) string {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	src, err2 := filepath.EvalSymlinks(path)
	if sessionPath == "" || err != nil || err2 != nil || !strings.HasPrefix(src, tmp+string(filepath.Separator)) {
		return path
	}
	if st, err := os.Stat(src); err != nil || !st.Mode().IsRegular() || st.Size() > 50<<20 {
		return path
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return path
	}
	sum := sha256.Sum256(data)
	dir := strings.TrimSuffix(sessionPath, ".jsonl") + "-images"
	dst := filepath.Join(dir, hex.EncodeToString(sum[:6])+strings.ToLower(filepath.Ext(path)))
	if os.MkdirAll(dir, 0o700) != nil || os.WriteFile(dst, data, 0o600) != nil {
		return path
	}
	return dst
}

func imagePaths(cwd, text string) []string {
	toks := pathTokens(strings.TrimSpace(text))
	if len(toks) == 0 {
		return nil
	}
	var out []string
	for _, tok := range toks {
		p := tok
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		st, err := os.Stat(p)
		if tools.ImageType(p) == "" || err != nil || !st.Mode().IsRegular() {
			return nil
		}
		out = append(out, p)
	}
	return out
}

func pathTokens(s string) []string {
	var out []string
	var cur strings.Builder
	quote := rune(0)
	rs := []rune(s)
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
				flush()
			} else {
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			flush()
			quote = c
		case c == '\\' && i+1 < len(rs) && rs[i+1] == ' ':
			cur.WriteRune(' ')
			i++
		case c == ' ' || c == '\n' || c == '\t':
			flush()
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return out
}
