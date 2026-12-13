package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/jsvm"
)

func newJSGroup(t *testing.T, group JSGroup, host *MockSession) *JSOrchestration {
	t.Helper()
	s, err := NewJSOrchestration(group, host)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func jsContractSource(tc contractCase) string {
	var tasks []string
	for _, req := range tc.Requests {
		if req == nil {
			tasks = append(tasks, "null")
			continue
		}
		args, err := json.Marshal(req.Args)
		if err != nil {
			panic(err)
		}
		if tc.Mode == "call" {
			return fmt.Sprintf("return [await call(%q, %s)]", req.Tool, args)
		}
		tasks = append(tasks, fmt.Sprintf("task(%q, %s)", req.Tool, args))
	}
	seq := "[" + strings.Join(tasks, ", ") + "]"
	if tc.Mode == "task" {
		return seq + "; return []"
	}
	return "return await runAll(" + seq + ")"
}

func TestJSPrimitivesSharedContract(t *testing.T) {
	t.Parallel()
	testSharedContract(t, func(t *testing.T, host *MockSession) contractEval {
		return newJSGroup(t, JSPrimitives, host).Eval
	}, jsContractSource, func(tool string, values map[string]string) string {
		return fmt.Sprintf("return await call(%q, {value: (%s)})", tool, values["jsvm"])
	})
}

func TestJSPrimitivesPersistentTasksAndAtomicBudget(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Calls: 2})
	group := newJSGroup(t, JSPrimitives, host)
	_, err := group.Eval(t.Context(), "prepare", `
 const args = {value: "original"};
 const rows = [true, false, true];
 const jobs = [task("echo", args), task("mark", {id: "never"}), task("mark", {id: "yes"})];
 args.value = "changed";
 `)
	if err != nil {
		t.Fatal(err)
	}
	assertContractTrace(t, host, nil, nil)
	got, err := group.Eval(t.Context(), "execute", `
 try { await runAll(jobs); throw Error("expected call-limit"); }
 catch (e) { if (e.code !== "call-limit") throw e; }
 return await runAll(jobs.filter((_, i) => rows[i]));
 `)
	want := []any{map[string]any{"ok": true, "value": "original"}, map[string]any{"ok": true, "value": "yes"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %#v, %v; want %#v", got, err, want)
	}
	assertContractTrace(t, host, []int{0, 1}, []string{"yes"})
	var submits []TraceEvent
	for _, event := range host.Trace() {
		if event.Kind == "submit" {
			submits = append(submits, event)
		}
	}
	if len(submits) != 2 || submits[0].Cell != "execute" || submits[1].Cell != "execute" ||
		submits[0].Tool != "echo" || !reflect.DeepEqual(submits[0].Args, map[string]any{"value": "original"}) ||
		submits[1].Tool != "mark" || !reflect.DeepEqual(submits[1].Args, map[string]any{"id": "yes"}) {
		t.Fatalf("submissions = %+v", submits)
	}
	freshHost := mockHost(t, MockLimits{})
	fresh := newJSGroup(t, JSPrimitives, freshHost)
	if got, err := fresh.Eval(t.Context(), "fresh", `return typeof jobs`); err != nil || got != "undefined" {
		t.Fatalf("fresh cell = %#v, %v", got, err)
	}
	assertContractTrace(t, freshHost, nil, nil)
}

func TestJSPrimitivesRejectsInvalidHandles(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{})
	first, second := newJSPrimitives(host), newJSPrimitives(host)
	v, err := first.vm.RunCell("create", `return task("mark", {id: "never"})`)
	if err != nil {
		t.Fatal(err)
	}
	second.vm.SetFunc("foreign", func(*jsvm.VM, []jsvm.Value) (jsvm.Value, error) { return v, nil })
	for _, src := range []string{
		`return await runAll([foreign()])`,
		`return await runAll([task("mark", {id:"never"}), {tool:"mark", args:{id:"forged"}}])`,
		`return await runAll([,task("mark", {id:"never"})])`,
		`const a = []; a.other = true; return await runAll(a)`,
		`return await call("echo", {value:task("mark", {id:"never"})})`,
	} {
		got, err := second.eval(t.Context(), "invalid", src)
		assertContractProtocolError(t, got, err, "invalid-request")
	}
	assertContractTrace(t, host, nil, nil)
}

