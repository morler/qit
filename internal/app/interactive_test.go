package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/agent"
	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/ui"
	"golang.org/x/sys/unix"
)

func script(reply llmtest.Reply) *llmtest.Provider {
	return &llmtest.Provider{Reply: reply, Usage: llm.Usage{Input: 100, Output: 10}, Echo: true}
}

func bashCall(id, command string) llm.Message {
	return llmtest.Call(id, "bash", map[string]string{"command": command})
}

type capture struct {
	t    *testing.T
	path string
}

func capturePrinter(t *testing.T) (*ui.Printer, capture) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return ui.NewPrinter(f), capture{t, f.Name()}
}

func (c capture) String() string {
	data, err := os.ReadFile(c.path)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(data)
}

func testRepl(t *testing.T, cfg config.Config, p llm.Provider) (*repl, capture) {
	t.Setenv("QI_SESSION_DIR", t.TempDir())
	display, out := capturePrinter(t)
	if cfg.CompactAt == (config.Threshold{}) {
		cfg.CompactAt = config.Threshold{Tokens: 1 << 30}
	}
	if cfg.Picker == "" {
		cfg.Picker = "cat"
	}
	a, _ := buildAgent(cfg, options{}, t.TempDir(), p, display, false, true)
	r := &repl{agent: a, display: display, hooks: &agent.Hooks{}}
	r.hooks.Attach(a)
	if err := r.newSession(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.closeResources() })
	r.editor = ui.NewEditor(&ui.Terminal{Keys: make(chan ui.Key, 64)}, display, filepath.Join(t.TempDir(), "history"))
	return r, out
}

func testSubagentRepl(t *testing.T, cfg config.Config, p llm.Provider) (*repl, capture) {
	t.Setenv("QI_SESSION_DIR", t.TempDir())
	display, out := capturePrinter(t)
	if cfg.CompactAt == (config.Threshold{}) {
		cfg.CompactAt = config.Threshold{Tokens: 1 << 30}
	}
	if cfg.Picker == "" {
		cfg.Picker = "cat"
	}
	a, runner := buildAgent(cfg, options{}, t.TempDir(), p, display, false, false)
	r := &repl{agent: a, display: display, hooks: &agent.Hooks{}, runner: runner}
	r.hooks.Attach(a)
	if err := r.newSession(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.closeResources() })
	r.editor = ui.NewEditor(&ui.Terminal{Keys: make(chan ui.Key, 64)}, display, filepath.Join(t.TempDir(), "history"))
	return r, out
}

