package orchestration

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPilotChatResponse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, model, finish, source, extra, status string
		fatal                                      bool
	}{
		{"ok", strataModel, "stop", "return 1;", `,"reasoning_content":"not replayed"`, "", false},
		{"wrong-model", "other", "stop", "return 1;", "", "infrastructure-failure", true},
		{"truncated", strataModel, "length", "return 1;", "", "model-format-failure", false},
		{"tool", strataModel, "stop", "return 1;", `,"tool_calls":[{}]`, "model-format-failure", false},
		{"refusal", strataModel, "stop", "return 1;", `,"refusal":"no"`, "model-format-failure", false},
		{"blank", strataModel, "stop", " ", "", "model-format-failure", false},
		{"fenced", strataModel, "stop", "```js\n1\n```", "", "model-format-failure", false},
		{"oversize", strataModel, "stop", strings.Repeat("x", frozenDryBudget.sourceBytes+1), "", "source-limit", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, err := json.Marshal(tc.source)
			if err != nil {
				t.Fatal(err)
			}
			data := `{"model":"` + tc.model + `","choices":[{"index":0,"finish_reason":"` + tc.finish + `","message":{"role":"assistant","content":` + string(content) + tc.extra + `}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":0}}}`
			var usage pilotUsage
			src, items, status, err := readPilotChat(strings.NewReader(data), strataModel, &usage)
			if status != tc.status || (err != nil) != tc.fatal {
				t.Fatalf("got %q, %v; want %q, fatal=%v", status, err, tc.status, tc.fatal)
			}
			if !tc.fatal && (usage.Input == nil || *usage.Input != 3 || usage.Output == nil || *usage.Output != 2 || usage.Cached == nil || *usage.Cached != 0 || usage.Reasoning != nil) {
				t.Errorf("incorrect usage: %+v", usage)
			}
			if tc.status == "" && (src != tc.source || len(items) != 1 || string(items[0]) != `{"role":"assistant","content":"return 1;"}`) {
				t.Errorf("wrong source or assistant replay: %q, %s", src, items)
			}
		})
	}
	for _, data := range []string{
		`{"model":"` + strataModel + `","choices":[`,
		strings.Repeat(" ", dryWireLimit+1),
	} {
		if _, _, status, err := readPilotChat(strings.NewReader(data), strataModel, nil); status != "infrastructure-failure" || err != nil {
			t.Errorf("invalid response not rejected: %q, %v", status, err)
		}
	}
}
