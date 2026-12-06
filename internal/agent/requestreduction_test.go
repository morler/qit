package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/tools"
)

func oldBuildResult() llm.Message {
	var output strings.Builder
	for i := range 180 {
		fmt.Fprintf(&output, "ok example.org/project/pkg%d   0.002s\n", i)
	}
	m := toolResult("build", output.String())
	b := &m.Blocks[0]
	b.BuildLog = true
	b.Calls = []llm.InnerCall{{Tool: "bash", OK: true}}
	return m
}

func TestRequestReductionPilot(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{false, true} {
		p := &llmtest.Provider{}
		a := newAgent(t, p)
		a.live.cfg.API, a.live.cfg.CacheTTL, a.live.cfg.RequestReduction = "anthropic", "5m", enabled
		s := attachRequestSession(t, a)
		dir := t.TempDir()
		a.env.Scratch = func() string { return dir }
		result := oldBuildResult()
		a.appendMsg(toolCall("build", "go test -v ./..."), nil)
		a.appendMsg(result, nil)
		for i := range 5 {
			if i == 3 {
				a.conv.reduction.last = time.Now().Add(-6 * time.Minute)
			}
			if _, _, err := a.Turn(context.Background(), llm.UserText("continue").Blocks); err != nil {
				t.Fatal(err)
			}
		}
		entries := requestEntries(t, s)
		if len(entries) != 5 {
			t.Fatalf("got %d requests", len(entries))
		}
		for i, req := range p.Requests() {
			got := req.Messages[1].Blocks[0].Text
			d := entries[i].Usage.Request
			if !enabled || i < 3 {
				if got != result.Blocks[0].Text || d.EstimatedInputBefore != d.EstimatedInputAfter {
					t.Fatalf("original output changed on request %d, enabled %v", i, enabled)
				}
				continue
			}
			if d.ReducedResults != 1 || d.EstimatedInputBefore <= d.EstimatedInputAfter || !strings.Contains(got, "{offset, limit}") {
				t.Fatalf("request %d should carry a shorter recoverable result: %+v", i, d)
			}
		}
		if enabled {
			if entries[2].Usage.Request.Reduction != "cache_deferred" || entries[3].Usage.Request.PrefixChange != "changed" || entries[4].Usage.Request.PrefixChange != "extended" {
				t.Fatal("expected a single change at the cold boundary, then reuse")
			}
			archived := a.conv.reduction.logs[logKey(result.Blocks[0])]
			data, err := os.ReadFile(archived.path)
			if err != nil || string(data) != result.Blocks[0].Text || !tools.PrivateDir(filepath.Dir(archived.path)) {
				t.Fatalf("archive does not contain the original log in a private directory: %v", err)
			}
			info, err := os.Stat(archived.path)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("archive permissions: %v %v", info, err)
			}
			if p.Request(3).Messages[1].Blocks[0].Text != p.Request(4).Messages[1].Blocks[0].Text {
				t.Fatal("summary bytes changed on the next request")
			}
		}
		loaded, err := session.Load(s.Path)
		if err != nil || !reflect.DeepEqual(loaded.Messages, a.Messages()) || !reflect.DeepEqual(loaded.Messages[1], result) {
			t.Fatalf("original log changed in session or history: %v", err)
		}
	}
}

func TestRequestReductionProtectsAndFallsBack(t *testing.T) {
	t.Parallel()
	now := time.Now()
	ttl := 5 * time.Minute
	m := oldBuildResult()
	clean := m.Blocks[0]
	failed, image, file, mixed, short, binary := clean, clean, clean, clean, clean, clean
	failed.IsError = true
	image.Images = []llm.Block{{Type: llm.BlockImage}}
	file.Calls = []llm.InnerCall{{Tool: "read", OK: true}}
	mixed.Calls = append(mixed.Calls, llm.InnerCall{Tool: "bash", OK: true})
	short.Text = "ok"
	binary.Text += "\x00"
	m.Blocks = []llm.Block{clean, failed, image, file, mixed, short, binary}
	msgs := []llm.Message{m}
	var r requestReduction
	r.finish(msgs, msgs, true, ttl, now)
	unavailable := func() string { return "" }
	d := &llm.RequestUsage{Kind: requestTurn}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); got != nil || d.Reduction != "no_eligible_log" {
		t.Fatalf("one presentation is insufficient: %+v", d)
	}
	r.finish(msgs, msgs, true, ttl, now)
	d = &llm.RequestUsage{Kind: requestTurn}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl-time.Nanosecond)); got != nil || d.DeferredResults != 1 {
		t.Fatalf("do not shorten a log before expiry: %+v", d)
	}
	d = &llm.RequestUsage{Kind: requestTurn, Attempt: 2}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); got != nil || d.DeferredResults != 1 {
		t.Fatalf("do not introduce a new archive during a retry: %+v", d)
	}
	d = &llm.RequestUsage{Kind: requestTurn}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); got != nil || d.ArchiveFailures != 1 {
		t.Fatalf("all original blocks should survive archival failure: %+v", d)
	}
	d = &llm.RequestUsage{Kind: requestCompaction}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); got != nil || d.DeferredResults != 1 {
		t.Fatalf("compaction should not create a new reduction: %+v", d)
	}
	dir := filepath.Join(t.TempDir(), "archives")
	d = &llm.RequestUsage{Kind: requestTurn}
	got := r.apply(msgs, func() string { return dir }, d, ttl, now.Add(ttl))
	if d.ReducedResults != 1 || got == nil || !reflect.DeepEqual(got[0].Blocks[1:], m.Blocks[1:]) {
		t.Fatalf("only the complete successful log should be reduced: %+v", d)
	}
	path := r.logs[logKey(clean)].path
	readCall := runCall("recover", fmt.Sprintf("return await read(%q, {offset: 90, limit: 2})", path))
	read := tools.Run(tools.Read()).Execute(context.Background(), &tools.Env{Cwd: dir}, readCall.ToolUses(), nopDisplay{})
	lines := strings.SplitAfter(clean.Text, "\n")
	if len(read) != 1 || read[0].IsError || read[0].Text != strings.Join(lines[89:91], "") {
		t.Fatalf("range read did not return the archived lines: %+v", read)
	}
	r.finish(msgs, got, true, ttl, now.Add(ttl))
	d = &llm.RequestUsage{Kind: requestCompaction}
	if summary := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); d.ReducedResults != 1 || !reflect.DeepEqual(summary, got) {
		t.Fatalf("hot compaction should reuse the existing summary: %+v", d)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("X", len(clean.Text))), 0o600); err != nil {
		t.Fatal(err)
	}
	d = &llm.RequestUsage{Kind: requestTurn}
	if got := r.apply(msgs, unavailable, d, ttl, now.Add(ttl)); got != nil || d.ArchiveFailures != 1 {
		t.Fatalf("damaged archive should restore the original: %+v", d)
	}
	d = &llm.RequestUsage{Kind: requestTurn}
	if restored := r.apply(msgs, func() string { return dir }, d, ttl, now.Add(2*ttl)); restored == nil || d.ReducedResults != 1 || r.logs[logKey(clean)].path == path {
		t.Fatalf("cold request should create a fresh archive: %+v", d)
	}
}
