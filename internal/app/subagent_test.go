package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/ui"
)

type subagentDisplay struct {
	*ui.Printer
	progress []string
}

func (d *subagentDisplay) ToolProgress(_ string, text string) {
	d.progress = append(d.progress, text)
}

func TestSubagentHandoffIsolation(t *testing.T) {
	t.Setenv("QI_SESSION_DIR", t.TempDir())
	const task = "Check the VM boundary; no file edits.\nReport what you observed."
	const step = "Child-only progress"
	const report = "Finding: isolated VM. Evidence: typeof returned undefined. Unknowns: none."
	bodies := make(chan []byte, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		select {
		case bodies <- body:
			if len(bodies) == 1 {
				writeHandoffToolCall(w, `await workflow("create", {items: [{id: "check", text: "Child-only progress"}]}); await workflow("start", {id: "check"}); return (typeof parentOnlyVM) + ":" + await read("missing.go").then(() => "read", () => "unavailable")`)
			} else {
				_, _ = io.WriteString(w, strings.Replace(anthropicReply, `"text":"ok"`, `"text":"`+report+`"`, 1))
			}
		default:
			t.Error("unexpected extra child model request")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	path := headlessConfig(t, server.URL)
	conf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var input map[string]any
	if err := json.Unmarshal(conf, &input); err != nil {
		t.Fatal(err)
	}
	input["base_url"] = "http://127.0.0.1:1"
	input["providers"] = map[string]any{"child": map[string]string{"api": "anthropic", "base_url": server.URL, "api_key": "k"}}
	input["subagent_profiles"] = []string{"child"}
	input["profiles"] = map[string]any{"child": map[string]string{"provider": "child", "model": "claude-haiku-5-5"}}
	conf, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, conf, 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "private.png"), pngRefFixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "evidence.txt"), []byte("contents must not travel"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent := scripted(
		runCall("parent-setup", `const parentOnlyVM = "parent VM value"; return "parent-only tool result"`),
		runCall("parent-delegate", fmt.Sprintf(`if (parentOnlyVM !== "parent VM value") throw new Error("parent VM lost state"); const r = await subagent(%q, {profile: "child", kind: "explore", inspect: true, refs: [{path:"private.png"}, {path:"evidence.txt", offset:2, limit:4}, {path:"missing.go"}]}); if (r.status !== "completed" || !r.id.startsWith("parent-delegate.")) throw new Error(JSON.stringify(r)); return r.report`, task)),
	)
	display := &subagentDisplay{Printer: devNullPrinter(t)}
	cfg, err := config.Resolve(config.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	cfg.CompactAt = config.Threshold{Tokens: 1 << 30}
	a, runner := buildAgent(cfg, options{configPath: path}, cwd, parent, display, true, false)
	runner.Exe, err = os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runner.ExeArgs = []string{"subagent-test-child"}
	if err := openSession(a, options{}, cfg, cwd, "", true, parentEnv{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Session().Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := a.Turn(ctx, llm.UserText("parent-only conversation").Blocks); err != nil {
		t.Fatal(err)
	}
	childLogs, err := filepath.Glob(filepath.Join(session.Dir(cwd), "subagents", "*.jsonl"))
	if err != nil || len(childLogs) != 1 {
		t.Fatalf("child session logs: %v, %v", childLogs, err)
	}
	entries, err := session.Entries(childLogs[0])
	if err != nil {
		t.Fatal(err)
	}
	started := false
	for _, e := range entries {
		if e.Activity != nil && e.Activity.Kind == "model_output" {
			if started || e.Activity.Text != "" {
				t.Fatalf("unexpected model output signal: %+v", e.Activity)
			}
			started = true
		}
		if e.Message != nil && e.Message.Role == llm.RoleAssistant && !started {
			t.Fatal("child did not signal its first model output before the assistant message")
		}
	}
	parentRequest := parent.Last()
	if got := lastResult(t, parentRequest); got.IsError || got.ToolUseID != "parent-delegate" || got.Text != report {
		t.Fatalf("parent model got tool result %+v, want only the child report", got)
	}
	parentBody, err := json.Marshal(parentRequest.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(parentBody), step) || strings.Contains(string(parentBody), "child-check") {
		t.Error("parent model saw child progress or tool activity")
	}
	if !strings.Contains(strings.Join(display.progress, "\n"), step) {
		t.Errorf("parent display did not receive child progress: %q", display.progress)
	}
	if len(bodies) != 2 {
		t.Fatalf("got %d child requests, want 2", len(bodies))
	}
	first, second := <-bodies, <-bodies
	var request struct {
		Messages []struct {
			Role    string
			Content []struct {
				Type, Text string
				ToolUseID  string `json:"tool_use_id"`
				Content    []struct{ Type, Text string }
			}
		}
	}
	if err := json.Unmarshal(first, &request); err != nil {
		t.Fatal(err)
	}
	msgs := request.Messages
	if len(msgs) != 1 || msgs[0].Role != "user" || len(msgs[0].Content) != 2 {
		t.Fatalf("first child request should contain the task and mode note: %+v", msgs)
	}
	content := msgs[0].Content
	if content[0].Type != "text" || content[0].Text != task+`

File references (paths and optional read offsets/limits; no file contents):
[{"path":"private.png"},{"path":"evidence.txt","offset":2,"limit":4},{"path":"missing.go"}]` || content[1].Type != "text" || !strings.HasPrefix(content[1].Text, "<mode>Read-only mode is on:") {
		t.Errorf("unexpected child task or inspect mode note: %+v", content)
	}
	for _, marker := range []string{"parent-only conversation", "parent-setup", "parent-only tool result", "parent VM value", "contents must not travel", `"type":"image"`} {
		if strings.Contains(string(first), marker) || strings.Contains(string(second), marker) {
			t.Errorf("child request included %q", marker)
		}
	}
	request.Messages = nil
	if err := json.Unmarshal(second, &request); err != nil {
		t.Fatal(err)
	}
	msgs = request.Messages
	if len(msgs) != 3 || msgs[2].Role != "user" || len(msgs[2].Content) != 1 {
		t.Fatalf("expected one child tool result: %+v", msgs)
	}
	result := msgs[2].Content[0]
	if result.Type != "tool_result" || result.ToolUseID != "child-check" || len(result.Content) != 1 || !strings.HasPrefix(result.Content[0].Text, "undefined:unavailable\n") {
		t.Errorf("child did not see a fresh VM: %+v", result)
	}
}

func pngRefFixture(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeHandoffToolCall(w io.Writer, code string) {
	input, _ := json.Marshal(map[string]string{"code": code})
	_, _ = fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"child-check","name":"run","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":10}}

event: message_stop
data: {"type":"message_stop"}

`, input)
}
