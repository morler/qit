package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/session"
)

func attachRequestSession(t *testing.T, a *Agent) *session.Session {
	t.Helper()
	s, err := session.Create(session.CreateOptions{Cwd: a.cwd, Model: a.Model(), Kind: session.Headless})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	a.live.session = s
	return s
}

func requestEntries(t *testing.T, s *session.Session) []session.Entry {
	t.Helper()
	entries, err := session.Entries(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	var requests []session.Entry
	for _, e := range entries {
		if e.Usage != nil && e.Usage.Request != nil {
			requests = append(requests, e)
		}
	}
	return requests
}

func TestRequestPrefixMeasuresToolResults(t *testing.T) {
	t.Parallel()
	const logBytes = 20000
	l := live{}
	req := llm.Request{System: "01234567", StaticSystem: 4, Messages: []llm.Message{llm.UserText("task")}}
	var prefix requestPrefix
	check := func(change string, shared, estimated, results, size int) {
		t.Helper()
		var d llm.RequestUsage
		prefix.measure(l, req, nil, &d)
		if d.PrefixChange != change || d.SharedPrefixTokens != shared || d.EstimatedInputBefore != estimated || d.EstimatedInputAfter != estimated || d.ToolResults != results || d.ToolResultBytes != size {
			t.Errorf("prefix %s, shared %d, estimate %d, results %d, size %d: %+v", change, shared, estimated, results, size, d)
		}
	}
	check("first", 0, 3, 0, 0)
	req.Messages = append(req.Messages, toolResult("id", strings.Repeat("x", logBytes)))
	check("extended", 3, 3+logBytes/4, 1, logBytes)
	check("same", 3+logBytes/4, 3+logBytes/4, 1, logBytes)
	req.Messages[1].Blocks[0].Text = strings.Repeat("y", logBytes)
	check("changed", 3, 3+logBytes/4, 1, logBytes)
	req.StaticSystem = 0
	check("changed", 0, 3+logBytes/4, 1, logBytes)
	l.cfg.BaseURL = "https://provider.invalid"
	check("changed", 0, 3+logBytes/4, 1, logBytes)
}

func TestRequestPrefixAndMessageTokenRounding(t *testing.T) {
	t.Parallel()
	const imageTokens = 50 * 33
	img := llm.Block{Type: llm.BlockImage, Width: 1400, Height: 900, Data: strings.Repeat("AAAA", 100)}
	msg := llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{
		{Type: llm.BlockText, Text: "你好!"},
		{Type: llm.BlockReasoning, Raw: []byte("1234567")},
		{Type: llm.BlockToolUse, Input: []byte(`{"x":1}`)},
		img,
		{Type: llm.BlockToolResult, Images: []llm.Block{img}},
	}}
	const wantMessage = 5 + 2*imageTokens
	if got := msgTokens(msg); got != wantMessage {
		t.Errorf("message tokens = %d, want %d", got, wantMessage)
	}
	var prefix requestPrefix
	var d llm.RequestUsage
	req := llm.Request{Messages: []llm.Message{msg}}
	prefix.measure(live{}, req, nil, &d)
	for i, want := range []int{1, 1, 1, imageTokens, imageTokens} {
		if got := prefix.blocks[i].tokens; got != want {
			t.Errorf("block %d tokens = %d, want %d", i, got, want)
		}
	}
	d = llm.RequestUsage{}
	prefix.measure(live{}, req, nil, &d)
	const wantShared = 3 + 2*imageTokens
	if d.EstimatedInputAfter != wantMessage || d.EstimatedInputBefore != wantMessage || d.SharedPrefixTokens != wantShared {
		t.Errorf("estimates before/after = %d/%d, shared = %d; want %d/%d, shared %d",
			d.EstimatedInputBefore, d.EstimatedInputAfter, d.SharedPrefixTokens, wantMessage, wantMessage, wantShared)
	}
}