func writeSkill(t *testing.T, dir, name, body string) agent.Skill {
	path := filepath.Join(dir, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: d\n---\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	return agent.Skill{Name: name, Path: path}
}

func TestHandleInput(t *testing.T) {
	r, out := testRepl(t, config.Config{Model: "m"}, nopProvider{})
	dir := t.TempDir()
	r.skills = []agent.Skill{
		writeSkill(t, dir, "review", "Review $ARGUMENTS carefully"),
		writeSkill(t, dir, "help", "Help skill"),
	}
	cmdPath := filepath.Join(dir, "deploy.md")
	if err := os.WriteFile(cmdPath, []byte("deploy $1 to $2"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.commands = []agent.Command{{Name: "deploy", Path: cmdPath}, {Name: "review", Path: cmdPath}}
	cases := []struct {
		line, text string
		quit       bool
		printed    string
	}{
		{"hello", "hello", false, ""},
		{"//etc/hosts is odd", "/etc/hosts is odd", false, ""},
		{"/usr/bin/env", "/usr/bin/env", false, ""},
		{"/exit", "", true, ""},
		{"/quit", "", true, ""},
		{"//quit", "/quit", false, ""},
		{"/help", "", false, "/compact [focus]"},
		{"/keys", "", false, "shift+tab"},
		{"/nope", "", false, "unknown command /nope (try /help)"},
		{"/effort low", "", false, "effort: low"},
		{"/effort minimal", "", false, "effort: minimal"},
		{"/effort default", "", false, "effort: default"},
		{"/effort bogus", "", false, `unknown effort "bogus"`},
		{"/skills", "", false, "/deploy (command)"},
		{"/copy", "", false, "no answer to copy"},
		{"/copy x", "", false, "usage: /copy [answer|code|id]"},
		{"/compact", "", false, "nothing to compact"},
		{"/mcp", "", false, "no MCP servers configured"},
		{"/context", "", false, "compacts at"},
		{"/profile", "", false, "model: m"},
		{"/deploy web prod", "deploy web to prod", false, ""},
	}
	for _, c := range cases {
		before := len(out.String())
		text, quit := r.handleInput(c.line)
		printed := out.String()[before:]
		if text != c.text || quit != c.quit || !strings.Contains(printed, c.printed) {
			t.Errorf("%q: text %q quit %v printed %q", c.line, text, quit, printed)
		}
	}
	line := "/review\tthe diff"
	text, _ := r.handleInput(line)
	blocks, err := submitPrompt(context.Background(), r.agent, r.display, r.hooks, r.skills, text, text, line)
	if err != nil || len(blocks) != 2 || blocks[0].Text != line || !strings.Contains(blocks[1].Text, "Review the diff carefully") {
		t.Errorf("skill expansion: %+v, %v", blocks, err)
	}
	if got := r.agent.Model(); got != "m" {
		t.Errorf("model changed: %q", got)
	}
}

func TestHandleInputClearStartsNewSession(t *testing.T) {
	r, out := testRepl(t, config.Config{Model: "m"}, nopProvider{})
	old := r.agent.Session().ID
	r.handleInput("/clear")
	if id := r.agent.Session().ID; id == old || r.hooks.Session().ID != id || !strings.Contains(out.String(), "new session "+id) {
		t.Errorf("clear: old %s new %s hooks %s", old, id, r.hooks.Session().ID)
	}
}

func TestTurnRunsToolsAndPrintsStats(t *testing.T) {
	p := script(func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return runCall("c1", `return (await bash("echo hi")).output`), nil
		}
		return llmtest.Text("all done"), nil
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	draft := r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "kept draft")
	if draft != "kept draft" || r.lastCancelled {
		t.Errorf("draft %q cancelled %v", draft, r.lastCancelled)
	}
	got := out.String()
	if !strings.Contains(got, "✓ bash echo hi") || !strings.Contains(got, "\n110 · cooked for ") {
		t.Errorf("output:\n%s", got)
	}
	results := p.Request(1).Messages
	if last := results[len(results)-1]; last.Blocks[0].Type != llm.BlockToolResult || !strings.Contains(last.Blocks[0].Text, "hi") {
		t.Errorf("tool result not sent: %+v", last)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTurnQueuesTypedMessages(t *testing.T) {
	var r *repl
	var out capture
	p := script(func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			for _, c := range "also this" {
				r.editor.T.Keys <- ui.Key{Kind: ui.KeyRune, Rune: c}
			}
			r.editor.T.Keys <- ui.Key{Kind: ui.KeyEnter}
			waitFor(t, func() bool { return strings.Contains(out.String(), "queued: also this") })
			return runCall("c1", `await bash("true")`), nil
		}
		return llmtest.Text("ok"), nil
	})
	r, out = testRepl(t, config.Config{Model: "m"}, p)
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	msgs := p.Request(1).Messages
	last := msgs[len(msgs)-1]
	var texts []string
	for _, b := range last.Blocks {
		if b.Type == llm.BlockText {
			texts = append(texts, b.Text)
		}
	}
	if strings.Join(texts, "|") != "The user sent this while you were working:|also this" {
		t.Errorf("queued message not sent with the tool results: %q", texts)
	}
	if !strings.Contains(out.String(), "queued: also this") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestTurnCancel(t *testing.T) {
	started := make(chan struct{})
	p := script(func(ctx context.Context, n int, _ llm.Request) (llm.Message, error) {
		close(started)
		<-ctx.Done()
		return llm.Message{}, ctx.Err()
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	if r.cancelTurn() {
		t.Error("cancelTurn reported a turn before one started")
	}
	go func() {
		<-started
		if !r.cancelTurn() {
			t.Error("cancelTurn found no running turn")
		}
	}()
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if !r.lastCancelled || !strings.Contains(out.String(), "interrupted") {
		t.Errorf("cancelled %v output:\n%s", r.lastCancelled, out.String())
	}
	if n := len(r.agent.Messages()); n != 2 {
		t.Errorf("cancelled first request left %d messages, want the prompt and the interrupt note", n)
	}
	if r.cancelTurn() {
		t.Error("cancelTurn still finds the finished turn")
	}
}

func TestTurnReportsPrepareAndProviderErrors(t *testing.T) {
	p := script(func(context.Context, int, llm.Request) (llm.Message, error) {
		return llm.Message{}, &llm.APIError{Status: 400, Body: "bad request"}
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	r.turn(func(context.Context) ([]llm.Block, error) { return nil, errors.New("prompt blocked by hook: no") }, "")
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	got := out.String()
	if !strings.Contains(got, "prompt blocked by hook: no") || !strings.Contains(got, "api error 400: bad request") || r.lastCancelled {
		t.Errorf("output:\n%s", got)
	}
}

func TestTurnProgramStatus(t *testing.T) {
	started := make(chan struct{})
	p := script(func(ctx context.Context, n int, _ llm.Request) (llm.Message, error) {
		switch n {
		case 0:
			return llmtest.Text("answer"), nil
		case 1:
			return llm.Message{}, &llm.APIError{Status: 400, Body: "provider rejected request"}
		default:
			close(started)
			<-ctx.Done()
			return llm.Message{}, ctx.Err()
		}
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	r.display.TTY = true
	r.display.EnableProgramStatus()
	goTurn(r)
	goTurn(r)
	go func() {
		<-started
		r.cancelTurn()
	}()
	goTurn(r)
	r.display.ReportProgramStatus(ui.ProgramClear)
	parts := strings.Split(out.String(), "\x1b]7501;state=")
	var states []string
	for _, part := range parts[1:] {
		state, _, ok := strings.Cut(part, "\x1b\\")
		if !ok {
			t.Fatalf("unterminated report: %q", part)
		}
		states = append(states, state)
	}
	want := "idle:id=qit:app=qit,working:id=qit:app=qit,done:id=qit:app=qit,working:id=qit:app=qit,error:id=qit:app=qit,working:id=qit:app=qit,idle:id=qit:app=qit,clear:id=qit"
	if got := strings.Join(states, ","); got != want {
		t.Errorf("states %q, want %q", got, want)
	}
}

func TestCancellable(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "m"}, nopProvider{})
	err := r.cancellable(func(ctx context.Context) error {
		if !r.cancelTurn() {
			t.Error("no cancel func while running")
		}
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || r.cancelTurn() {
		t.Errorf("err %v", err)
	}
}

func TestIdleTimer(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "m", CacheTTL: "5m"}, nopProvider{})
	r.armIdle()
	if r.idle != nil {
		t.Error("idle compaction armed for a 5m cache")
	}
	called := make(chan struct{}, 1)
	p := script(func(context.Context, int, llm.Request) (llm.Message, error) {
		called <- struct{}{}
		return llmtest.Text("summary"), nil
	})
	r, _ = testRepl(t, config.Config{Model: "m", CacheTTL: "1h", CompactAt: config.Threshold{Tokens: 1000}, CompactIdleAt: config.Threshold{Tokens: 10}}, p)
	setMessages(r.agent, []llm.Message{llm.UserText("hello"), llmtest.Text("hi")})
	r.agent.SetContextTokens(500)
	r.armIdle()
	if r.idle == nil {
		t.Fatal("idle compaction not armed for a 1h cache")
	}
	gen := r.idleGen
	r.stopIdle()
	r.idleCompact(gen)
	select {
	case <-called:
		t.Error("a stale idle timer compacted")
	default:
	}
	r.idleCompact(r.idleGen)
	select {
	case <-called:
	default:
		t.Error("idle compaction did not run")
	}
	if msgs := r.agent.Messages(); !strings.HasPrefix(msgs[0].Text(), "This session was compacted") {
		t.Errorf("messages after idle compaction: %+v", msgs)
	}
}

func headlessServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, anthropicReply)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func withStdio(t *testing.T, fn func()) string {
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = devNull, wr
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(rd)
		done <- string(data)
	}()
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	fn()
	wr.Close()
	return <-done
}

func headlessConfig(t *testing.T, url string) string {
	home := t.TempDir()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("QI_SESSION_DIR", filepath.Join(home, "sessions"))
	path := filepath.Join(home, "config.json")
	data := fmt.Sprintf(`{"api": "anthropic", "base_url": %q, "api_key": "k", "model": "claude-haiku-5-5", "builtin_skills": false, "instruction_files": ["none.md"], "skill_dirs": ["none"], "hook_files": ["none.json"]}`, url)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHeadlessPrintsAnswer(t *testing.T) {
	srv := headlessServer(t)
	path := headlessConfig(t, srv.URL)
	var err error
	stdout := withStdio(t, func() { err = run(options{query: "say ok", configPath: path}) })
	if err != nil || stdout != "ok\n" {
		t.Errorf("stdout %q err %v", stdout, err)
	}
	if _, err := headlessPrompt("", false); err == nil {
		t.Error("empty prompt accepted")
	}
}

func TestHeadlessOpenAICompatibleProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/gateway/v1/chat/completions" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("X-Tenant"); got != "team-a" {
			t.Errorf("X-Tenant = %q, want team-a", got)
		}
		if got := r.Header.Get("X-Opencode-Session"); got == "" || got == config.SessionIDPlaceholder {
			t.Errorf("X-Opencode-Session was not expanded: %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, openAIReply)
	}))
	t.Cleanup(srv.Close)
	t.Chdir(t.TempDir())
	t.Setenv("QI_SESSION_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.json")
	data := fmt.Sprintf(`{
  "provider": "gateway",
  "model": "local-model",
  "providers": {
    "gateway": {
      "api": "openai",
      "base_url": %q,
      "headers": {"X-Tenant": "team-a", "X-Opencode-Session": "{session_id}"}
    }
  }
}`, srv.URL+"/gateway/v1/")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	stdout := withStdio(t, func() { err = run(options{query: "say ok", configPath: path, noTools: true}) })
	if err != nil || stdout != "ok\n" {
		t.Errorf("stdout %q err %v", stdout, err)
	}
}

func TestQueuedPromptHookDoesNotBlockKeys(t *testing.T) {
	cancelled := make(chan time.Duration, 1)
	var r *repl
	p := script(func(ctx context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n > 0 {
			return llmtest.Text("ok"), nil
		}
		start := time.Now()
		for _, k := range []ui.Key{{Kind: ui.KeyRune, Rune: 'x'}, {Kind: ui.KeyEnter}, {Kind: ui.KeyEsc}} {
			r.editor.T.Keys <- k
		}
		select {
		case <-ctx.Done():
			cancelled <- time.Since(start)
		case <-time.After(3 * time.Second):
			cancelled <- time.Hour
		}
		return llm.Message{}, ctx.Err()
	})
	r, _ = testRepl(t, config.Config{Model: "m"}, p)
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"sleep 1"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := agent.ParseHookFiles([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	r.hooks = agent.NewHooks(dir, parsed)
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if d := <-cancelled; d > 700*time.Millisecond {
		t.Errorf("esc waited %v for the UserPromptSubmit hook of a queued message", d)
	}
	if !r.lastCancelled {
		t.Error("turn not cancelled")
	}
}

func TestHeadlessJSONStreamsSessionEntries(t *testing.T) {
	srv := headlessServer(t)
	path := headlessConfig(t, srv.URL)
	var err error
	stdout := withStdio(t, func() { err = run(options{query: "say ok", configPath: path, json: true}) })
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(os.Getenv("QI_SESSION_DIR"), "*", "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("session files %v", files)
	}
	data, _ := os.ReadFile(files[0])
	if stdout != string(data) {
		t.Errorf("stdout differs from the session file:\nstdout %s\nfile   %s", stdout, data)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], `{"type":"meta"`) || !strings.Contains(lines[2], `"role":"assistant"`) || strings.Contains(stdout, "\nok\n") {
		t.Errorf("stream:\n%s", stdout)
	}
}

func TestBannerLine(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "claude-opus-5-5", ContextWindow: 200000}, nopProvider{})
	r.opts.version = "dev-x"
	id := r.agent.Session().ID
	got := r.bannerLine()
	if !strings.HasPrefix(got, "qit dev · claude-opus-5-5 · default · yolo · ") || !strings.HasSuffix(got, "/200k ("+strings.Split(strings.Split(got, "(")[1], ")")[0]+")") || strings.Contains(got, id) || strings.Contains(got, "context") || strings.Contains(got, "~") {
		t.Errorf("banner %q", got)
	}
	r2, _ := testRepl(t, config.Config{Model: "unknown-model"}, nopProvider{})
	if got := r2.bannerLine(); strings.Contains(got, "/") {
		t.Errorf("banner with an unknown window %q", got)
	}
}

func TestStatusShowsSessionAndSettings(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "claude-opus-5-5", Provider: "anthropic", Profile: "opus", ReasoningEffort: "high", ContextWindow: 200000}, nopProvider{})
	r.opts.version = "1.0.0"
	got := r.status()
	s := r.agent.Session()
	for _, want := range []string{"version  1.0.0", "model    claude-opus-5-5 (anthropic)", "effort   high", "profile  opus", "mode     yolo", "/200k (", "session  " + s.ID, "file     " + config.ShortHome(s.Path)} {
		if !strings.Contains(got, want) {
			t.Errorf("status missing %q:\n%s", want, got)
		}
	}
}

