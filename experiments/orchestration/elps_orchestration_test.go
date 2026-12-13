package orchestration

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/luthersystems/elps/lisp"
)

func newELPSGroup(t *testing.T, host *MockSession, steps int64) *ELPSOrchestration {
	t.Helper()
	group, err := NewELPSOrchestration(host, steps)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func elpsLiteral(v any) string {
	switch x := v.(type) {
	case nil:
		return "()"
	case bool:
		return strconv.FormatBool(x)
	case string:
		return strconv.Quote(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := []string{"vector"}
		for _, item := range x {
			parts = append(parts, elpsLiteral(item))
		}
		return "(" + strings.Join(parts, " ") + ")"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := []string{"sorted-map"}
		for _, k := range keys {
			parts = append(parts, strconv.Quote(k), elpsLiteral(x[k]))
		}
		return "(" + strings.Join(parts, " ") + ")"
	default:
		panic(fmt.Sprintf("unsupported fixture value %T", v))
	}
}

func elpsContractSource(tc contractCase) string {
	if tc.Mode == "call" {
		req := tc.Requests[0]
		return fmt.Sprintf("(vector (call %q %s))", req.Tool, elpsLiteral(req.Args))
	}
	tasks := []string{"vector"}
	for _, req := range tc.Requests {
		task := "()"
		if req != nil {
			task = fmt.Sprintf("(task %q %s)", req.Tool, elpsLiteral(req.Args))
		}
		tasks = append(tasks, task)
	}
	seq := "(" + strings.Join(tasks, " ") + ")"
	if tc.Mode == "task" {
		return seq + " (vector)"
	}
	return "(run-all " + seq + ")"
}

func TestELPSSharedContract(t *testing.T) {
	t.Parallel()
	testSharedContract(t, func(t *testing.T, host *MockSession) contractEval {
		return newELPSGroup(t, host, 100000).Eval
	}, elpsContractSource, func(tool string, values map[string]string) string {
		return fmt.Sprintf("(call %q (sorted-map %q %s))", tool, "value", values["elps"])
	})
}

func TestELPSSelectTasksAcrossCells(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{})
	group := newELPSGroup(t, host, 100000)
	_, err := group.Eval(t.Context(), "prepare", `
 (set 'args (sorted-map "value" "original"))
 (set 'names (vector "echo" "mark" "fail"))
 (set 'jobs (map 'vector (lambda (name)
   (task name (cond ((equal? name "echo") args)
                    ((equal? name "mark") (sorted-map "id" "never"))
                    (true (sorted-map "reason" "expected"))))) names))
 (assoc! args "value" "edited")
 ()`)
	if err != nil {
		t.Fatal(err)
	}
	assertContractTrace(t, host, nil, nil)
	got, err := group.Eval(t.Context(), "execute", `
 (set 'selected (select 'list (lambda (i) (not (equal? (nth names i) "mark"))) (vector 0 1 2)))
 (run-all (map 'list (lambda (i) (nth jobs i)) selected))`)
	want := []any{
		map[string]any{"ok": true, "value": "original"},
		map[string]any{"ok": false, "error": map[string]any{"code": "tool-failure", "message": "expected"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("results = %#v, err = %v; want %#v", got, err, want)
	}
	assertContractTrace(t, host, []int{0, 1}, nil)
	var calls []TraceEvent
	for _, event := range host.Trace() {
		if event.Kind == "submit" {
			calls = append(calls, event)
		}
	}
	if len(calls) != 2 || calls[0].Cell != "execute" || calls[1].Cell != "execute" || calls[0].Tool != "echo" || calls[1].Tool != "fail" || !reflect.DeepEqual(calls[0].Args, map[string]any{"value": "original"}) || !reflect.DeepEqual(calls[1].Args, map[string]any{"reason": "expected"}) {
		t.Fatalf("unexpected submissions: %+v", calls)
	}
}

func TestELPSCallLimitAndDuplicateTask(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Calls: 2})
	group := newELPSGroup(t, host, 100000)
	_, err := group.Eval(t.Context(), "prepare", `(set 'same (task "mark" (sorted-map "id" "again"))) ()`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := group.Eval(t.Context(), "over-budget", `(call "echo" (sorted-map "value" 0)) (run-all (list same same))`)
	assertContractProtocolError(t, got, err, "call-limit")
	assertContractTrace(t, host, []int{0}, nil)
	got, err = group.Eval(t.Context(), "next", `(run-all (list same same))`)
	item := map[string]any{"ok": true, "value": "again"}
	if err != nil || !reflect.DeepEqual(got, []any{item, item}) {
		t.Fatalf("result = %#v, err = %v", got, err)
	}
	assertContractTrace(t, host, []int{0, 0, 1}, []string{"again", "again"})
	got, err = group.Eval(t.Context(), "handled", `
		(vector (call "echo" (sorted-map "value" 0))
		        (handler-bind ((call-limit (lambda (condition message) "limited")))
		          (run-all (list same same)))
		        (call "echo" (sorted-map "value" 1)))`)
	want := []any{map[string]any{"ok": true, "value": float64(0)}, "limited", map[string]any{"ok": true, "value": float64(1)}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %#v, err = %v; want %#v", got, err, want)
	}
	assertContractTrace(t, host, []int{0, 0, 0, 0, 1}, []string{"again", "again"})
	var submitted []any
	for _, event := range host.Trace() {
		if event.Cell == "handled" && event.Kind == "submit" && event.Tool == "echo" {
			submitted = append(submitted, event.Args["value"])
		}
	}
	if !reflect.DeepEqual(submitted, []any{float64(0), float64(1)}) {
		t.Fatalf("handled cell echo submissions = %#v", submitted)
	}
}

func TestELPSRejectsForeignDescription(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{})
	a, b := newELPSGroup(t, host, 100000), newELPSGroup(t, host, 100000)
	task := eval(t, a.sess, `(task "mark" (sorted-map "id" "never"))`)
	if err := lisp.GoError(b.sess.env.PutGlobal(lisp.Symbol("foreign-task"), task)); err != nil {
		t.Fatal(err)
	}
	got, err := b.Eval(t.Context(), "foreign", `(run-all (list foreign-task))`)
	assertContractProtocolError(t, got, err, "invalid-request")
	assertContractTrace(t, host, nil, nil)
}

func TestELPSInvalidValuesAndRequests(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{})
	group := newELPSGroup(t, host, 100000)
	for _, src := range []string{
		`(call)`, `(task "echo")`, `(run-all)`, `(run-all () ())`, `(call 'echo (sorted-map))`, `(task "" (sorted-map))`,
		`(call "echo" (sorted-map 'value true))`,
		`(run-all (vector (task "mark" (sorted-map "id" "never")) (sorted-map "tool" "mark" "args" (sorted-map "id" "forged"))))`,
		`(call "echo" (sorted-map "value" (list 1)))`,
		`(call "echo" (sorted-map "value" 'true))`,
		`(call "echo" (sorted-map "value" (/ 1.0 0.0)))`,
		`(call "echo" (sorted-map "value" "\xff"))`,
		"(call \"echo\" (sorted-map \"value\" \"\xff\"))",
		`(call "echo" (sorted-map "value" 9007199254740992.0))`,
		`(let ((obj (sorted-map))) (assoc! obj "cycle" obj) (call "echo" obj))`,
	} {
		t.Run(src, func(t *testing.T) {
			got, err := group.Eval(t.Context(), "invalid", src)
			assertContractProtocolError(t, got, err, "invalid-request")
		})
	}
	assertContractTrace(t, host, nil, nil)
}

