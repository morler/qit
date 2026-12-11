package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/tools"
	"golang.org/x/sys/unix"
)

func TestSubagentQuotaResumesAfterCompaction(t *testing.T) {
	t.Parallel()
	s, err := session.Create(session.CreateOptions{Cwd: t.TempDir(), Model: "m", Kind: session.Interactive})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	result := llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "old", Calls: make([]llm.InnerCall, 19)}}}
	for i := range result.Blocks[0].Calls {
		result.Blocks[0].Calls[i] = llm.InnerCall{Tool: "subagent", OK: i%2 == 0}
	}
	if err := s.Message(result, "m", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Compaction("summary", nil, "m", nil); err != nil {
		t.Fatal(err)
	}
	ld, err := session.Load(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Model: "m"}
	tool := tools.Run(tools.Subagent(cfg.SubagentChoices()))
	a := New(Options{Cwd: t.TempDir(), Config: cfg, Tool: tool, Subagent: func(context.Context, tools.SubagentTask, func(string), func(string)) (string, error) {
		return "ok", nil
	}})
	call := func() llm.Block {
		return tool.Execute(context.Background(), a.env, runCall("new", `return (await subagent("x")).report`).ToolUses(), nopDisplay{})[0]
	}
	a.Load(s, ld)
	if b := call(); b.IsError || !strings.HasSuffix(b.Text, "ok") {
		t.Fatalf("last slot not usable: %+v", b)
	}
	if b := call(); !b.IsError || !strings.Contains(b.Text, "session quota exhausted") {
		t.Fatalf("resumed quota not enforced: %+v", b)
	}
	a.Reset(nil)
	if b := call(); b.IsError || b.Text != "ok" {
		t.Fatalf("new session did not reset quota: %+v", b)
	}
}

func entryLines(t *testing.T, entries ...session.Entry) string {
	var b strings.Builder
	for _, e := range entries {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(data, '\n'))
	}
	return b.String()
}

func fakeChild(t *testing.T, stdout, stderr string, code int) string {
	script := filepath.Join(t.TempDir(), "qit")
	body := "case \" $* \" in *\" -json \"*) ;; *) echo 'no -json' >&2; exit 3;; esac\ncat \"$0.out\"\ncat \"$0.err\" >&2\nexit $(cat \"$0.code\")\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	setChild(t, script, stdout, stderr, code)
	return script
}

func setChild(t *testing.T, script, stdout, stderr string, code int) {
	for ext, data := range map[string]string{".out": stdout, ".err": stderr, ".code": strconv.Itoa(code)} {
		if err := os.WriteFile(script+ext, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSubagentReadsJSONEntries(t *testing.T) {
	t.Parallel()
	call := llm.Block{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: json.RawMessage(`{"command":"ls"}`)}
	stream := entryLines(t,
		session.Entry{Type: "meta", Kind: session.Headless},
		session.Entry{Type: "message", Message: &llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: "count files"}}}},
		session.Entry{Type: "message", Message: &llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "Looking."}, call}}},
		session.Entry{Type: "message", Message: &llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c1", Text: "a\nb"}}}},
		session.Entry{Type: "message", Message: &llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: " There are 2 files. "}}}},
	) + "not json\n"
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Cwd: t.TempDir(), Exe: "/bin/sh", ExeArgs: []string{fakeChild(t, stream, "progress noise\n", 0)}}
	r.Label = func(b llm.Block) string { return tools.Bash().Label(nil, b.Input) }
	var progress []string
	answer, err := r.Run(context.Background(), tools.SubagentTask{Prompt: "count files", Model: "m"}, func(s string) { progress = append(progress, s) }, nil)
	if err != nil || answer != "There are 2 files." {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if !reflect.DeepEqual(progress, []string{"bash ls"}) {
		t.Errorf("progress %q", progress)
	}
}

func TestSubagentWorkflowProgress(t *testing.T) {
	t.Parallel()
	activity := func(kind, text string) session.Entry {
		return session.Entry{Type: session.TypeActivity, Activity: &session.Activity{Kind: kind, Text: text}}
	}
	message := func(m llm.Message) session.Entry {
		return session.Entry{Type: session.TypeMessage, Message: &m}
	}
	stream := entryLines(t,
		message(runCall("c1", "work()")),
		activity(tools.ActivityWorkflow, "workflow 0/2 done · inspect files"),
		activity(tools.ActivityTool, "read go.mod"),
		message(llm.UserText("tool result")),
		message(runCall("c2", "verify()")),
		activity(tools.ActivityWorkflow, "workflow 1/2 done · verify"),
		activity(tools.ActivityTool, "bash go test"),
		activity(tools.ActivityWorkflow, ""),
		activity(tools.ActivityTool, "read readme.md"),
		message(llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "Final answer"}}}),
		activity("unknown", "not a message"),
	)
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Label: func(b llm.Block) string { return b.Name }, Cwd: t.TempDir(), Exe: "/bin/sh", ExeArgs: []string{fakeChild(t, stream, "", 0)}}
	var progress []string
	answer, err := r.Run(context.Background(), tools.SubagentTask{Prompt: "test", Model: "m"}, func(s string) { progress = append(progress, s) }, nil)
	if err != nil || answer != "Final answer" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	want := []string{"run", "workflow 0/2 done · inspect files", "workflow 0/2 done · inspect files › read go.mod",
		"workflow 0/2 done · inspect files", "workflow 1/2 done · verify", "workflow 1/2 done · verify › bash go test",
		"workflow cleared", "read readme.md"}
	if !slices.Equal(progress, want) {
		t.Errorf("progress %q, want %q", progress, want)
	}
}