func TestHeadlessJSONResumeStreamsMetaAndNewTail(t *testing.T) {
	srv := headlessServer(t)
	path := headlessConfig(t, srv.URL)
	if err := run(options{query: "first", configPath: path, sessionID: "S1"}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(os.Getenv("QI_SESSION_DIR"), "*", "S1.jsonl"))
	if len(files) != 1 {
		t.Fatalf("session files %v", files)
	}
	for _, o := range []options{{sessionID: "S1"}, {cont: true}, {pickSession: true, resumeID: "S1"}} {
		before, _ := os.ReadFile(files[0])
		o.query, o.configPath, o.json = "again", path, true
		var err error
		stdout := withStdio(t, func() { err = run(o) })
		after, _ := os.ReadFile(files[0])
		meta, _, _ := strings.Cut(string(before), "\n")
		if err != nil || stdout != meta+"\n"+string(after[len(before):]) || strings.Count(stdout, "\n") != 3 {
			t.Errorf("%+v: err %v\nstdout %s", o, err, stdout)
		}
	}
}

func TestJSONNeedsHeadless(t *testing.T) {
	if err := checkJSON(options{json: true}, false); err == nil || !strings.Contains(err.Error(), "-json works only with -q") {
		t.Errorf("interactive -json: %v", err)
	}
	if err := checkJSON(options{noTools: true}, false); err == nil || !strings.Contains(err.Error(), "-no-tools works only with -q") {
		t.Errorf("interactive -no-tools: %v", err)
	}
	for _, o := range []options{{cont: true}, {pickSession: true}, {resumeID: "x"}, {sessionID: "x"}} {
		o.noTools = true
		if err := checkJSON(o, true); err == nil || !strings.Contains(err.Error(), "can't continue") {
			t.Errorf("-no-tools resuming %+v: %v", o, err)
		}
	}
	if checkJSON(options{json: true, query: "x"}, true) != nil || checkJSON(options{}, false) != nil || checkJSON(options{noTools: true}, true) != nil {
		t.Error("valid combinations rejected")
	}
}

