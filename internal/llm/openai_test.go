package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sseServer(t *testing.T, chunks []string, check func(*http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "%s\n\n", c)
		}
	}))
}

func TestStreamSendsCustomHeaders(t *testing.T) {
	chunks := []string{`data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `data: [DONE]`}
	var got string
	srv := sseServer(t, chunks, func(r *http.Request) {
		got = r.Header.Get("x-opencode-session")
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
	})
	defer srv.Close()
	o := NewOpenAIOptions(srv.URL, "k", nil, map[string]string{"x-opencode-session": "qit-session", "x-tenant": "team-a"})
	_, _, err := o.Stream(context.Background(), Request{Model: "m"}, func(Delta) { /* ignore deltas; only headers are under test */ })
	if err != nil {
		t.Fatal(err)
	}
	if got != "qit-session" {
		t.Errorf("x-opencode-session = %q", got)
	}
	if _, _, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) { /* ignore deltas; only headers are under test */ }); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("default client inherited headers: %q", got)
	}
}

func TestStreamAssemblesParallelToolCalls(t *testing.T) {
	chunks := []string{
		": OPENROUTER PROCESSING",
		`data: {"choices":[{"delta":{"content":"Let me look."}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c0","function":{"name":"read","arguments":""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c1","function":{"name":"bash","arguments":"{\"comm"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"file_path\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"and\":\"ls\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"cost":0.5,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":5}}}`,
		`data: [DONE]`,
	}
	srv := sseServer(t, chunks, func(r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
	})
	defer srv.Close()
	o := NewOpenAI(srv.URL, "k", nil)
	var text strings.Builder
	msg, u, err := o.Stream(context.Background(), Request{Model: "m"}, func(d Delta) {
		if d.Kind == DeltaText {
			text.WriteString(d.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "Let me look." || msg.Text() != "Let me look." {
		t.Fatalf("text %q / %q", text.String(), msg.Text())
	}
	calls := msg.ToolUses()
	if len(calls) != 2 {
		t.Fatalf("calls %+v", calls)
	}
	if calls[0].ID != "c0" || calls[0].Name != "read" || string(calls[0].Input) != `{"file_path":"a.go"}` {
		t.Errorf("call 0 %+v %s", calls[0], calls[0].Input)
	}
	if calls[1].ID != "c1" || calls[1].Name != "bash" || string(calls[1].Input) != `{"command":"ls"}` {
		t.Errorf("call 1 %+v %s", calls[1], calls[1].Input)
	}
	if u.Cost == nil || *u.Cost != 0.5 || u.Input != 100 || u.Output != 10 || u.CacheRead != 80 || u.CacheWrite != 5 {
		t.Errorf("usage %+v", u)
	}
}

func TestStreamToolCallsWithoutIndex(t *testing.T) {
	chunks := []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"read","arguments":"{\"file_path\""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"function":{"name":"read","arguments":":\"x\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"id":"b","function":{"name":"bash","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	srv := sseServer(t, chunks, nil)
	defer srv.Close()
	msg, _, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) { /* ignore deltas; only headers are under test */ })
	if err != nil {
		t.Fatal(err)
	}
	calls := msg.ToolUses()
	if len(calls) != 2 || calls[0].Name != "read" || string(calls[0].Input) != `{"file_path":"x"}` || calls[1].ID != "b" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestStreamErrors(t *testing.T) {
	cases := map[string][]string{
		"mid-stream error": {`data: {"choices":[{"delta":{"content":"hi"}}]}`, `data: {"error":{"message":"overloaded"}}`},
		"truncated":        {`data: {"choices":[{"delta":{"content":"hi"}}]}`},
		"empty":            {`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`, `data: [DONE]`},
	}
	for name, chunks := range cases {
		srv := sseServer(t, chunks, nil)
		_, _, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) { /* ignore deltas; only headers are under test */ })
		if err == nil {
			t.Errorf("%s: expected error", name)
		}
		srv.Close()
	}
}

func TestStreamDoesNotRetry400(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, `{"error":"bad"}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	_, _, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) { /* ignore deltas; only headers are under test */ })
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func bodyJSON(t *testing.T, o *OpenAI, req Request) map[string]any {
	t.Helper()
	data, err := json.Marshal(o.buildBody(req))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	return m
}

func TestBuildBodyCacheAndReasoning(t *testing.T) {
	reasoning := Block{Type: BlockReasoning, Raw: json.RawMessage(`{"type":"reasoning.encrypted","data":"x"}`), Model: "m"}
	other := Block{Type: BlockReasoning, Raw: json.RawMessage(`{"type":"reasoning.encrypted","data":"y"}`), Model: "other"}
	req := Request{
		Model:  "m",
		System: "sys",
		Messages: []Message{
			UserText("hi"),
			{Role: RoleAssistant, Blocks: []Block{reasoning, other, {Type: BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{}`)}}},
			{Role: RoleUser, Blocks: []Block{{Type: BlockToolResult, ToolUseID: "c1", Text: ""}, {Type: BlockText, Text: "note"}}},
		},
		ReasoningEffort: "low",
		MaxTokens:       10,
	}
	or := NewOpenAI("https://openrouter.ai/api/v1", "k", nil)
	m := bodyJSON(t, or, req)
	msgs := m["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("messages %d: %v", len(msgs), msgs)
	}
	sys := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if sys["cache_control"] == nil {
		t.Error("system part has no cache_control")
	}
	asst := msgs[2].(map[string]any)
	if rd := asst["reasoning_details"].([]any); len(rd) != 1 {
		t.Errorf("reasoning_details should only replay same-model blocks: %v", rd)
	}
	tool := msgs[3].(map[string]any)
	if tool["role"] != "tool" || tool["content"].([]any)[0].(map[string]any)["text"] != "(no output)" {
		t.Errorf("tool message %v", tool)
	}
	if tool["content"].([]any)[0].(map[string]any)["cache_control"] != nil {
		t.Error("only the last message should carry cache_control")
	}
	last := msgs[4].(map[string]any)["content"].([]any)[0].(map[string]any)
	if last["cache_control"] == nil || last["text"] != "note" {
		t.Errorf("last part %v", last)
	}
	if m["max_tokens"] == nil || m["reasoning"] == nil || m["reasoning_effort"] != nil {
		t.Errorf("openrouter params %v", m)
	}
	if req.Messages[2].Blocks[1].Text != "note" {
		t.Error("request mutated")
	}

	plain := bodyJSON(t, NewOpenAI("https://api.openai.com/v1", "k", nil), req)
	pm := plain["messages"].([]any)
	if pm[0].(map[string]any)["content"].([]any)[0].(map[string]any)["cache_control"] != nil {
		t.Error("cache_control sent to openai")
	}
	if pm[2].(map[string]any)["reasoning_details"] != nil {
		t.Error("reasoning_details sent to openai")
	}
	if plain["max_completion_tokens"] == nil || plain["reasoning_effort"] != "low" {
		t.Errorf("openai params %v", plain)
	}
}

func TestReasoningMerger(t *testing.T) {
	var r reasoningMerger
	r.add(json.RawMessage(`{"type":"reasoning.summary","index":0,"summary":"Thinking "}`))
	r.add(json.RawMessage(`{"type":"reasoning.summary","index":0,"summary":"hard"}`))
	r.add(json.RawMessage(`{"type":"reasoning.encrypted","index":1,"data":"abc"}`))
	r.add(json.RawMessage(`not json`))
	out := r.result()
	if len(out) != 2 {
		t.Fatalf("got %d items: %s", len(out), out)
	}
	var first map[string]any
	_ = json.Unmarshal(out[0], &first)
	if first["summary"] != "Thinking hard" {
		t.Errorf("merged summary %v", first["summary"])
	}
}

func TestReadSSE(t *testing.T) {
	in := "event: a\r\ndata: one\r\ndata:two\r\n\r\n: keepalive\n\ndata: " + strings.Repeat("x", 100000) + "\n\ndata: last"
	var got []sseEvent
	if err := readSSE(strings.NewReader(in), func(e sseEvent) error { got = append(got, e); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Event != "a" || string(got[0].Data) != "one\ntwo" || len(got[1].Data) != 100000 || string(got[2].Data) != "last" {
		t.Fatalf("events %d %+v", len(got), got[0])
	}
}

func TestSystemSplitIntoCachedParts(t *testing.T) {
	req := Request{Model: "m", System: "static part\n\n<env>dir</env>", StaticSystem: len("static part"), Messages: []Message{UserText("hi")}, MaxTokens: 10}
	parts := req.SystemParts()
	if len(parts) != 2 || parts[0].Text != "static part" || parts[0].Text+parts[1].Text != req.System || !parts[1].Cache {
		t.Fatalf("parts %+v", parts)
	}
	m := bodyJSON(t, NewOpenAI("https://openrouter.ai/api/v1", "k", nil), req)
	sys := m["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["cache_control"] == nil || sys[1].(map[string]any)["cache_control"] == nil {
		t.Errorf("openai system parts %v", sys)
	}
	body := NewAnthropic("", "k").buildBody(req)
	if s := body["system"].([]any); len(s) != 2 || s[1].(map[string]any)["text"] != "\n\n<env>dir</env>" {
		t.Errorf("anthropic system %v", s)
	}
	for _, n := range []int{0, -1, len(req.System)} {
		if p := (Request{System: "abc", StaticSystem: n}).SystemParts(); len(p) != 1 {
			t.Errorf("StaticSystem %d split into %+v", n, p)
		}
	}
}

func TestSystemSessionTailIsNotCacheMarked(t *testing.T) {
	sys := "static|project|<env>scratch</env>"
	req := Request{Model: "m", System: sys, StaticSystem: len("static"), SessionSystem: len("static|project"), Messages: []Message{UserText("hi")}, MaxTokens: 10}
	parts := req.SystemParts()
	if len(parts) != 3 || parts[2].Text != "|<env>scratch</env>" || parts[2].Cache || !parts[0].Cache || !parts[1].Cache {
		t.Fatalf("parts %+v", parts)
	}
	body := NewAnthropic("", "k").buildBody(req)
	s := body["system"].([]any)
	if len(s) != 3 || s[2].(map[string]any)["cache_control"] != nil || s[1].(map[string]any)["cache_control"] == nil {
		t.Errorf("anthropic system %v", s)
	}
	m := bodyJSON(t, NewOpenAI("https://openrouter.ai/api/v1", "k", nil), req)
	o := m["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(o) != 3 || o[2].(map[string]any)["cache_control"] != nil {
		t.Errorf("openai system %v", o)
	}
	if p := (Request{System: "static<env>", StaticSystem: 6, SessionSystem: 6}).SystemParts(); len(p) != 2 || p[0].Text != "static" || p[1].Cache {
		t.Errorf("no project part: %+v", p)
	}
}

func TestStreamCapturesProviderBilling(t *testing.T) {
	t.Parallel()
	chunks := []string{
		`data: {"choices":[{"delta":{"content":"OK"}}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":23,"completion_tokens":16,"cost":0,"prompt_tokens_details":{"cached_tokens":8},"opencode":{"billing_source":"go","list_cost":0.00000611,"allowance":0.00000366,"tokens":{"input":23,"output":16,"reasoning":16,"cache_read":8,"cache_write_5m":3,"cache_write_1h":0}}}}`,
		`data: [DONE]`,
	}
	srv := sseServer(t, chunks, nil)
	defer srv.Close()
	_, u, err := NewOpenAI(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	if u.ListCost == nil || *u.ListCost != 0.00000611 {
		t.Errorf("list_cost %+v", u.ListCost)
	}
	if u.Allowance == nil || *u.Allowance != 0.00000366 {
		t.Errorf("allowance %+v", u.Allowance)
	}
	if u.CacheRead != 8 || u.CacheWrite != 3 {
		t.Errorf("cache read/write %+v", u)
	}
}
