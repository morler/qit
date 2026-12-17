package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/llm/llmtest"
	"github.com/paul-nameless/qit/internal/tools"
)

func delegationAgent(t *testing.T, policy string) (*Agent, *llmtest.Provider) {
	t.Helper()
	p := &llmtest.Provider{Reply: llmtest.Script(llmtest.Text("done"))}
	o := agentOptions(t, p, nopDisplay{})
	o.Config.SubagentPolicy = policy
	o.Tool = tools.Run(tools.Subagent(nil), tools.Bash())
	a := New(o)
	return a, p
}

func firstHintState(req llm.Request) (bool, bool) {
	hint, used := false, false
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, delegationOpen) {
				hint = true
			}
			if b.Type == llm.BlockToolUse && b.Name == "subagent" {
				used = true
			}
			for _, inner := range b.Calls {
				if inner.Tool == "subagent" {
					used = true
				}
			}
		}
	}
	return hint, used
}

func TestDelegationHintOnlyWhenProactive(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		policy string
		want   bool
	}{{"", false}, {"off", false}, {"proactive", true}} {
		a, p := delegationAgent(t, tc.policy)
		if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "explore the repo"}}); err != nil {
			t.Fatal(err)
		}
		hint, _ := firstHintState(p.Request(0))
		if hint != tc.want {
			t.Errorf("policy %q: hint %v, want %v", tc.policy, hint, tc.want)
		}
	}
}

func TestDelegationHintFollowsRuntimeConfig(t *testing.T) {
	t.Parallel()
	a, p := delegationAgent(t, "off")
	a.Reconfigure(config.Config{Model: "m", SubagentPolicy: "proactive"}, p)
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "explore the repo"}}); err != nil {
		t.Fatal(err)
	}
	if hint, _ := firstHintState(p.Request(0)); !hint {
		t.Error("hint should follow a runtime policy change")
	}
}

func TestDelegationHintNeedsSubagentTool(t *testing.T) {
	t.Parallel()
	p := &llmtest.Provider{Reply: llmtest.Script(llmtest.Text("done"))}
	o := agentOptions(t, p, nopDisplay{})
	o.Config.SubagentPolicy = "proactive"
	a := New(o)
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "explore the repo"}}); err != nil {
		t.Fatal(err)
	}
	if hint, _ := firstHintState(p.Request(0)); hint {
		t.Error("hint leaked without the subagent function")
	}
}

func TestDelegationHintSkippedOnRepeatAndOptOut(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		last   llm.Message
		prompt string
	}{
		{"already delegated", llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: "subagent"}}}, "find things"},
		{"user opted out", llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "hi"}}}, "do it here, don't delegate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, p := delegationAgent(t, "proactive")
			a.conv.messages = []llm.Message{tc.last}
			if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: tc.prompt}}); err != nil {
				t.Fatal(err)
			}
			if hint, _ := firstHintState(p.Request(0)); hint {
				t.Error("hint leaked into the request")
			}
		})
	}
}

func lastUserHintCount(req llm.Request) int {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role != llm.RoleUser {
			continue
		}
		n := 0
		for _, b := range req.Messages[i].Blocks {
			if strings.Contains(b.Text, delegationOpen) {
				n++
			}
		}
		return n
	}
	return 0
}

func TestDelegationHintReturnsNextTurn(t *testing.T) {
	t.Parallel()
	a, p := delegationAgent(t, "proactive")
	a.SetSystem(SystemPrompt{Text: "base"})
	toolCall := llmtest.Call("c1", "subagent", map[string]string{"prompt": "search"})
	p.Reply = func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return toolCall, nil
		}
		return llmtest.Text("done"), nil
	}
	for _, prompt := range []string{"explore the repo", "check another area"} {
		if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: prompt}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := lastUserHintCount(p.Request(2)); got != 1 {
		t.Errorf("second turn hint count = %d, want 1", got)
	}
}

func TestDelegationHintRemovedAfterSubagentCall(t *testing.T) {
	t.Parallel()
	a, p := delegationAgent(t, "proactive")
	a.SetSystem(SystemPrompt{Text: "base"})
	toolCall := llmtest.Call("c1", "subagent", map[string]string{"prompt": "search"})
	p.Reply = func(_ context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return toolCall, nil
		}
		return llmtest.Text("done"), nil
	}
	if _, _, err := a.Turn(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "explore the repo"}}); err != nil {
		t.Fatal(err)
	}
	first, _ := firstHintState(p.Request(0))
	_, used := firstHintState(p.Request(1))
	hintCount := 0
	for _, m := range p.Request(1).Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, delegationOpen) {
				hintCount++
			}
		}
	}
	if !first || hintCount != 1 || !used {
		t.Errorf("hint should appear once and stop after delegation: first %v, used %v, count %d", first, used, hintCount)
	}
}
