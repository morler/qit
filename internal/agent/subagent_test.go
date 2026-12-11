package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	a := New(Options{Cwd: t.TempDir(), Config: cfg, Tool: tool, Subagent: func(context.Context, tools.SubagentTask, func(string)) (string, error) {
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
	answer, err := r.Run(context.Background(), tools.SubagentTask{Prompt: "count files", Model: "m"}, func(s string) { progress = append(progress, s) })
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
	answer, err := r.Run(context.Background(), tools.SubagentTask{Prompt: "test", Model: "m"}, func(s string) { progress = append(progress, s) })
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
	if answer, err := r.Run(context.Background(), task, progress); answer != "" || !errors.Is(err, tools.ErrSubagentNoReport) {
		t.Errorf("structured child without final report: %q %v", answer, err)
	}
	setChild(t, child, entryLines(t, session.Entry{Type: session.TypeMeta}), "", 0)
	if answer, err := r.Run(context.Background(), task, progress); answer != "" || !errors.Is(err, tools.ErrSubagentNoReport) {
		t.Errorf("empty child report: %q %v", answer, err)
	}
	final := llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "report before failing"}}}
	setChild(t, child, entryLines(t, session.Entry{Type: session.TypeMessage, Message: &final}), "qit: private child stderr", 1)
	if answer, err := r.Run(context.Background(), task, progress); answer != "" || err == nil || strings.Contains(err.Error(), "private child stderr") {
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
	_, err := r.Run(ctx, tools.SubagentTask{Prompt: "x", Model: "m"}, func(string) {})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
	if d := time.Since(start); d > r.Grace+3*time.Second {
		t.Errorf("cancel took %v", d)
	}
}

func TestSubagentDefaultTimeouts(t *testing.T) {
	t.Parallel()
	r := &SubagentRunner{}
	for _, c := range []struct {
		task tools.SubagentTask
		want time.Duration
	}{
		{tools.SubagentTask{}, 30 * time.Minute},
		{tools.SubagentTask{Inspect: true}, 30 * time.Minute},
		{tools.SubagentTask{Kind: tools.SubagentExplore}, 3 * time.Minute},
		{tools.SubagentTask{Kind: tools.SubagentReview}, 5 * time.Minute},
		{tools.SubagentTask{Kind: tools.SubagentImplement}, 15 * time.Minute},
		{tools.SubagentTask{Kind: tools.SubagentExplore, Timeout: 4 * time.Minute}, 4 * time.Minute},
		{tools.SubagentTask{Kind: tools.SubagentExplore, Timeout: time.Second}, time.Second},
	} {
		if got := r.timeout(c.task); got != c.want {
			t.Errorf("%+v: got %v, want %v", c.task, got, c.want)
		}
	}
}

func TestSubagentTimers(t *testing.T) {
	t.Parallel()
	t.Run("execution starts at first output and never resets", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			firstOutput, stop := subagentTimers(10*time.Minute, time.Minute, cancel)
			defer stop()
			select {
			case <-ctx.Done():
				t.Fatal("execution budget consumed before first output")
			case <-time.After(4 * time.Minute):
			}
			firstOutput()
			<-time.After(30 * time.Second)
			firstOutput()
			start := time.Now()
			<-ctx.Done()
			if time.Since(start) != 30*time.Second || context.Cause(ctx) != context.DeadlineExceeded {
				t.Fatalf("execution timeout after %s: %v", time.Since(start), context.Cause(ctx))
			}
		})
	})
	t.Run("no model output", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			_, stop := subagentTimers(10*time.Minute, time.Minute, cancel)
			defer stop()
			start := time.Now()
			<-ctx.Done()
			err := context.Cause(ctx)
			if time.Since(start) != 10*time.Minute || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "waiting for first model output") {
				t.Fatalf("first output timeout after %s: %v", time.Since(start), err)
			}
		})
	})
}

func TestSubagentFirstOutputTimeoutStopsChild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "qit")
	if err := unix.Mkfifo(script+".gate", 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("exec cat \"$0.gate\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Cwd: dir, Exe: "/bin/sh", ExeArgs: []string{script}, Grace: 100 * time.Millisecond, firstOutputWait: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	answer, err := r.Run(ctx, tools.SubagentTask{Kind: tools.SubagentExplore}, func(string) {})
	if answer != "" || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "waiting for first model output") || ctx.Err() != nil {
		t.Fatalf("answer %q, child error %v, parent error %v", answer, err, ctx.Err())
	}
}

func TestSubagentTimeoutDoesNotCancelSibling(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		task tools.SubagentTask
		want string
	}{
		{"explicit", tools.SubagentTask{Prompt: "slow", Kind: tools.SubagentExplore, Timeout: time.Second}, "timed out after 1s: context deadline exceeded"},
		{"kind", tools.SubagentTask{Prompt: "slow", Kind: tools.SubagentExplore}, "explore task timed out after 1s; narrow the task or retry once with timeout: 2 (seconds): context deadline exceeded"},
		{"default", tools.SubagentTask{Prompt: "slow"}, "timed out after 1s: context deadline exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkSubagentTimeoutSibling(t, c.task, c.want)
		})
	}
}

func checkSubagentTimeoutSibling(t *testing.T, task tools.SubagentTask, want string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "qit")
	if err := unix.Mkfifo(script+".gate", 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("cat \"$0.out\"\nif [ \"$2\" = slow ]; then exec cat \"$0.gate\"; fi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	answer := llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "answer"}}}
	stream := entryLines(t,
		session.Entry{Type: session.TypeActivity, Activity: &session.Activity{Kind: subagentOutputActivity}},
		session.Entry{Type: session.TypeActivity, Activity: &session.Activity{Kind: tools.ActivityTool, Text: "started"}},
		session.Entry{Type: session.TypeMessage, Message: &answer},
	)
	if err := os.WriteFile(script+".out", []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &SubagentRunner{Mode: func() config.Mode { return config.ModeYolo }, Cwd: dir, Exe: "/bin/sh", ExeArgs: []string{script}, Grace: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready, release, sibling := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		got, err := r.Run(ctx, tools.SubagentTask{Prompt: "sibling"}, func(string) {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		if err == nil && got != "answer" {
			err = fmt.Errorf("answer %q, want answer", got)
		}
		sibling <- err
	}()
	defer func() {
		close(release)
		if err := <-sibling; err != nil {
			t.Errorf("sibling failed: %v", err)
		}
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("sibling did not start")
	}
	slow := *r
	slow.Timeout = time.Second
	got, err := slow.Run(ctx, task, func(string) {})
	if got != "" || !errors.Is(err, context.DeadlineExceeded) || err.Error() != want {
		t.Errorf("answer %q, error %v; want %q", got, err, want)
	}
	if ctx.Err() != nil {
		t.Errorf("parent context expired: %v", ctx.Err())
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