func TestELPSCancelledWorkerDoesNotResumeLisp(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Parallel: 1})
	group := newELPSGroup(t, host, 100000)
	entered, release := make(chan struct{}), make(chan struct{})
	seenCancel := make(chan error, 1)
	host.after = func(ctx context.Context, cell string, _ int) {
		if cell == "old" {
			close(entered)
			<-ctx.Done()
			seenCancel <- context.Cause(ctx)
			select {
			case <-release:
			case <-t.Context().Done():
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		value any
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := group.Eval(ctx, "old", `
   (set 'state "before")
   (run-all (vector (task "mark" (sorted-map "id" "once")) (task "mark" (sorted-map "id" "never"))))
   (set! state "old resumed")`)
		done <- outcome{v, err}
	}()
	select {
	case <-entered:
	case got := <-done:
		t.Fatalf("cell exited before reaching worker: %+v", got)
	}
	cancel()
	if got := <-done; got.value != nil || !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled cell = %+v", got)
	}
	if err := <-seenCancel; !errors.Is(err, context.Canceled) || len(host.slots) != 1 {
		t.Fatalf("worker cause = %v, slots = %d", err, len(host.slots))
	}
	if got, err := group.Eval(t.Context(), "while-blocked", `(if (equal? state "before") (progn (set! state "new cell") state) state)`); err != nil || got != "new cell" {
		t.Fatalf("cell while old worker is blocked = %#v, %v", got, err)
	}
	close(release)
	got, err := group.Eval(t.Context(), "new", `(call "echo" (sorted-map "value" state))`)
	if err != nil || !reflect.DeepEqual(got, map[string]any{"ok": true, "value": "new cell"}) {
		t.Fatalf("new cell = %#v, %v", got, err)
	}
	var old []string
	for _, event := range host.Trace() {
		if event.Cell == "old" {
			old = append(old, event.Kind)
			if event.Kind != "submit" && event.Index != 0 {
				t.Fatalf("queued call ran: %+v", event)
			}
		}
	}
	if !slices.Equal(old, []string{"submit", "submit", "start", "dropped"}) || !slices.Equal(host.Marks(), []string{"once"}) {
		t.Fatalf("old trace = %v, marks = %v", old, host.Marks())
	}
}