func TestJSCancelledWorkerDoesNotResumeCell(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		group             JSGroup
		old, check, probe string
	}{
		{JSBaseline, `let state = "before"; await mark({id:"once"}); state = "old resumed";`,
			`state = state === "before" ? "new cell" : state; return state`, `return await echo({value:state})`},
		{JSPrimitives, `let state = "before"; await runAll([task("mark", {id:"once"}),task("mark",{id:"never"})]); state = "old resumed";`,
			`state = state === "before" ? "new cell" : state; return state`, `return (await call("echo", {value:state})).value`},
	} {
		t.Run(string(tc.group), func(t *testing.T) {
			t.Parallel()
			host := mockHost(t, MockLimits{Parallel: 1})
			group := newJSGroup(t, tc.group, host)
			wait, finish := context.WithTimeout(t.Context(), 5*time.Second)
			defer finish()
			entered, release := make(chan struct{}), make(chan struct{})
			seenCancel := make(chan error, 1)
			host.after = func(ctx context.Context, cell string, _ int) {
				if cell != "old" {
					return
				}
				close(entered)
				<-ctx.Done()
				seenCancel <- context.Cause(ctx)
				select {
				case <-release:
				case <-wait.Done():
				}
			}
			ctx, cancel := context.WithCancel(wait)
			defer cancel()
			type outcome struct {
				value any
				err   error
			}
			done := make(chan outcome, 1)
			go func() { v, err := group.Eval(ctx, "old", tc.old); done <- outcome{v, err} }()
			select {
			case <-entered:
			case got := <-done:
				t.Fatalf("old cell exited early: %+v", got)
			case <-wait.Done():
				t.Fatal(wait.Err())
			}
			cancel()
			select {
			case got := <-done:
				if got.value != nil || !errors.Is(got.err, context.Canceled) {
					t.Fatalf("old cell = %+v", got)
				}
			case <-wait.Done():
				t.Fatal(wait.Err())
			}
			select {
			case err := <-seenCancel:
				if !errors.Is(err, context.Canceled) || len(host.slots) != 1 {
					t.Fatalf("worker cause = %v, slots = %d", err, len(host.slots))
				}
			case <-wait.Done():
				t.Fatal(wait.Err())
			}
			check := func(id, src string) {
				t.Helper()
				got, err := group.Eval(wait, id, src)
				if err != nil || got != "new cell" {
					t.Fatalf("cell %s = %#v, %v", id, got, err)
				}
			}
			check("while-blocked", tc.check)
			close(release)
			check("next", tc.probe)
			var old []string
			for _, event := range host.Trace() {
				if event.Cell != "old" {
					continue
				}
				old = append(old, event.Kind)
				if event.Kind != "submit" && event.Index != 0 {
					t.Fatalf("queued call ran: %+v", event)
				}
			}
			want := []string{"submit", "start", "dropped"}
			if tc.group == JSPrimitives {
				want = []string{"submit", "submit", "start", "dropped"}
			}
			if !slices.Equal(old, want) || !slices.Equal(host.Marks(), []string{"once"}) {
				t.Fatalf("old trace = %v, marks = %v", old, host.Marks())
			}
		})
	}
}

func TestJSPrimitivesOutputAndErrors(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{})
	group := newJSGroup(t, JSPrimitives, host)
	got, err := group.Eval(t.Context(), "result", `
  Object.prototype.then = resolve => resolve("not an envelope");
  const result = await call("echo", {value: Object.create(null)});
  delete Object.prototype.then;
  return result;
 `)
	if want := (map[string]any{"ok": true, "value": map[string]any{}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("result = %#v, %v", got, err)
	}
	got, err = group.Eval(t.Context(), "script-error", `throw {name:"call-limit", message:"forged"}`)
	var p *ProtocolError
	if got != nil || err == nil || errors.As(err, &p) {
		t.Fatalf("script error = %#v, %v", got, err)
	}
	got, err = group.Eval(t.Context(), "invalid-output", `return {x: undefined}`)
	assertContractProtocolError(t, got, err, "invalid-request")
}

func TestJSBatchCancelsUndeliveredCompletion(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host := mockHost(t, MockLimits{Parallel: 1})
	cell := host.NewCell(ctx, "old")
	d, err := host.Task("mark", map[string]any{"id": "done"})
	if err != nil {
		t.Fatal(err)
	}
	calls, err := cell.prepareBatch([]*Description{d})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	host.before = func(ctx context.Context, id string, _ int) {
		if id == "old" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	blocked, exited := make(chan jsBatch), make(chan struct{})
	go func() { runJSBatch(cell, calls, 1, blocked); close(exited) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(release)
	probe := host.NewCell(ctx, "probe")
	if _, err := probe.Call("echo", map[string]any{"value": nil}); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-exited
	var old []string
	for _, e := range host.Trace() {
		if e.Cell == "old" {
			old = append(old, e.Kind)
		}
	}
	if !slices.Equal(old, []string{"submit", "start", "finish", "dropped"}) {
		t.Fatalf("old trace = %v", old)
	}
}

func TestJSAdapterRejectsInvalidSourceAndExpiredContext(t *testing.T) {
	t.Parallel()
	for _, kind := range []JSGroup{JSBaseline, JSPrimitives} {
		host := mockHost(t, MockLimits{})
		group := newJSGroup(t, kind, host)
		got, err := group.Eval(t.Context(), "invalid-utf8", "\xff")
		assertContractProtocolError(t, got, err, "invalid-request")
		ctx, cancel := context.WithTimeout(t.Context(), 0)
		got, err = group.Eval(ctx, "expired", "return 1")
		cancel()
		if got != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s expired cell = %#v, %v", kind, got, err)
		}
		assertContractTrace(t, host, nil, nil)
	}
}

func TestJSPrimitivesCallSubmitsWithoutAwait(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Calls: 1})
	group := newJSGroup(t, JSPrimitives, host)
	got, err := group.Eval(t.Context(), "first", `
  call("mark", {id:"started"});
  try { call("mark", {id:"over"}); } catch(e) { return e.code; }
 `)
	if err != nil || got != "call-limit" {
		t.Fatalf("cell = %#v, %v", got, err)
	}
	assertContractTrace(t, host, []int{0}, []string{"started"})
}