func TestRequestUsageCountsRetryLayers(t *testing.T) {
	old := llm.Sleep
	llm.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	t.Cleanup(func() { llm.Sleep = old })
	const warmStart = `event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":1,"cache_read_input_tokens":2500}}}

`
	url, hits := scriptedServer(t, func(n int) string {
		switch n {
		case 1:
			return "status:503"
		case 2:
			return sseStart
		default:
			return warmStart + sseText + sseStop
		}
	})
	a := newAgent(t, nil)
	a.live.cfg.Model, a.live.cfg.API, a.live.cfg.CacheTTL = "claude-haiku-5-5", "anthropic", "5m"
	a.live.provider = llm.NewAnthropic(url, "k")
	s := attachRequestSession(t, a)
	if _, _, err := a.Turn(context.Background(), llm.UserText("try it").Blocks); err != nil {
		t.Fatal(err)
	}
	entries := requestEntries(t, s)
	if len(entries) != 2 || hits.Load() != 3 {
		t.Fatalf("usage entries %d, HTTP requests %d", len(entries), hits.Load())
	}
	failed, success := entries[0], entries[1]
	if d := failed.Usage.Request; failed.Type != session.TypeUsage || failed.Usage.Input != 1 || d.Kind != requestTurn || d.Attempt != 1 || d.HTTPAttempts != 2 || d.PrefixChange != "first" || d.Outcome != "error" {
		t.Errorf("failed attempt: usage %+v, request %+v", failed.Usage, d)
	}
	if d := success.Usage.Request; success.Type != session.TypeMessage || success.Usage.Input != 2501 || success.Usage.CacheRead != 2500 || d.Kind != requestTurn || d.Attempt != 2 || d.HTTPAttempts != 1 || d.PrefixChange != "same" || d.CacheTTL != "5m" || d.Outcome != "ok" {
		t.Errorf("successful attempt: usage %+v, request %+v", success.Usage, d)
	}
}

func TestRequestUsageRecordsOverflowCompaction(t *testing.T) {
	t.Parallel()
	p := &llmtest.Provider{Reply: llmtest.Steps(overflow, reply(llmtest.Text("summary")))}
	a := newAgent(t, p)
	s := attachRequestSession(t, a)
	original := history()[:4]
	for _, m := range original {
		a.appendMsg(m, nil)
	}
	if _, _, err := a.Turn(context.Background(), llm.UserText("go on").Blocks); err != nil {
		t.Fatal(err)
	}
	entries := requestEntries(t, s)
	if len(entries) != 3 {
		t.Fatalf("want overflow, compaction and retry, got %d entries", len(entries))
	}
	if e := entries[0]; e.Type != session.TypeUsage || e.Usage.Input != 0 || e.Usage.Request.Outcome != "overflow" || e.Usage.Request.Reduction != "disabled" {
		t.Errorf("overflow: %+v", e.Usage.Request)
	}
	if e := entries[1]; e.Type != session.TypeCompaction || e.Usage.Request.Kind != requestCompaction || !e.Usage.Request.AfterOverflow || e.Usage.Request.Reduction != "overflow_compaction" || e.Usage.Request.EstimatedInputBefore <= e.Usage.Request.EstimatedInputAfter || e.Usage.Request.ToolResultBytes >= entries[0].Usage.Request.ToolResultBytes {
		t.Errorf("compaction: %+v", e.Usage.Request)
	}
	if e := entries[2]; e.Type != session.TypeMessage || e.Usage.Request.Kind != requestTurn || !e.Usage.Request.AfterOverflow || e.Usage.Request.PrefixChange != "changed" {
		t.Errorf("retry: %+v", e.Usage.Request)
	}
	all, err := session.Entries(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range original {
		if got := all[i+1].Message; got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("persisted original message %d changed", i)
		}
	}
	loaded, err := session.Load(s.Path)
	if err != nil || !reflect.DeepEqual(loaded.Messages, a.Messages()) {
		t.Fatalf("replay differs from in-memory history, err %v", err)
	}
}
