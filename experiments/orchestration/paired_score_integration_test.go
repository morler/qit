package orchestration

import (
	"context"
	"errors"
	"testing"
	"time"
)

type pairedEvaluator interface {
	Eval(context.Context, string, string) (any, error)
}

func newPairedEvaluator(t *testing.T, group string) (pairedEvaluator, *MockSession) {
	t.Helper()
	host := mockHost(t, MockLimits{})
	if group == "C" {
		eval, err := NewELPSOrchestration(host, 1000000)
		if err != nil {
			t.Fatal(err)
		}
		return eval, host
	}
	if group == "A" {
		return newJSGroup(t, JSBaseline, host), host
	}
	return newJSGroup(t, JSPrimitives, host), host
}

func TestPairedBatchIntegration(t *testing.T) {
	t.Parallel()
	sources := map[string]string{
		"A": `const v = await Promise.all([echo({value:42}), fail({reason:"expected"}).catch(e => e.name === "ToolError" ? null : e.name)]);
return JSON.stringify(v);`,
		"B": `const v = await runAll([task("echo", {value:42}), task("fail", {reason:"expected"})]);
return v.map(r => r.ok ? r.value : null);`,
		"C": `(let ((r (run-all (vector (task "echo" (sorted-map "value" 42)) (task "fail" (sorted-map "reason" "expected"))))))
  (vector (get (nth r 0) "value") (if (get (nth r 1) "ok") "unexpected" ())))`,
	}
	task := pairedTask{Cells: []pairedCell{{ID: "batch", Status: "ok", Output: []byte(`[42,null]`), Waves: [][]pairedCall{{
		{Tool: "echo", Args: map[string]any{"value": float64(42)}, Status: "ok", Value: []byte(`42`)},
		{Tool: "fail", Args: map[string]any{"reason": "expected"}, Status: "tool-failure"},
	}}}}}
	for group, source := range sources {
		t.Run(group, func(t *testing.T) {
			t.Parallel()
			eval, host := newPairedEvaluator(t, group)
			v, err := eval.Eval(t.Context(), "batch", source)
			if err != nil {
				t.Fatal(err)
			}
			got := []pairedOutcome{{Cell: "batch", Status: "ok", Value: v}}
			if score := scorePaired(task, group, host.id, got, host.Trace(), host.Marks()); !score.passed() {
				t.Fatalf("score=%+v value=%#v trace=%+v", score, v, host.Trace())
			}
		})
	}
}

func TestPairedCancelIntegration(t *testing.T) {
	t.Parallel()
	sources := map[string][2]string{
		"A": {`let checkpoint = "ready"; return JSON.stringify(await echo({value:"probe"}));`, `return JSON.stringify(await echo({value:checkpoint}));`},
		"B": {`let checkpoint = "ready"; return (await call("echo", {value:"probe"})).value;`, `return (await call("echo", {value:checkpoint})).value;`},
		"C": {`(set 'checkpoint "ready") (get (call "echo" (sorted-map "value" "probe")) "value")`, `(get (call "echo" (sorted-map "value" checkpoint)) "value")`},
	}
	task := pairedTask{Cells: []pairedCell{
		{ID: "probe", Status: "cancelled", CancelOnStart: true, Waves: [][]pairedCall{{{Tool: "echo", Args: map[string]any{"value": "probe"}, Status: "dropped"}}}},
		{ID: "recovery", Status: "ok", Output: []byte(`"ready"`), Waves: [][]pairedCall{{{Tool: "echo", Args: map[string]any{"value": "ready"}, Status: "ok", Value: []byte(`"ready"`)}}}},
	}}
	for group, source := range sources {
		t.Run(group, func(t *testing.T) {
			t.Parallel()
			eval, host := newPairedEvaluator(t, group)
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			probe, cancel := context.WithCancel(ctx)
			defer cancel()
			host.before = func(_ context.Context, cell string, _ int) {
				if cell == "probe" {
					cancel()
				}
			}
			v, err := eval.Eval(probe, "probe", source[0])
			if v != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("probe got %#v, %v", v, err)
			}
			got := []pairedOutcome{{Cell: "probe", Status: "cancelled"}}
			v, err = eval.Eval(ctx, "recovery", source[1])
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, pairedOutcome{Cell: "recovery", Status: "ok", Value: v})
			trace := host.Trace()
			if score := scorePaired(task, group, host.id, got, trace, host.Marks()); !score.passed() {
				t.Fatalf("score=%+v value=%#v trace=%+v", score, v, trace)
			}
			got[0].Status = "timeout"
			if score := scorePaired(task, group, host.id, got, trace, host.Marks()); score.OutputOK {
				t.Fatal("timeout matched the planned cancellation")
			}
			got[0].Status = "cancelled"
			for i := range trace {
				if trace[i].Kind == "dropped" {
					trace[i].Kind = "finish"
					trace[i].Result = &Result{Value: "probe"}
				}
			}
			if score := scorePaired(task, group, host.id, got, trace, host.Marks()); score.TraceOK {
				t.Fatal("completed probe matched the planned cancellation")
			}
		})
	}
}

func TestPairedELPSTextOperations(t *testing.T) {
	t.Parallel()
	eval, _ := newPairedEvaluator(t, "C")
	v, err := eval.Eval(t.Context(), "text", `
(let* ((s "  Hello   World  ") (out "") (space false))
  (dotimes (i (length s))
    (let ((ch (slice 'string s i (+ i 1))))
      (if (equal? ch " ")
        (set! space (not (equal? out "")))
        (progn
          (set! out (concat 'string out (if space " " "") ch))
          (set! space false)))))
  (get (call "echo" (sorted-map "value" out)) "value"))`)
	if err != nil || v != "Hello World" {
		t.Fatalf("text operations got %#v, %v", v, err)
	}
}