func TestELPSNumericRoundTrip(t *testing.T) {
	t.Parallel()
	group := newELPSGroup(t, mockHost(t, MockLimits{}), 100000)
	got, err := group.Eval(t.Context(), "numbers", `(get (call "echo" (sorted-map "value" (vector -0.0 9007199254740991.0 -9007199254740991.0 0.10000000000000001))) "value")`)
	want := []any{float64(0), float64(9007199254740991), float64(-9007199254740991), 0.1}
	if err != nil || !reflect.DeepEqual(got, want) || math.Signbit(got.([]any)[0].(float64)) {
		t.Fatalf("numbers = %#v, err = %v", got, err)
	}
	got, err = group.Eval(t.Context(), "lisp-types", `
		(let ((values (get (call "echo" (sorted-map "value" (vector 42.0 0.1))) "value")))
		  (vector (type? 'int (nth values 0)) (type? 'float (nth values 1))))`)
	if err != nil || !reflect.DeepEqual(got, []any{true, true}) {
		t.Fatalf("Lisp numeric types = %#v, err = %v", got, err)
	}
}

func TestELPSGroupRunErrors(t *testing.T) {
	t.Parallel()
	group := newELPSGroup(t, mockHost(t, MockLimits{}), 50)
	got, err := group.Eval(t.Context(), "steps", "(dotimes (i 2000000000))")
	var ev *lisp.ErrorVal
	if got != nil || !errors.As(err, &ev) || ev.Condition() != lisp.CondStepLimitExceeded {
		t.Fatalf("steps = %#v, %v", got, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	got, err = group.Eval(ctx, "deadline", "(+ 1 2)")
	if got != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline = %#v, %v", got, err)
	}
	got, err = group.Eval(t.Context(), "recovered", "(+ 1 2)")
	if err != nil || got != float64(3) {
		t.Fatalf("next cell = %#v, %v", got, err)
	}
}
