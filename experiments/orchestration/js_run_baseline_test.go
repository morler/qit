package orchestration

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestJSBaselineRunContract(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Calls: 3, Parallel: 1})
	group := newJSGroup(t, JSBaseline, host)
	got, err := group.Eval(t.Context(), "first", `
 let state = "retained";
 await sleep(0);
 const values = await Promise.all([echo({value:null}), echo(42)]);
 try { await fail({reason:"expected"}); } catch(e) { values.push(e.name, e.message); }
 try { await mark({id:"over budget"}); } catch(e) { values.push(e.name, e.message); }
 return JSON.stringify(values);
 `)
	text, ok := got.(string)
	if err != nil || !ok {
		t.Fatalf("result = %#v, %v", got, err)
	}
	line, _, _ := strings.Cut(text, "\n")
	var values []any
	if err := json.Unmarshal([]byte(line), &values); err != nil {
		t.Fatal(err)
	}
	want := []any{nil, float64(42), "ToolError", "tool-failure: expected", "ToolError", "call-limit: cell call budget exceeded"}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("result = %#v; want %#v", values, want)
	}
	assertContractTrace(t, host, []int{0, 0, 0}, nil)
	if got, err := group.Eval(t.Context(), "second", `return await mark({id:state})`); err != nil || got != "retained" {
		t.Fatalf("second result = %#v, %v", got, err)
	}
	if !slices.Equal(host.Marks(), []string{"retained"}) {
		t.Fatalf("marks = %v", host.Marks())
	}
	freshHost := mockHost(t, MockLimits{})
	if got, err := newJSGroup(t, JSBaseline, freshHost).Eval(t.Context(), "fresh", `return typeof state`); err != nil || got != "undefined" {
		t.Fatalf("fresh result = %#v, %v", got, err)
	}
	assertContractTrace(t, freshHost, nil, nil)
}

func TestJSBaselineParallelUsesMockGate(t *testing.T) {
	t.Parallel()
	host := mockHost(t, MockLimits{Parallel: 2})
	group := newJSGroup(t, JSBaseline, host)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}, 3), make(chan struct{})
	host.before = func(ctx context.Context, _ string, _ int) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	type outcome struct {
		value any
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := group.Eval(ctx, "parallel", `return JSON.stringify(await Promise.all([echo(1),echo(2),echo(3)]))`)
		done <- outcome{v, err}
	}()
	for range 2 {
		select {
		case <-started:
		case got := <-done:
			t.Fatalf("cell exited early: %+v", got)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if got := len(host.slots); got != 2 {
		t.Fatalf("occupied slots = %d; want 2", got)
	}
	close(release)
	select {
	case got := <-done:
		if got.err != nil || got.value != "[1,2,3]" {
			t.Fatalf("cell = %+v", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertContractTrace(t, host, []int{0, 0, 0}, nil)
}