func TestTurnStatsShowRunningJobs(t *testing.T) {
	p := script(func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return runCall("c1", `await bash("sleep 30", {background: true})`), nil
		}
		return llmtest.Text("started"), nil
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if got := out.String(); !strings.Contains(got, " · 1 bg job\n") {
		t.Errorf("output:\n%s", got)
	}
	r.agent.Jobs().KillAll()
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "again"}}, nil
	}, "")
	if got := out.String(); strings.Count(got, "bg job") != 1 {
		t.Errorf("killed job still counted:\n%s", got)
	}
}

func TestFinishedJobStartsTurn(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	cmd, _ := json.Marshal(fmt.Sprintf("while [ ! -e %q ]; do sleep 0.01; done; exit 5", gate))
	p := script(func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return runCall("c1", `await bash(`+string(cmd)+`, {background: true, timeout: 30})`), nil
		}
		return llmtest.Text("ok"), nil
	})
	r, _ := testRepl(t, config.Config{Model: "m"}, p)
	t.Cleanup(r.agent.Jobs().KillAll)
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 2 {
		t.Fatalf("a wake without an exited job started a turn: %q after %d requests", got, len(p.Requests()))
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for !r.agent.Jobs().Exited() {
		select {
		case <-r.agent.Jobs().Changed():
		case <-timeout:
			t.Fatal("the job never finished")
		}
	}
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 3 {
		t.Fatalf("draft %q after %d requests", got, len(p.Requests()))
	}
	msgs := p.Request(2).Messages
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleUser || !strings.Contains(last.Text(), `<background-job id="1" status="exit 5"`) {
		t.Fatalf("the turn did not carry the notice: %+v", last)
	}
}

