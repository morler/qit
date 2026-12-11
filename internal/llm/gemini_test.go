package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func geminiSSE(chunks ...string) string {
	var out strings.Builder
	for _, c := range chunks {
		out.WriteString("data: ")
		out.WriteString(c)
		out.WriteString("\n\n")
	}
	return out.String()
}

func TestGeminiRequestBody(t *testing.T) {
	var path string
	var captured gmBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.URL.RawQuery != "alt=sse" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		if got := r.Header.Get("x-goog-api-key"); got != "k" {
			t.Errorf("key header = %q", got)
		}
		if got := r.Header.Get("x-tenant"); got != "team-a" {
			t.Errorf("custom header = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)))
	}))
	defer srv.Close()

	req := Request{
		Model: "gemini-test", System: "you are qit", MaxTokens: 123, ReasoningEffort: "high",
		Messages: []Message{{Role: RoleUser, Blocks: []Block{
			{Type: BlockText, Text: "hello"},
			{Type: BlockImage, MediaType: "image/png", Data: "AAAA"},
		}}},
		Tools: []ToolDef{{Name: "bash", Description: "run shell", Schema: json.RawMessage(`{"type":"object"}`)}},
	}
	_, _, err := NewGemini(srv.URL, "k", map[string]string{"x-tenant": "team-a"}).Stream(context.Background(), req, func(Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/gemini-test:streamGenerateContent" {
		t.Errorf("path = %q", path)
	}
	if captured.SystemInstruction == nil || captured.SystemInstruction.Parts[0].Text != "you are qit" {
		t.Errorf("system: %+v", captured.SystemInstruction)
	}
	if len(captured.Contents) != 1 || captured.Contents[0].Parts[0].Text != "hello" {
		t.Errorf("contents: %+v", captured.Contents)
	}
	if img := captured.Contents[0].Parts[1].InlineData; img == nil || img.MimeType != "image/png" || img.Data != "AAAA" {
		t.Errorf("image: %+v", img)
	}
	if captured.GenerationConfig == nil || captured.GenerationConfig.MaxOutputTokens != 123 {
		t.Errorf("generation config: %+v", captured.GenerationConfig)
	}
	if got := captured.GenerationConfig.ThinkingConfig.ThinkingBudget; got != 24576 {
		t.Errorf("thinking budget = %d", got)
	}
	if len(captured.Tools) != 1 || captured.Tools[0].FunctionDeclarations[0].Name != "bash" {
		t.Errorf("tools: %+v", captured.Tools)
	}
}

func TestGeminiStreamTextAndUsage(t *testing.T) {
	srv := sseServer(t, []string{
		`data: {"candidates":[{"content":{"parts":[{"text":"Hel"}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":2,"thoughtsTokenCount":3,"cachedContentTokenCount":4}}`,
	}, nil)
	defer srv.Close()
	var deltas []Delta
	msg, usage, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(d Delta) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text() != "Hello" || len(deltas) != 2 || deltas[0].Text != "Hel" {
		t.Errorf("message %+v deltas %+v", msg, deltas)
	}
	if usage.Input != 3 || usage.Output != 5 || usage.CacheRead != 4 {
		t.Errorf("usage %+v", usage)
	}
}

func TestGeminiStreamToolCalls(t *testing.T) {
	srv := sseServer(t, []string{
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":{"code":"x"}},"thoughtSignature":"SIG"}]},"finishReason":"STOP"}]}`,
	}, nil)
	defer srv.Close()
	msg, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m", ReasoningEffort: "none"}, func(Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	use := msg.ToolUses()
	if len(use) != 1 || use[0].ID != "run" || string(use[0].Input) != `{"code":"x"}` {
		t.Fatalf("tool use %+v", use)
	}
	if !strings.Contains(string(use[0].Raw), "SIG") {
		t.Errorf("thought signature lost: %s", use[0].Raw)
	}
}