func TestStructuredSubagentRequiresFinalReport(t *testing.T) {
	t.Parallel()
	progress := func(string) {}
	interim := runCall("interim", "work()")
	interim.Blocks = append(interim.Blocks, llm.Block{Type: llm.BlockText, Text: "not a report"})
	output := entryLines(t, session.Entry{Type: session.TypeMessage, Message: &interim})
	child := fakeChild(t, output, "", 0)
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Label: func(b llm.Block) string { return b.Name }, Cwd: t.TempDir(), Exe: "/bin/sh", ExeArgs: []string{child}}
	task := tools.SubagentTask{Prompt: "x", Model: "m"}
	if answer, err := r.Run(context.Background(), task, progress, nil); answer != "" || !errors.Is(err, tools.ErrSubagentNoReport) {
		t.Errorf("structured child without final report: %q %v", answer, err)
	}
	setChild(t, child, entryLines(t, session.Entry{Type: session.TypeMeta}), "", 0)
	if answer, err := r.Run(context.Background(), task, progress, nil); answer != "" || !errors.Is(err, tools.ErrSubagentNoReport) {
		t.Errorf("empty child report: %q %v", answer, err)
	}
	final := llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "report before failing"}}}
	setChild(t, child, entryLines(t, session.Entry{Type: session.TypeMessage, Message: &final}), "qit: private child stderr", 1)
	if answer, err := r.Run(context.Background(), task, progress, nil); answer != "" || err == nil || strings.Contains(err.Error(), "private child stderr") {
		t.Errorf("failed structured child included report or stderr: %q %v", answer, err)
	}
}

func TestSubagentCancelWithGrandchildHoldingStdout(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("perl not installed")
	}
	dir := t.TempDir()
	script, marker := filepath.Join(dir, "qit"), filepath.Join(dir, "grandchild")
	body := "perl -MPOSIX -e 'fork and exit; POSIX::setsid(); open(my $f, \">\", \"$ARGV[0].tmp\") or die; print $f $$; close $f; rename(\"$ARGV[0].tmp\", $ARGV[0]); sleep 30' '" + marker + "' &\necho started >&2\nexec sleep 30\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Label: func(b llm.Block) string { return b.Name }, Cwd: dir, Exe: "/bin/sh", ExeArgs: []string{script}, Grace: 100 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if pid := waitPid(marker); pid > 0 {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		} else {
			t.Error("the grandchild never started")
		}
		cancel()
	}()
	start := time.Now()
	_, err := r.Run(ctx, tools.SubagentTask{Prompt: "x", Model: "m"}, func(string) {}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
	if d := time.Since(start); d > r.Grace+3*time.Second {
		t.Errorf("cancel took %v", d)
	}
}

func TestSubagentHasNoTimeLimit(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"before first output", "after first output"} {
		t.Run(stage, func(t *testing.T) {
			progress := session.Entry{Type: session.TypeActivity, Activity: &session.Activity{Kind: tools.ActivityTool, Text: stage}}
			output := session.Entry{Type: session.TypeActivity, Activity: &session.Activity{Kind: "model_output"}}
			report := llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "answer"}}}
			entries := []session.Entry{progress, output}
			if stage == "after first output" {
				entries[0], entries[1] = entries[1], entries[0]
			}
			entries = append(entries, session.Entry{Type: session.TypeMessage, Message: &report})
			r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Cwd: t.TempDir(), Exe: "/bin/sh", ExeArgs: []string{fakeChild(t, entryLines(t, entries...), "", 0)}}
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				answer, err := r.Run(t.Context(), tools.SubagentTask{}, func(string) { <-time.After(31 * time.Minute) }, nil)
				if elapsed := time.Since(start); elapsed < 31*time.Minute || err != nil || answer != "answer" {
					t.Fatalf("after %s: answer %q, error %v", elapsed, answer, err)
				}
			})
		})
	}
}

func TestSubagentParentCancelReapsChild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "qit")
	if err := unix.Mkfifo(script+".gate", 0o600); err != nil {
		t.Fatal(err)
	}
	body := `printf '{"type":"activity","activity":{"kind":"tool","text":"%s"}}\n' "$$"
exec cat "$0.gate"
`
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Cwd: dir, Exe: "/bin/sh", ExeArgs: []string{script}, Grace: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var pid int
	answer, err := r.Run(ctx, tools.SubagentTask{}, func(s string) {
		pid, _ = strconv.Atoi(s)
		cancel()
	}, nil)
	if answer != "" || !errors.Is(err, context.Canceled) || pid <= 0 {
		t.Fatalf("answer %q, error %v, child PID %d", answer, err, pid)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("child %d was not reaped: %v", pid, err)
	}
}

