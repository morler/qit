package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"
)

func mockHost(t *testing.T, limits MockLimits) *MockSession {
	t.Helper()
	s, err := NewMockSession(t.Name(), limits)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mockTask(t *testing.T, s *MockSession, tool string, args any) *Description {
	t.Helper()
	d, err := s.Task(tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMockContract(t *testing.T) {
	t.Parallel()
	var fixture struct {
		Cases []struct {
			Name, Mode, Error string
			Limits            MockLimits
			Requests          []*struct {
				Tool string
				Args any
			}
			Results []map[string]any
			Started []int
			Marks   []string
		}
	}
	data, err := os.ReadFile("testdata/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			s := mockHost(t, tc.Limits)
			c := s.NewCell(t.Context(), "fixture")
			var err error
			var results []Result
			switch tc.Mode {
			case "call":
				req := tc.Requests[0]
				var r Result
				r, err = c.Call(req.Tool, req.Args)
				if err == nil {
					results = []Result{r}
				}
			case "task", "run-all":
				tasks := make([]*Description, len(tc.Requests))
				for i, req := range tc.Requests {
					if req != nil {
						tasks[i] = mockTask(t, s, req.Tool, req.Args)
					}
				}
				results = []Result{}
				if tc.Mode == "run-all" {
					results, err = c.RunAll(tasks)
				}
			default:
				t.Fatalf("unknown mode %q", tc.Mode)
			}
			if tc.Error != "" {
				var pe *ProtocolError
				if !errors.As(err, &pe) || pe.Code != tc.Error || results != nil {
					t.Fatalf("results = %+v, error = %v; want %s", results, err, tc.Error)
				}
			} else if err != nil || results == nil || len(results) != len(tc.Results) {
				t.Fatalf("results = %+v, error = %v; want %v", results, err, tc.Results)
			}
			for i, r := range results {
				data, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				var got map[string]any
				if err := json.Unmarshal(data, &got); err != nil {
					t.Fatal(err)
				}
				want := tc.Results[i]
				if wantErr, ok := want["error"].(map[string]any); ok && wantErr["message"] == nil {
					if gotErr, ok := got["error"].(map[string]any); ok {
						delete(gotErr, "message")
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("result %d = %v; want %v", i, got, want)
				}
			}
			var started []int
			for _, event := range s.Trace() {
				if event.Kind == "start" {
					started = append(started, event.Index)
				}
			}
			slices.Sort(started)
			if !slices.Equal(started, tc.Started) || !slices.Equal(s.Marks(), tc.Marks) {
				t.Fatalf("started = %v, marks = %v; want %v, %v", started, s.Marks(), tc.Started, tc.Marks)
			}
			if len(tc.Started) == 0 && len(s.Trace()) != 0 {
				t.Fatal("validation or construction left a trace")
			}
		})
	}
}

func TestMockDescriptionSnapshots(t *testing.T) {
	t.Parallel()
	s := mockHost(t, MockLimits{Calls: 1})
	value := []any{"original"}
	d := mockTask(t, s, "echo", map[string]any{"value": []any{value, value}})
	value[0] = "mutated input"
	d.Args()["value"].([]any)[0].([]any)[0] = "mutated accessor"
	other := mockHost(t, MockLimits{})
	if _, err := other.NewCell(t.Context(), "foreign").RunAll([]*Description{d}); err == nil || len(other.Trace()) != 0 {
		t.Fatalf("foreign description accepted: %v", err)
	}
	for _, id := range []string{"one", "two"} {
		c := s.NewCell(t.Context(), id)
		r, err := c.RunAll([]*Description{d})
		want := []any{[]any{"original"}, []any{"original"}}
		if err != nil || !reflect.DeepEqual(r[0].Value, want) {
			t.Fatalf("cell %s: results = %+v, err = %v", id, r, err)
		}
		r[0].Value.([]any)[0].([]any)[0] = "mutated result"
		if _, err := c.RunAll([]*Description{d}); err == nil {
			t.Fatal("cell budget was not debited")
		}
	}
	trace := s.Trace()
	trace[0].Args["value"] = nil
	trace[2].Result.Value.([]any)[0] = "mutated trace"
	if got := s.Trace()[2].Result.Value.([]any)[0]; !reflect.DeepEqual(got, []any{"original"}) {
		t.Fatalf("trace result was aliased: %v", got)
	}
	if len(trace) != 6 || trace[0].Session != t.Name() || trace[0].Cell != "one" || trace[3].Cell != "two" || trace[0].ID == trace[3].ID {
		t.Fatalf("unexpected trace identities: %+v", trace)
	}
}

func TestMockRejectsNonJSONValues(t *testing.T) {
	t.Parallel()
	s := mockHost(t, MockLimits{})
	obj := map[string]any{}
	obj["self"] = obj
	arr := make([]any, 1)
	arr[0] = arr
	for _, v := range []any{obj, arr, math.NaN(), math.Inf(1), "\xff", map[string]any{"\xff": nil}, func() {}, []byte{1}} {
		var pe *ProtocolError
		_, err := s.Task("echo", map[string]any{"value": v})
		if !errors.As(err, &pe) || pe.Code != "invalid-request" {
			t.Errorf("value of type %T: got %v", v, err)
		}
	}
	r, err := s.NewCell(t.Context(), "zero").Call("echo", map[string]any{"value": math.Copysign(0, -1)})
	if err != nil || math.Signbit(r.Value.(float64)) {
		t.Fatalf("negative zero not normalized: %+v, %v", r, err)
	}
}

type batchOutcome struct {
	results []Result
	err     error
}

func startMockBatch(c *MockCell, tasks ...*Description) <-chan batchOutcome {
	done := make(chan batchOutcome, 1)
	go func() {
		r, err := c.RunAll(tasks)
		done <- batchOutcome{r, err}
	}()
	return done
}

func TestMockBatchOrderAndParallelLimit(t *testing.T) {
	t.Parallel()
	s := mockHost(t, MockLimits{})
	entered := make(chan int, 3)
	gates := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	s.before = func(ctx context.Context, _ string, i int) {
		entered <- i
		select {
		case <-gates[i]:
		case <-ctx.Done():
		}
	}
	c := s.NewCell(t.Context(), "batch")
	done := startMockBatch(c,
		mockTask(t, s, "echo", map[string]any{"value": "first"}),
		mockTask(t, s, "fail", map[string]any{"reason": "second"}),
		mockTask(t, s, "echo", map[string]any{"value": "third"}),
	)
	first, second := <-entered, <-entered
	if first+second != 1 {
		t.Fatalf("first wave = %d, %d", first, second)
	}
	close(gates[1])
	if third := <-entered; third != 2 {
		t.Fatalf("next worker = %d", third)
	}
	close(gates[0])
	close(gates[2])
	got := <-done
	if got.err != nil || len(got.results) != 3 || got.results[0].Value != "first" || got.results[1].Error == nil || got.results[1].Error.Code != "tool-failure" || got.results[2].Value != "third" {
		t.Fatalf("batch = %+v", got)
	}
	active, peak, firstFinish := 0, 0, -1
	for _, e := range s.Trace() {
		switch e.Kind {
		case "start":
			active++
			peak = max(peak, active)
		case "finish":
			active--
			if firstFinish == -1 {
				firstFinish = e.Index
			}
		}
	}
	if active != 0 || peak != 2 || firstFinish != 1 {
		t.Fatalf("active = %d, peak = %d, first finish = %d", active, peak, firstFinish)
	}
}

func TestMockCancellationAndLateWorker(t *testing.T) {
	t.Parallel()
	s := mockHost(t, MockLimits{Parallel: 1})
	marked := make(chan struct{})
	seenCancel := make(chan error, 1)
	release := make(chan struct{})
	s.after = func(ctx context.Context, cell string, _ int) {
		if cell == "old" {
			close(marked)
			<-ctx.Done()
			seenCancel <- context.Cause(ctx)
			select {
			case <-release:
			case <-t.Context().Done():
			}
		}
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	old := s.NewCell(ctx, "old")
	d := mockTask(t, s, "mark", map[string]any{"id": "once"})
	done := startMockBatch(old, d, d)
	<-marked
	cause := errors.New("step-limit")
	cancel(cause)
	if got := <-done; !errors.Is(got.err, cause) || got.results != nil {
		t.Fatalf("cancelled batch = %+v", got)
	}
	if got := <-seenCancel; !errors.Is(got, cause) {
		t.Fatalf("worker context cause = %v", got)
	}
	if len(s.slots) != 1 {
		t.Fatal("cancelled worker released its slot before exiting")
	}
	if results, err := old.RunAll([]*Description{d}); !errors.Is(err, cause) || results != nil {
		t.Fatalf("cancelled cell accepted a submission: %v, %v", results, err)
	}
	close(release)
	if r, err := s.NewCell(t.Context(), "new").Call("echo", map[string]any{"value": "new"}); err != nil || r.Value != "new" {
		t.Fatalf("new cell got %+v, %v", r, err)
	}
	if got := s.Marks(); !slices.Equal(got, []string{"once"}) {
		t.Fatalf("marks = %v", got)
	}
	var oldEvents []string
	for _, e := range s.Trace() {
		if e.Cell == "old" {
			oldEvents = append(oldEvents, e.Kind)
			if e.Kind != "submit" && (e.Index != 0 || e.ID != 1) {
				t.Fatalf("queued old call ran: %+v", e)
			}
		}
	}
	if !slices.Equal(oldEvents, []string{"submit", "submit", "start", "dropped"}) {
		t.Fatalf("old trace = %v", oldEvents)
	}
}

func TestMockCancelledBatchDoesNotDeliverFinishedItem(t *testing.T) {
	t.Parallel()
	s := mockHost(t, MockLimits{Parallel: 1})
	entered := make(chan struct{})
	s.before = func(ctx context.Context, _ string, i int) {
		if i == 1 {
			close(entered)
			<-ctx.Done()
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := mockTask(t, s, "mark", map[string]any{"id": "once"})
	done := startMockBatch(s.NewCell(ctx, "partial"), d, d)
	<-entered
	cancel()
	if got := <-done; !errors.Is(got.err, context.Canceled) || got.results != nil {
		t.Fatalf("cancelled batch = %+v", got)
	}
	var first []string
	for _, e := range s.Trace() {
		if e.Index == 0 {
			first = append(first, e.Kind)
		}
	}
	if !slices.Equal(first, []string{"submit", "start", "finish", "dropped"}) || !slices.Equal(s.Marks(), []string{"once"}) {
		t.Fatalf("finished call trace = %v, marks = %v", first, s.Marks())
	}
}
