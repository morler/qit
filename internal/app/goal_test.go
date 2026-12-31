package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morler/qit/internal/agent"
	"github.com/morler/qit/internal/config"
	"github.com/morler/qit/internal/llm"
	"github.com/morler/qit/internal/llm/llmtest"
	"github.com/morler/qit/internal/ui"
)

func TestGoalObjectiveAfterSlashPicker(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "m", Picker: "builtin"}, scripted())
	for _, c := range "goal" {
		r.editor.T.Keys <- ui.Key{Kind: ui.KeyRune, Rune: c}
	}
	r.editor.T.Keys <- ui.Key{Kind: ui.KeyEnter}
	if line, submit := r.slashPicker(); line != "/goal" || !submit {
		t.Fatalf("bare goal should submit: line %q, submit %v", line, submit)
	}

	const objective = "运行全部测试"
	for _, c := range "goal " + objective {
		r.editor.T.Keys <- ui.Key{Kind: ui.KeyRune, Rune: c}
	}
	r.editor.T.Keys <- ui.Key{Kind: ui.KeyEnter}
	r.editor.T.Keys <- ui.Key{Kind: ui.KeyEOF}
	draft, submit := r.slashPicker()
	if draft != "/goal " || submit {
		t.Fatalf("space should return to the editor: draft %q, submit %v", draft, submit)
	}
	line, err := r.editor.ReadLine("❯ ", draft)
	if err != nil {
		t.Fatal(err)
	}
	r.handleInput(line)
	if r.goal.objective != objective {
		t.Fatalf("objective = %q, want %q", r.goal.objective, objective)
	}
}

func TestGoalProgressAndStopConditions(t *testing.T) {
	for _, tc := range []struct {
		name, last, result string
		turns              int
	}{
		{"complete", "Tests passed.\nGOAL: DONE", "reported complete", 2},
		{"blocked", "May I publish the changes?\nGOAL: BLOCKED", "blocked", 2},
		{"unmarked", "The log mentions GOAL: CONTINUE", "no explicit goal status; stopped", 2},
		{"limit", "GOAL: CONTINUE", "turn limit reached", goalTurnLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := script(func(_ context.Context, n int, req llm.Request) (llm.Message, error) {
				last := req.Messages[len(req.Messages)-1].Text()
				if !strings.Contains(last, "User goal:\nverify the tests") || (n > 0) != strings.Contains(last, "Continue from the progress already made.") {
					t.Errorf("request %d: %q", n, last)
				}
				if n == 0 {
					return llmtest.Text("Inspected the tests.\nGOAL: CONTINUE"), nil
				}
				return llmtest.Text(tc.last), nil
			})
			r, out := testRepl(t, config.Config{Model: "m"}, p)
			r.handleInput("/goal")
			r.handleInput("/goal verify the tests")
			r.runGoal("", nil)
			r.handleInput("/goal")
			got := out.String()
			if len(p.Requests()) != tc.turns || r.goal.result != tc.result || r.goal.running() || !strings.Contains(got, "no goal;") || !strings.Contains(got, tc.last) || strings.Count(got, tc.result) != 2 {
				t.Fatalf("requests: %d; goal: %+v; output:\n%s", len(p.Requests()), r.goal, got)
			}
			r.handleInput("/clear")
			if r.goal.objective != "" {
				t.Fatalf("goal carried into new session: %+v", r.goal)
			}
		})
	}
}

func TestGoalCancelDuringContinuation(t *testing.T) {
	var r *repl
	p := script(func(ctx context.Context, n int, _ llm.Request) (llm.Message, error) {
		if n == 0 {
			return llmtest.Text("Set up the checks.\nGOAL: CONTINUE"), nil
		}
		r.editor.T.Keys <- ui.Key{Kind: ui.KeyPaste, Text: "/goal"}
		r.editor.T.Keys <- ui.Key{Kind: ui.KeyEnter}
		r.editor.T.Keys <- ui.Key{Kind: ui.KeyEsc}
		<-ctx.Done()
		return llm.Message{}, ctx.Err()
	})
	var out capture
	r, out = testRepl(t, config.Config{Model: "m"}, p)
	r.handleInput("/goal run checks")
	if draft := r.runGoal("", nil); draft != "" {
		t.Fatalf("status command queued as input: %q", draft)
	}
	if len(p.Requests()) != 2 || r.goal.result != "stopped by user" || strings.Count(out.String(), "goal: run checks · running · turn 2/") != 2 || r.cancelTurn() {
		t.Fatalf("requests: %d; goal: %+v; output:\n%s", len(p.Requests()), r.goal, out.String())
	}
}

func TestGoalPreservesDraftInsteadOfContinuing(t *testing.T) {
	p := scripted(llmtest.Text("GOAL: CONTINUE"))
	r, _ := testRepl(t, config.Config{Model: "m"}, p)
	r.handleInput("/goal run checks")
	draft := r.runGoal("wait, use another test", nil)
	if len(p.Requests()) != 1 || draft != "wait, use another test" || r.goal.result != "stopped for your draft" {
		t.Fatalf("requests: %d; goal: %+v; draft: %q", len(p.Requests()), r.goal, draft)
	}
}

func TestGoalUsesCurrentModeAndTurnLimit(t *testing.T) {
	p := scripted(runCall("write", `return await write("forbidden.txt", "no")`))
	r, out := testRepl(t, config.Config{Model: "m", MaxRounds: 1}, p)
	r.agent.SetMode(config.ModeReadOnly)
	r.handleInput("/goal test the boundary")
	r.runGoal("", nil)
	got := out.String()
	if len(p.Requests()) != 1 || r.goal.result != "turn failed" || !strings.Contains(got, "read-only") || !strings.Contains(got, "max_rounds") {
		t.Fatalf("requests: %d; goal: %+v; output:\n%s", len(p.Requests()), r.goal, got)
	}
}

func TestGoalRespectsToolConfirmationHook(t *testing.T) {
	p := script(func(_ context.Context, n int, req llm.Request) (llm.Message, error) {
		if n == 0 {
			return runCall("write", `return await write("needs-approval.txt", "no")`), nil
		}
		if res := lastResult(t, req); !strings.Contains(res.Text, "a hook asked for confirmation") {
			t.Errorf("tool result: %+v", res)
		}
		return llmtest.Text("Writing needs approval.\nGOAL: BLOCKED"), nil
	})
	r, _ := testRepl(t, config.Config{Model: "m"}, p)
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"hooks":{"PreToolUse":[{"matcher":"Write","hooks":[{"type":"command","command":"echo '{\"hookSpecificOutput\":{\"permissionDecision\":\"ask\"}}'"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := agent.ParseHookFiles([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	r.hooks = agent.NewHooks(dir, parsed)
	r.hooks.Attach(r.agent)
	r.agent.SetHooks(r.hooks.PreToolUse, r.hooks.PostToolUse, r.hooks.Stop)
	r.handleInput("/goal write a file")
	r.runGoal("", nil)
	if _, err := os.Stat(filepath.Join(r.agent.Cwd(), "needs-approval.txt")); !os.IsNotExist(err) {
		t.Fatalf("hook did not prevent write: %v", err)
	}
	if len(p.Requests()) != 2 || r.goal.result != "blocked" {
		t.Fatalf("requests: %d; goal: %+v", len(p.Requests()), r.goal)
	}
}