func TestAutomaticTurnsAreCapped(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	cmd, _ := json.Marshal(fmt.Sprintf("while [ ! -e %q ]; do sleep 0.01; done; exit 6", gate))
	p := script(func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return runCall("c1", `await bash(`+string(cmd)+`, {background: true, timeout: 30})`), nil
		}
		return llmtest.Text("ok"), nil
	})
	r, out := testRepl(t, config.Config{Model: "m"}, p)
	t.Cleanup(r.agent.Jobs().KillAll)
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for !r.agent.Jobs().Exited() {
		select {
		case <-r.agent.Jobs().Changed():
		case <-timeout:
			t.Fatal("the job never finished")
		}
	}
	r.autoTurns = maxAutoTurns
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 2 || r.agent.Jobs().Exited() {
		t.Fatalf("a capped wake started a turn or kept waking: %d requests, exited %v", len(p.Requests()), r.agent.Jobs().Exited())
	}
	if !strings.Contains(out.String(), "their notices wait for your next message") {
		t.Errorf("output:\n%s", out.String())
	}
}

func gatedSubagentChild(t *testing.T) (gate, path string) {
	t.Helper()
	dir := t.TempDir()
	gate = filepath.Join(dir, "gate")
	path = filepath.Join(dir, "qit")
	body := "while [ ! -e \"" + gate + "\" ]; do sleep 0.01; done\n" +
		"echo '{\"type\":\"meta\",\"kind\":\"headless\",\"id\":\"child-1\"}'\n" +
		"echo '{\"type\":\"message\",\"message\":{\"role\":\"assistant\",\"blocks\":[{\"type\":\"text\",\"text\":\"the private report body\"}]}}'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return gate, path
}

