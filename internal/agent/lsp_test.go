package agent

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/tools"
	"github.com/paul-nameless/qit/internal/tools/lsptest"
)

func lspAgent(t *testing.T, p *llmtest.Provider) (*Agent, string) {
	t.Helper()
	mark := filepath.Join(t.TempDir(), "mark")
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := lsptest.Script(t.TempDir(), "", "QIT_FAKE_LSP_MARK="+mark)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	o := agentOptions(t, p, nopDisplay{})
	o.Cwd = dir
	o.Tool = tools.Run(tools.Read(), tools.Write(), tools.Edit(), tools.Bash(), tools.LSP())
	o.Config.LSP = &cfg
	a := New(o)
	t.Cleanup(func() { a.LSPManager().Close() })
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nvar a = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a, mark
}

func lspCall(t *testing.T, a *Agent, p *llmtest.Provider, code string) string {
	t.Helper()
	first := len(p.Requests())
	p.Reply = func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == first {
			return runCall("lsp", code), nil
		}
		return llmtest.Text("done"), nil
	}
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "go"}}); err != nil {
		t.Fatal(err)
	}
	last := p.Last().Messages
	return last[len(last)-1].Blocks[0].Text
}

func lspPid(t *testing.T, mark string) int {
	t.Helper()
	data, err := os.ReadFile(mark)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if n, err := strconv.Atoi(strings.TrimSpace(line)); err == nil {
			pid = n
		}
	}
	if pid <= 0 {
		t.Fatalf("no pid in %q", string(data))
	}
	return pid
}

func TestReconfigureTighteningWritableStopsLSPProcess(t *testing.T) {
	t.Parallel()
	p := &llmtest.Provider{}
	a, mark := lspAgent(t, p)
	got := lspCall(t, a, p, "const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.locations[0].range.start.column")
	if !strings.Contains(got, "5") {
		t.Fatalf("first query: %q", got)
	}
	pid := lspPid(t, mark)
	c := a.Config()
	c.ProjectWritable = []string{t.TempDir()}
	a.Reconfigure(c, p)
	waitDead(t, pid)
}

func TestReconfigureDisablesLSPStopsProcess(t *testing.T) {
	t.Parallel()
	p := &llmtest.Provider{}
	a, mark := lspAgent(t, p)
	if got := lspCall(t, a, p, "const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.locations[0].range.start.column"); !strings.Contains(got, "5") {
		t.Fatalf("first query: %q", got)
	}
	pid := lspPid(t, mark)
	c := a.Config()
	c.LSP = nil
	a.Reconfigure(c, p)
	waitDead(t, pid)
	got := lspCall(t, a, p, "const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.status + \" \" + r.message")
	if !strings.Contains(got, "unavailable") || !strings.Contains(got, "disabled") {
		t.Fatalf("disabled config: %q", got)
	}
}

func TestLSPAgentSetModeAndResetStopProcess(t *testing.T) {
	t.Parallel()
	p := &llmtest.Provider{}
	a, mark := lspAgent(t, p)
	if got := lspCall(t, a, p, "const r = await lsp(\"definition\", \"main.go\", 2, 5); return r.locations[0].range.start.column"); !strings.Contains(got, "5") {
		t.Fatalf("first query: %q", got)
	}
	pid := lspPid(t, mark)
	a.SetMode(config.ModeReadOnly)
	waitDead(t, pid)
	a.SetMode(config.ModeYolo)
	if got := lspCall(t, a, p, "return (await lsp(\"definition\", \"main.go\", 2, 5)).locations[0].range.start.column"); !strings.Contains(got, "5") {
		t.Fatalf("query after restore: %q", got)
	}
	pid2 := lspPid(t, mark)
	a.Reset(nil)
	waitDead(t, pid2)
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	if proc.Alive(pid) {
		t.Fatalf("process %d survived", pid)
	}
}
