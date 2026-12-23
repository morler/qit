package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/paul-nameless/qit/internal/agent"
	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/mcp"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/tools"
	"github.com/paul-nameless/qit/internal/ui"
)

type options struct {
	query            string
	cont             bool
	profile          string
	configPath       string
	model            string
	provider         string
	effort           string
	systemPromptFile string
	readOnly         bool
	project          bool
	yolo             bool
	noHooks          bool
	noTools          bool
	sessionID        string
	pickSession      bool
	resumeID         string
	json             bool
	version          string
}

const escalationWait = 6 * time.Second

func run(o options) error {
	defer proc.Settle(escalationWait)
	cfg, parent, err := resolveConfig(o)
	if err != nil {
		return err
	}
	isSub := parent.sub
	key, err := cfg.ResolveAPIKey()
	if err != nil {
		if !cfg.NoKeyOK() {
			return err
		}
		key = ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	stdinPiped := stdinHasData()
	headless := o.query != "" || stdinPiped || !ui.IsTerminal(os.Stdin)
	if err := checkJSON(o, headless); err != nil {
		return err
	}

	var display *ui.Printer
	if headless {
		display = ui.NewPrinter(os.Stderr)
	} else {
		display = ui.NewPrinter(os.Stdout)
	}
	display.SetRunCode(cfg.RunCodeOn() && !isSub)

	if headless && cfg.MaxRounds == 0 {
		cfg.MaxRounds = 200
	}
	cfg.DefaultCacheTTL(headless)
	var manager *mcp.Manager
	var extra []*tools.Function
	if len(cfg.MCP) > 0 && !cfg.NoTools {
		manager = mcp.NewManager(cfg.MCP)
		defer manager.Close()
		extra = tools.MCPFuncs(manager)
	}
	a, runner := buildAgent(cfg, o, cwd, newProvider(cfg, key), display, headless, isSub, extra...)
	roots := agent.ProjectRoots(cwd)

	resume, cancelled, err := resumePath(o, cfg, cwd, headless)
	if err != nil || cancelled {
		return err
	}
	hooks, skipped, err := loadHooks(roots, cfg.HookFiles, headless, isSub, display)
	if err != nil {
		return err
	}
	if skipped && runner != nil {
		runner.Access.HookFiles = userHookFiles(runner.Access.HookFiles)
	}
	if err := openSession(a, o, cfg, cwd, resume, headless, parent); err != nil {
		return err
	}
	defer a.Session().Close()
	defer func() { agent.RemoveScratchIfEmpty(a.Session().ID) }()
	defer a.Jobs().KillAll()
	defer a.Subagents().KillAll()
	if cfg.LSPOn() {
		defer a.LSPManager().Close()
	}
	skills, sys := agent.LoadPrompt(cwd, cfg, agent.ScratchDir(a.Session().ID))
	a.SetSystem(sys)
	hooks.Attach(a)
	if !hooks.Empty() {
		var stop agent.StopHook
		if !isSub {
			stop = hooks.Stop
		}
		a.SetHooks(hooks.PreToolUse, hooks.PostToolUse, stop)
	}
	if isSub {
		hooks.SkipPrompt = true
	}

	if headless {
		warnNoSandbox(display, a.Mode())
		prompt, err := headlessPrompt(o.query, stdinPiped)
		if err != nil {
			return err
		}
		scan := prompt
		if cfg.NoTools {
			scan = o.query
		}
		input := o.query
		if input == "" {
			input = prompt
		}
		if isSub {
			skills = nil
			if parent.refsNote != "" {
				prompt += "\n\n" + parent.refsNote
			}
		}
		return runHeadless(a, display, hooks, skills, prompt, scan, input, o.json)
	}
	r := &repl{agent: a, display: display, skills: skills, commands: agent.LoadCommands(roots), hooks: hooks, runner: runner, opts: o, mcp: manager, prices: defaultPrices()}
	return r.run()
}

func checkJSON(o options, headless bool) error {
	switch {
	case o.json && !headless:
		return errors.New("-json works only with -q or piped stdin")
	case o.noTools && !headless:
		return errors.New("-no-tools works only with -q or piped stdin")
	case o.noTools && (o.cont || o.pickSession || o.resumeID != "" || o.sessionID != ""):
		return errors.New("-no-tools starts a new session; it can't continue one (-c, -r, -session-id)")
	}
	return nil
}

func resumePath(o options, cfg config.Config, cwd string, headless bool) (string, bool, error) {
	if o.sessionID != "" && !session.ValidID(o.sessionID) {
		return "", false, fmt.Errorf("invalid session id %q", o.sessionID)
	}
	switch {
	case o.sessionID != "":
		if _, err := os.Stat(session.PathFor(cwd, o.sessionID)); err == nil {
			return session.PathFor(cwd, o.sessionID), false, nil
		}
	case o.cont:
		path, err := session.Latest(cwd, !headless)
		return path, false, err
	case o.pickSession && o.resumeID != "":
		path, err := sessionPath(cwd, o.resumeID)
		return path, false, err
	case o.pickSession:
		if headless {
			return "", false, errors.New("-r needs a terminal")
		}
		var ed *ui.Editor
		if isBuiltin(cfg.SessionPicker, cfg.Picker) {
			e, done, err := ttyEditor(os.Stdin, os.Stdout)
			if err != nil {
				return "", false, err
			}
			defer done()
			ed = e
		}
		path, err := pickSession(runPlain, ed, cfg, cwd, "")
		if err != nil || path == "" {
			return "", true, err
		}
		return path, false, nil
	}
	return "", false, nil
}

func openSession(a *agent.Agent, o options, cfg config.Config, cwd, resume string, headless bool, parent parentEnv) error {
	if resume != "" {
		s, ld, err := session.Open(resume)
		if err != nil {
			return err
		}
		if o.json {
			if err := s.Tee(os.Stdout); err != nil {
				s.Close()
				return err
			}
		}
		a.Load(s, ld)
		return nil
	}
	kind := session.Interactive
	if headless {
		kind = session.Headless
	}
	opts := session.CreateOptions{Cwd: cwd, ID: o.sessionID, Model: cfg.Model, Kind: kind, Subagent: parent.sub}
	if parent.sub && session.ValidID(parent.session) {
		opts.ParentSession = parent.session
	}
	if o.json {
		opts.Tee = os.Stdout
	}
	s, err := session.Create(opts)
	if err != nil {
		return err
	}
	a.Reset(s)
	return nil
}

type parentEnv struct {
	sub      bool
	session  string
	refsNote string
	mcp      map[string]config.MCPServer
	hasMCP   bool
	access   config.Access
}

func readParentEnv() (parentEnv, error) {
	p := parentEnv{sub: os.Getenv(agent.SubagentEnv) != "", session: os.Getenv(agent.ParentSessionEnv)}
	_ = os.Unsetenv(agent.SubagentEnv)
	_ = os.Unsetenv(agent.ParentSessionEnv)
	refsNote := os.Getenv(agent.SubagentRefsEnv)
	_ = os.Unsetenv(agent.SubagentRefsEnv)
	if !p.sub {
		_ = os.Unsetenv(config.MCPEnv)
		_ = os.Unsetenv(config.AccessEnv)
		return p, nil
	}
	p.refsNote = refsNote
	var err error
	if p.mcp, p.hasMCP, err = config.MCPFromEnv(); err != nil {
		_ = os.Unsetenv(config.AccessEnv)
		return p, err
	}
	access, ok, err := config.AccessFromEnv()
	if err != nil {
		return p, err
	}
	if !ok {
		return p, fmt.Errorf("%s is set but %s is missing: started by an older qit or not by qit; restart qit", agent.SubagentEnv, config.AccessEnv)
	}
	p.access = access
	return p, nil
}

func resolveConfig(o options) (config.Config, parentEnv, error) {
	parent, err := readParentEnv()
	if err != nil {
		return config.Config{}, parent, err
	}
	cfg, err := config.Resolve(config.Options{Path: o.configPath, Profile: o.profile, Provider: o.provider, Model: o.model, Effort: o.effort, SystemPromptFile: o.systemPromptFile, NoTools: o.noTools, Subagent: parent.sub})
	if err != nil {
		return cfg, parent, err
	}
	if parent.sub {
		if parent.hasMCP {
			cfg.MCP = parent.mcp
		}
		cfg.ApplyAccess(parent.access)
	}
	if o.noHooks {
		cfg.HookFiles = nil
	}
	return cfg, parent, nil
}

const changedHooksError = "project hooks in %s are not trusted for this session (changed or added since it started, or the trust could not be saved); restart qit to review them"

func loadHooks(roots, configured []string, headless, isSub bool, display *ui.Printer) (*agent.Hooks, bool, error) {
	parsed, err := agent.ParseHookFiles(agent.ExpandPaths(roots, configured))
	if err != nil {
		return nil, false, err
	}
	files, skipped, err := agent.SelectHookFiles(roots[0], parsed, !headless, agent.TrustPrompt(os.Stdin, os.Stdout))
	if err != nil {
		display.Info(err.Error())
	}
	switch {
	case skipped && isSub:
		return nil, true, fmt.Errorf(changedHooksError, roots[0])
	case skipped && headless:
		display.Info("skipping untrusted or changed project hooks in " + roots[0] + " (start qit interactively there to review them)")
	}
	h := agent.NewHooks(roots[0], files)
	h.Info = display.Info
	h.Headless = headless
	return h, skipped, nil
}

func userHookFiles(files []string) []string {
	user, _ := agent.SplitHookFiles(files)
	return user
}

func submitPrompt(ctx context.Context, a *agent.Agent, display notifier, hooks *agent.Hooks, skills []agent.Skill, prompt, scan, input string, images ...string) ([]llm.Block, error) {
	blocked, reason, extra := hooks.UserPromptSubmit(ctx, prompt)
	if blocked {
		return nil, fmt.Errorf("prompt blocked by hook: %s", reason)
	}
	expanded, err := skillBlocks(input, skills)
	if err != nil {
		return nil, err
	}
	sessionPath := ""
	if s := a.Session(); s != nil {
		sessionPath = s.Path
	}
	blocks := append(userBlocks(a.Cwd(), sessionPath, display, prompt, scan, images), expanded...)
	if extra != "" {
		blocks = append(blocks, llm.Block{Type: llm.BlockText, Text: llm.HookContext(extra)})
	}
	return blocks, nil
}

func startMode(o options, cfg config.Config) config.Mode {
	switch {
	case cfg.NoTools:
		return config.ModeYolo
	case o.readOnly:
		return config.ModeReadOnly
	case o.project:
		return config.ModeProject
	case o.yolo:
		return config.ModeYolo
	}
	return cfg.StartMode()
}

func buildAgent(cfg config.Config, o options, cwd string, p llm.Provider, display agent.Display, headless, isSub bool, extra ...*tools.Function) (*agent.Agent, *agent.SubagentRunner) {
	opts := agent.Options{Config: cfg, Cwd: cwd, Provider: p, UI: display, Headless: headless, Mode: startMode(o, cfg), ReportActivity: isSub && o.json}
	if cfg.NoTools {
		return agent.New(opts), nil
	}
	funcs := []*tools.Function{tools.Read(), tools.Write(), tools.Edit(), tools.Bash(), tools.JobsFunc(), tools.Workflow()}
	if cfg.JevOn() {
		funcs = append(funcs, tools.Jev())
	}
	if cfg.LSPOn() {
		funcs = append(funcs, tools.LSP())
	}
	var runner *agent.SubagentRunner
	if !isSub {
		access := config.Access{ProjectWritable: cfg.ProjectWritable, ReadOnlyAllow: cfg.ReadOnlyAllow, HookFiles: agent.ExpandPaths(agent.ProjectRoots(cwd), cfg.HookFiles)}
		runner = &agent.SubagentRunner{ConfigPath: o.configPath, Profile: cfg.Profile, Provider: cfg.Provider, SystemPromptFile: o.systemPromptFile, Cwd: cwd, MCP: cfg.MCP, Access: access}
		opts.Subagent = runner.Run
		opts.BackgroundSubagent = runner.Background
		funcs = append(funcs, tools.Subagent(cfg.SubagentChoices()), tools.SubagentStatus(), tools.SubagentCancel())
	}
	funcs = append(funcs, extra...)
	opts.Tool = tools.Run(funcs...)
	a := agent.New(opts)
	if runner != nil {
		runner.Mode = a.Mode
		runner.SessionID = func() string {
			if s := a.Session(); s != nil {
				return s.ID
			}
			return ""
		}
		env := &tools.Env{Cwd: cwd}
		runner.Label = func(call llm.Block) string { return opts.Tool.Label(env, call) }
	}
	return a, runner
}

func newProvider(cfg config.Config, key string) llm.Provider {
	switch cfg.API {
	case "anthropic":
		return llm.NewAnthropic(cfg.BaseURL, key)
	case "gemini":
		return llm.NewGemini(cfg.BaseURL, key, cfg.SessionHeaders())
	case "responses":
		return llm.NewResponses(cfg.BaseURL, key)
	}
	hdrs := cfg.SessionHeaders()
	return llm.NewOpenAIOptions(cfg.BaseURL, key, cfg.CacheControl, hdrs)
}

func absPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	abs, err := filepath.Abs(config.ExpandHome(p))
	if err != nil {
		return "", fmt.Errorf("-system-prompt-file: %w", err)
	}
	return abs, nil
}