func TestFinishedBackgroundSubagentStartsTurn(t *testing.T) {
	gate, path := gatedSubagentChild(t)
	p := script(llmtest.Script(
		runCall("c1", `return (await subagent("work", {background: true})).id`),
		llmtest.Text("started"),
	))
	r, _ := testSubagentRepl(t, config.Config{Model: "m"}, p)
	r.runner.Exe, r.runner.ExeArgs = "/bin/sh", []string{path}
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 2 {
		t.Fatalf("a wake without a finished task started a turn: %q after %d requests", got, len(p.Requests()))
	}
	if r.agent.Subagents().Exited() {
		t.Fatal("a running task woke the session")
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for !r.agent.Subagents().Exited() {
		select {
		case <-r.agent.Subagents().Changed():
		case <-timeout:
			t.Fatal("the task never finished")
		}
	}
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 3 {
		t.Fatalf("draft %q after %d requests", got, len(p.Requests()))
	}
	msgs := p.Request(2).Messages
	last := msgs[len(msgs)-1]
	text := last.Text()
	if last.Role != llm.RoleUser || !strings.Contains(text, `<background-subagent id="1" status="completed">`) {
		t.Fatalf("the turn did not carry the notice: %+v", last)
	}
	if strings.Contains(text, "the private report body") {
		t.Fatalf("the notice leaked the report: %q", text)
	}
}

func subagentFIFO(t *testing.T, path string) *os.File {
	t.Helper()
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func subagentPID(t *testing.T, started *os.File) int {
	t.Helper()
	if err := started.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(started).ReadString('\n')
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid child PID %q: %v", line, err)
	}
	return pid
}

func TestSoftWaitSubagentReportAndQuit(t *testing.T) {
	const report = "final child report"
	path := filepath.Join(t.TempDir(), "child")
	started := subagentFIFO(t, path+".started")
	gate := subagentFIFO(t, path+".gate")
	body := `printf '%s\n' "$$" > "$0.started"
read -r _ < "$0.gate" || exit 1
printf '%s\n' '{"type":"message","message":{"role":"assistant","blocks":[{"type":"text","text":"` + report + `"}]}}'
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p := scripted(
		runCall("delegate", `const pending = await subagent("slow", {wait: 1});
if (typeof pending.id !== "number" || !["queued", "running"].includes(pending.status) || pending.report !== undefined) throw new Error(JSON.stringify(pending));
return "parent kept working"`),
		llmtest.Text("first turn done"),
		runCall("retrieve", `const finished = await subagent_status(pending.id);
if (finished.status !== "completed") throw new Error(JSON.stringify(finished));
return finished.report`),
		llmtest.Text("report received"),
		runCall("leave", `return (await subagent("still running on exit", {background: true})).id`),
		llmtest.Text("leaving"),
	)
	r, _ := testSubagentRepl(t, config.Config{Model: "m"}, p)
	r.runner.Exe, r.runner.ExeArgs = "/bin/sh", []string{path}
	goTurn(r)
	if got := lastResult(t, p.Request(1)); got.IsError || !strings.HasPrefix(got.Text, "parent kept working") || r.agent.Subagents().HasNotices() {
		t.Fatalf("parent did not finish its turn before the child: %+v", got)
	}
	pid := subagentPID(t, started)
	if _, err := fmt.Fprintln(gate, "finish"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for !r.agent.Subagents().Exited() {
		select {
		case <-r.agent.Subagents().Changed():
		case <-deadline:
			t.Fatal("no completion notification")
		}
	}
	r.wakeTurn()
	if n := len(p.Requests()); n != 4 {
		t.Fatalf("completion did not start a turn with a status query: %d requests", n)
	}
	msgs := p.Request(2).Messages
	if text := msgs[len(msgs)-1].Text(); !strings.Contains(text, `<background-subagent id="1" status="completed">`) || strings.Contains(text, report) {
		t.Fatalf("unexpected completion notice: %q", text)
	}
	if got := lastResult(t, p.Request(3)); got.IsError || !strings.HasPrefix(got.Text, report) {
		t.Fatalf("final report was not queryable: %+v", got)
	}
	goTurn(r)
	livePID := subagentPID(t, started)
	if err := syscall.Kill(-livePID, 0); err != nil {
		t.Fatalf("child should still be running before quit: %v", err)
	}
	r.quit()
	for _, child := range []int{pid, livePID} {
		if err := syscall.Kill(-child, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("child process group %d was not reaped: %v", child, err)
		}
	}
}

func TestAutomaticTurnsAreCappedForSubagents(t *testing.T) {
	gate, path := gatedSubagentChild(t)
	p := script(llmtest.Script(
		runCall("c1", `return (await subagent("work", {background: true})).id`),
		llmtest.Text("started"),
	))
	r, out := testSubagentRepl(t, config.Config{Model: "m"}, p)
	r.runner.Exe, r.runner.ExeArgs = "/bin/sh", []string{path}
	r.turn(func(context.Context) ([]llm.Block, error) {
		return []llm.Block{{Type: llm.BlockText, Text: "go"}}, nil
	}, "")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for !r.agent.Subagents().Exited() {
		select {
		case <-r.agent.Subagents().Changed():
		case <-timeout:
			t.Fatal("the task never finished")
		}
	}
	r.autoTurns = maxAutoTurns
	if got := r.wakeTurn(); got != "" || len(p.Requests()) != 2 || r.agent.Subagents().Exited() {
		t.Fatalf("a capped wake started a turn or kept waking: %d requests, exited %v", len(p.Requests()), r.agent.Subagents().Exited())
	}
	if !r.agent.Subagents().HasNotices() {
		t.Fatal("a capped notice should stay for the next message")
	}
	if !strings.Contains(out.String(), "their notices wait for your next message") {
		t.Errorf("output:\n%s", out.String())
	}
}
