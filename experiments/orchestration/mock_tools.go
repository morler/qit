package orchestration

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"unicode/utf8"
)

type MockLimits struct {
	Parallel int
	Calls    int
}

type MockSession struct {
	id    string
	limit int
	slots chan struct{}

	mu    sync.Mutex
	next  uint64
	trace []TraceEvent
	marks []string

	before, after func(context.Context, string, int)
}

type MockCell struct {
	host *MockSession
	ctx  context.Context
	id   string
	used *int
}

type Description struct {
	host *MockSession
	tool string
	args map[string]any
}

func (d *Description) Tool() string { return d.tool }

func (d *Description) Args() map[string]any { return cloneValue(d.args).(map[string]any) }

type TraceEvent struct {
	Session string
	Cell    string
	ID      uint64
	Index   int
	Tool    string
	Args    map[string]any
	Kind    string
	Result  *Result
}

type mockCall struct {
	TraceEvent
}

type completion struct {
	index  int
	result Result
}

func NewMockSession(id string, limits MockLimits) (*MockSession, error) {
	if limits.Parallel < 0 || limits.Calls < 0 {
		return nil, fmt.Errorf("mock limits must not be negative")
	}
	if limits.Parallel == 0 {
		limits.Parallel = 2
	}
	if limits.Calls == 0 {
		limits.Calls = 16
	}
	return &MockSession{id: id, limit: limits.Calls, slots: make(chan struct{}, limits.Parallel)}, nil
}

func (s *MockSession) NewCell(ctx context.Context, id string) *MockCell {
	return &MockCell{host: s, ctx: ctx, id: id, used: new(int)}
}

func (s *MockSession) Trace() []TraceEvent {
	s.mu.Lock()
	trace := slices.Clone(s.trace)
	s.mu.Unlock()
	for i := range trace {
		e := &trace[i]
		e.Args = cloneValue(e.Args).(map[string]any)
		if e.Result != nil {
			r := e.Result.clone()
			e.Result = &r
		}
	}
	return trace
}

func (s *MockSession) Marks() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.marks)
}

func (s *MockSession) Task(tool string, args any) (*Description, error) {
	if tool == "" || !utf8.ValidString(tool) {
		return nil, &ProtocolError{"invalid-request", "tool name must be a nonempty Unicode string"}
	}
	obj, ok := args.(map[string]any)
	if !ok || obj == nil {
		return nil, &ProtocolError{"invalid-request", "args must be an object"}
	}
	value, err := copyValue(obj, make(map[container]bool))
	if err != nil {
		return nil, &ProtocolError{"invalid-request", err.Error()}
	}
	return &Description{host: s, tool: tool, args: value.(map[string]any)}, nil
}

func (c *MockCell) Call(tool string, args any) (Result, error) {
	if err := context.Cause(c.ctx); err != nil {
		return Result{}, err
	}
	d, err := c.host.Task(tool, args)
	if err != nil {
		return Result{}, err
	}
	results, err := c.RunAll([]*Description{d})
	if err != nil {
		return Result{}, err
	}
	return results[0], nil
}

func (c *MockCell) RunAll(tasks []*Description) ([]Result, error) {
	calls, err := c.prepareBatch(tasks)
	if err != nil {
		return nil, err
	}
	return c.runBatch(calls)
}

func (c *MockCell) prepareBatch(tasks []*Description) ([]mockCall, error) {
	if err := context.Cause(c.ctx); err != nil {
		return nil, err
	}
	for _, d := range tasks {
		if d == nil || d.host != c.host {
			return nil, &ProtocolError{"invalid-request", "expected a task from this session"}
		}
	}
	return c.reserve(tasks)
}

func (c *MockCell) runBatch(calls []mockCall) ([]Result, error) {
	delivered := false
	defer func() {
		if !delivered {
			c.dropUndelivered(calls)
		}
	}()
	done := make(chan completion, len(calls))
	for i := range calls {
		if err := context.Cause(c.ctx); err != nil {
			return nil, err
		}
		select {
		case <-c.ctx.Done():
			return nil, context.Cause(c.ctx)
		case c.host.slots <- struct{}{}:
			go c.work(&calls[i], done)
		}
	}
	results := make([]Result, len(calls))
	for range calls {
		select {
		case <-c.ctx.Done():
			return nil, context.Cause(c.ctx)
		case item := <-done:
			results[item.index] = item.result.clone()
		}
	}
	if err := context.Cause(c.ctx); err != nil {
		return nil, err
	}
	delivered = true
	return results, nil
}

func (c *MockCell) reserve(tasks []*Description) ([]mockCall, error) {
	s := c.host
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := context.Cause(c.ctx); err != nil {
		return nil, err
	}
	if len(tasks) > s.limit-*c.used {
		return nil, &ProtocolError{"call-limit", "cell call budget exceeded"}
	}
	*c.used += len(tasks)
	calls := make([]mockCall, len(tasks))
	for i, d := range tasks {
		s.next++
		calls[i].TraceEvent = TraceEvent{Session: s.id, Cell: c.id, ID: s.next, Index: i, Tool: d.tool, Args: d.args}
		s.record(&calls[i], "submit", nil)
	}
	return calls, nil
}

func (s *MockSession) record(call *mockCall, kind string, result *Result) {
	call.Kind, call.Result = kind, result
	s.trace = append(s.trace, call.TraceEvent)
}

func (c *MockCell) dropUndelivered(calls []mockCall) {
	s := c.host
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range calls {
		if calls[i].Kind == "start" || calls[i].Kind == "finish" {
			s.record(&calls[i], "dropped", nil)
		}
	}
}

func (c *MockCell) work(call *mockCall, done chan<- completion) {
	s := c.host
	defer func() { <-s.slots }()
	s.mu.Lock()
	if c.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.record(call, "start", nil)
	s.mu.Unlock()
	if s.before != nil {
		s.before(c.ctx, c.id, call.Index)
	}
	result := s.runMock(c.ctx, call.Tool, call.Args)
	if s.after != nil {
		s.after(c.ctx, c.id, call.Index)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if call.Kind != "start" {
		return
	}
	if c.ctx.Err() != nil {
		s.record(call, "dropped", nil)
		return
	}
	s.record(call, "finish", &result)
	done <- completion{index: call.Index, result: result}
}

func (s *MockSession) runMock(ctx context.Context, tool string, args map[string]any) Result {
	switch tool {
	case "echo":
		if v, ok := args["value"]; ok && len(args) == 1 {
			return Result{Value: v}
		}
	case "fail":
		if reason, ok := args["reason"].(string); ok && len(args) == 1 {
			return Result{Error: &ProtocolError{"tool-failure", reason}}
		}
	case "mark":
		if id, ok := args["id"].(string); ok && id != "" && len(args) == 1 {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() == nil {
				s.marks = append(s.marks, id)
			}
			return Result{Value: id}
		}
	default:
		return Result{Error: &ProtocolError{"unknown-tool", "unknown tool: " + tool}}
	}
	return Result{Error: &ProtocolError{"invalid-args", "invalid arguments for " + tool}}
}