func waitPid(path string) int {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(string(data)); err == nil {
				return pid
			}
		}
	}
	return 0
}

func TestSubagentEnvCarriesParentSession(t *testing.T) {
	r := &SubagentRunner{SessionID: func() string { return "ABC-1" }}
	env, err := r.Env()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "QI_SUBAGENT=1") || !slices.Contains(env, ParentSessionEnv+"=ABC-1") {
		t.Errorf("env lacks the subagent markers: %q", env[len(env)-3:])
	}
}

func TestBackgroundSubagentKeepsDispatchSettings(t *testing.T) {
	t.Parallel()
	mode, parent := config.ModeReadOnly, "old-session"
	r := &SubagentRunner{
		Exe: "/bin/sh", Profile: "original",
		Mode: func() config.Mode { return mode }, SessionID: func() string { return parent },
		Access: config.Access{ReadOnlyAllow: []string{"original"}},
	}
	worker := r.backgroundRunner()
	r.Profile, mode, parent = "new-profile", config.ModeYolo, "new-session"
	r.Access.ReadOnlyAllow = []string{"different"}
	cmd, err := worker.command(context.Background(), tools.SubagentTask{Prompt: "x", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "-read-only") || !slices.Contains(cmd.Args, "original") || !slices.Contains(cmd.Env, ParentSessionEnv+"=old-session") {
		t.Fatalf("queued background task lost its dispatch settings: %v", cmd.Args)
	}
	if !reflect.DeepEqual(worker.Access.ReadOnlyAllow, []string{"original"}) {
		t.Fatal("queued background task lost its access policy")
	}
}

func subagentAgent(t *testing.T, p *llmtest.Provider, ui Display, run tools.SubagentFunc, headless bool) *Agent {
	o := agentOptions(t, p, ui)
	o.Headless = headless
	o.Subagent = run
	o.BackgroundSubagent = func() tools.SubagentFunc { return run }
	o.Tool = tools.Run(tools.Subagent(o.Config.SubagentChoices()), tools.SubagentStatus(), tools.SubagentCancel())
	return New(o)
}

func TestHeadlessWaitsForBackgroundSubagent(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	report := "the private report body"
	p := &llmtest.Provider{Reply: llmtest.Script(
		runCall("c1", `const t = await subagent("work", {background: true}); return t.status`),
		llmtest.Text("dispatched"),
	)}
	run := func(ctx context.Context, _ tools.SubagentTask, _ func(string), _ func(string)) (string, error) {
		select {
		case <-release:
			return report, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	a := subagentAgent(t, p, onJobWait(func() { close(release) }), run, true)
	t.Cleanup(a.Subagents().KillAll)
	final, stats, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "go"}})
	if err != nil || final != "done" || stats.Requests != 4 {
		t.Fatalf("final %q stats %+v err %v", final, stats, err)
	}
	if got := lastText(lastOf(p.Request(2))); !strings.Contains(got, "<background-subagents>Background subagent task 1 is still running") || !strings.Contains(got, "subagent_status(N)") {
		t.Fatalf("nudge %q", got)
	}
	text := lastText(lastOf(p.Request(3)))
	if !strings.Contains(text, `<background-subagent id="1" status="completed">`) || !strings.Contains(text, "subagent_status(1)") {
		t.Fatalf("notice %q", text)
	}
	if strings.Contains(text, report) {
		t.Fatalf("notice leaked the report: %q", text)
	}
}

func TestSubagentNoticesJoinNextTurn(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	p := &llmtest.Provider{Reply: llmtest.Script(
		runCall("c1", `const a = await subagent("one", {background: true}); const b = await subagent("two", {background: true}); return a.id + ":" + b.id`),
		llmtest.Text("started"),
	)}
	run := func(ctx context.Context, task tools.SubagentTask, _ func(string), _ func(string)) (string, error) {
		select {
		case <-release:
			return "report for " + task.Prompt, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	a := subagentAgent(t, p, nopDisplay{}, run, false)
	t.Cleanup(a.Subagents().KillAll)
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "go"}}); err != nil {
		t.Fatal(err)
	}
	if a.Subagents().Exited() {
		t.Fatal("a running task woke the session")
	}
	close(release)
	timeout := time.After(10 * time.Second)
	for len(a.Subagents().Waiting()) > 0 {
		select {
		case <-a.Subagents().Changed():
		case <-timeout:
			t.Fatal("the tasks never finished")
		}
	}
	if !a.Subagents().Exited() {
		t.Fatal("settled tasks left no notice")
	}
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "next"}}); err != nil {
		t.Fatal(err)
	}
	text := lastText(lastOf(p.Last()))
	if !strings.Contains(text, "next") || strings.Count(text, "<background-subagent id=") != 2 || !strings.Contains(text, `id="1"`) || !strings.Contains(text, `id="2"`) {
		t.Fatalf("notices %q", text)
	}
	if strings.Contains(text, "report for") {
		t.Fatalf("a report leaked into the notices: %q", text)
	}
}