func TestGeminiReplaysThoughtSignatureAndWireID(t *testing.T) {
	var captured gmBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		_, _ = w.Write([]byte(geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}]}`)))
	}))
	defer srv.Close()
	call := Block{Type: BlockToolUse, ID: "run", Name: "run", Input: json.RawMessage(`{}`),
		Raw: json.RawMessage(`{"functionCall":{"id":"wire-1","name":"run","args":{}},"thoughtSignature":"SIG"}`)}
	req := Request{Model: "m", Messages: []Message{
		{Role: RoleAssistant, Blocks: []Block{call}},
		{Role: RoleUser, Blocks: []Block{{Type: BlockToolResult, ToolUseID: "run", Text: "out"}}},
	}}
	if _, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), req, func(Delta) {}); err != nil {
		t.Fatal(err)
	}
	part := captured.Contents[0].Parts[0]
	if part.ThoughtSignature != "SIG" || !strings.Contains(string(part.Raw), `"id":"wire-1"`) {
		t.Errorf("replayed call %+v raw %s", part, part.Raw)
	}
	result := captured.Contents[1].Parts[0].FunctionResponse
	if result == nil || result.ID != "wire-1" || result.Name != "run" {
		t.Errorf("function response %+v", result)
	}
}

func TestGeminiReplaysEmptyArgsAndDropsForeignRaw(t *testing.T) {
	var captured gmBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		_, _ = w.Write([]byte(geminiSSE(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)))
	}))
	defer srv.Close()
	call := Block{Type: BlockToolUse, ID: "run", Name: "run",
		Raw: json.RawMessage(`{"functionCall":{"name":"run"},"thoughtSignature":"SIG"}`)}
	req := Request{Model: "m", Messages: []Message{
		{Role: RoleAssistant, Blocks: []Block{
			{Type: BlockReasoning, Raw: json.RawMessage(`{"type":"reasoning","encrypted_content":"secret"}`)},
			call,
		}},
		{Role: RoleUser, Blocks: []Block{{Type: BlockToolResult, ToolUseID: "run", Text: "out", IsError: true}}},
	}}
	if _, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), req, func(Delta) {}); err != nil {
		t.Fatal(err)
	}
	raw := string(captured.Contents[0].Parts[0].Raw)
	if len(captured.Contents[0].Parts) != 1 || !strings.Contains(raw, `"args":{}`) {
		t.Errorf("replayed zero-arg call %s", raw)
	}
	response := captured.Contents[1].Parts[0].FunctionResponse.Response.(map[string]any)
	if response["error"] != "out" {
		t.Errorf("error response %+v", response)
	}
}

func TestGeminiThoughtsAreNotShown(t *testing.T) {
	srv := sseServer(t, []string{
		`data: {"candidates":[{"content":{"parts":[{"text":"internal","thought":true,"thoughtSignature":"SIG"},{"text":"answer"}]},"finishReason":"STOP"}]}`,
	}, nil)
	defer srv.Close()
	var deltas []Delta
	msg, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(d Delta) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text() != "answer" || len(deltas) != 2 || deltas[0] != (Delta{Kind: DeltaActivity}) || deltas[1] != (Delta{Kind: DeltaText, Text: "answer"}) {
		t.Errorf("thought leaked: msg %+v deltas %+v", msg, deltas)
	}
	if len(msg.Blocks) != 2 || msg.Blocks[0].Type != BlockReasoning || !strings.Contains(string(msg.Blocks[0].Raw), "SIG") || msg.Blocks[1].Text != "answer" {
		t.Errorf("thought part not preserved: %+v", msg.Blocks)
	}
}

func TestGeminiEffortBudgets(t *testing.T) {
	for effort, want := range geminiBudgets {
		thinking, err := geminiThinking(effort)
		if err != nil || thinking == nil || thinking.ThinkingBudget != want {
			t.Errorf("%q: %+v %v", effort, thinking, err)
		}
	}
	thinking, err := geminiThinking("none")
	if err != nil || thinking.ThinkingBudget != 0 {
		t.Errorf("none: %+v %v", thinking, err)
	}
	body, err := json.Marshal(gmBody{GenerationConfig: &gmGeneration{ThinkingConfig: thinking}})
	if err != nil || !strings.Contains(string(body), `"thinkingBudget":0`) {
		t.Errorf("zero budget omitted: %s %v", body, err)
	}
	if n, err := geminiThinking("4096"); err != nil || n.ThinkingBudget != 4096 {
		t.Errorf("numeric budget: %+v %v", n, err)
	}
	for _, effort := range []string{"ultra", "-5"} {
		if _, err := geminiThinking(effort); err == nil {
			t.Errorf("%q accepted", effort)
		}
	}
	if _, err := geminiBody(Request{ReasoningEffort: "ultra"}); err == nil {
		t.Error("unmappable effort must fail before the request is sent")
	}
}

func TestGeminiParallelCallsGetUniqueIDs(t *testing.T) {
	srv := sseServer(t, []string{
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"read","args":{"path":"a"}}},{"functionCall":{"name":"read","args":{"path":"b"}}}]},"finishReason":"STOP"}]}`,
	}, nil)
	defer srv.Close()
	msg, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	uses := msg.ToolUses()
	if len(uses) != 2 || uses[0].ID != "read" || uses[1].ID != "read_2" {
		t.Errorf("ids %+v", uses)
	}
}

func TestGeminiStreamErrors(t *testing.T) {
	cases := []string{
		`{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"SAFETY"}]}`,
		`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`,
		`{"error":{"message":"bad request"}}`,
	}
	for _, chunk := range cases {
		srv := sseServer(t, []string{"data: " + chunk}, nil)
		_, _, err := NewGemini(srv.URL, "k", nil).Stream(context.Background(), Request{Model: "m"}, func(Delta) {})
		srv.Close()
		if err == nil {
			t.Errorf("%s: no error", chunk)
		}
	}
}
