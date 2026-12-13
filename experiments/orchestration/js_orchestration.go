package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"unicode/utf8"

	"github.com/paul-nameless/qit/internal/jsvm"
)

type JSGroup string

const (
	JSBaseline   JSGroup = "A"
	JSPrimitives JSGroup = "B"
)

type JSOrchestration struct {
	run func(context.Context, string, string) (any, error)
}

func NewJSOrchestration(group JSGroup, host *MockSession) (*JSOrchestration, error) {
	if host == nil {
		return nil, errors.New("host must not be nil")
	}
	switch group {
	case JSBaseline:
		return &JSOrchestration{run: newJSBaseline(host).Eval}, nil
	case JSPrimitives:
		return &JSOrchestration{run: newJSPrimitives(host).eval}, nil
	default:
		return nil, fmt.Errorf("unknown JS group %q", group)
	}
}

func (s *JSOrchestration) Eval(ctx context.Context, cellID, src string) (any, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if !utf8.ValidString(src) {
		return nil, invalidRequestf("cell source must be valid UTF-8")
	}
	return s.run(ctx, cellID, src)
}

type jsPrimitives struct {
	host *MockSession
	vm   *jsvm.VM
	cell *jsCell
}

type jsTask struct {
	owner *jsPrimitives
	task  *Description
}

type jsCell struct {
	host      *MockCell
	batches   sync.WaitGroup
	pending   map[int]jsSettlement
	completed chan jsBatch
	next      int
	errors    map[jsvm.Value]*ProtocolError
}

type jsSettlement struct {
	settle func(jsvm.Value, bool) error
	single bool
}

type jsBatch struct {
	id      int
	results []Result
	calls   []mockCall
	err     error
}

func newJSPrimitives(host *MockSession) *jsPrimitives {
	b := &jsPrimitives{host: host, vm: jsvm.New(jsvm.Options{MemoryLimit: 512 << 20, MaxDepth: 2000, TypeAnnotations: true})}
	b.vm.SetFunc("call", b.call)
	b.vm.SetFunc("task", b.task)
	b.vm.SetFunc("runAll", b.runAll)
	return b
}

func (b *jsPrimitives) eval(parent context.Context, id, src string) (any, error) {
	ctx, cancel := context.WithCancel(parent)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { b.vm.Interrupt(); close(stopped) })
	c := &jsCell{host: b.host.NewCell(ctx, id), pending: make(map[int]jsSettlement), completed: make(chan jsBatch)}
	b.cell = c
	defer func() {
		if !stop() {
			<-stopped
		}
		cancel()
		c.batches.Wait()
		b.vm.ClearInterrupt()
		b.vm.AbandonPending()
		b.cell = nil
	}()
	v, runErr := b.vm.RunCell(id, src)
	result, err := b.finish(ctx, c, v, runErr)
	if cause := context.Cause(parent); cause != nil {
		return nil, cause
	}
	return result, err
}

func (b *jsPrimitives) finish(ctx context.Context, c *jsCell, value jsvm.Value, runErr error) (any, error) {
	for {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		if err := b.vm.RunJobs(); err != nil {
			return nil, err
		}
		state, settled := b.vm.PromiseResult(value)
		if len(c.pending) == 0 {
			if runErr != nil {
				return nil, c.cellError(runErr)
			}
			switch state {
			case jsvm.PromisePending:
				return nil, errors.New("cell promise never settles")
			case jsvm.PromiseRejected:
				return nil, c.cellError(b.vm.Exception(settled))
			}
			if settled.IsUndefined() {
				return nil, nil
			}
			v, err := b.vm.ProtocolValue(settled)
			if err != nil && !errors.Is(err, jsvm.ErrInterrupted) {
				return nil, invalidRequestf("cell output: %v", err)
			}
			return v, err
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case result := <-c.completed:
			if err := context.Cause(ctx); err != nil {
				c.host.dropUndelivered(result.calls)
				return nil, err
			}
			p := c.pending[result.id]
			delete(c.pending, result.id)
			if err := b.settle(p, result); err != nil {
				c.host.dropUndelivered(result.calls)
				return nil, err
			}
		}
	}
}

func (b *jsPrimitives) call(vm *jsvm.VM, args []jsvm.Value) (jsvm.Value, error) {
	d, err := b.description(vm, args)
	if err != nil {
		return jsvm.Undefined(), b.protocolError(vm, err)
	}
	return b.submit([]*Description{d}, true)
}

func (b *jsPrimitives) task(vm *jsvm.VM, args []jsvm.Value) (jsvm.Value, error) {
	d, err := b.description(vm, args)
	if err != nil {
		return jsvm.Undefined(), b.protocolError(vm, err)
	}
	return vm.NewProtocolHandle(&jsTask{owner: b, task: d}), nil
}

func (b *jsPrimitives) description(vm *jsvm.VM, args []jsvm.Value) (*Description, error) {
	if len(args) != 2 || args[0].Kind() != jsvm.KindString {
		return nil, invalidRequestf("expected a tool name and arguments")
	}
	name, err := vm.ProtocolValue(args[0])
	if err != nil {
		return nil, jsValueError(err)
	}
	obj, err := vm.ProtocolValue(args[1])
	if err != nil {
		return nil, jsValueError(err)
	}
	return b.host.Task(name.(string), obj)
}

func (b *jsPrimitives) runAll(vm *jsvm.VM, args []jsvm.Value) (jsvm.Value, error) {
	if len(args) != 1 {
		return jsvm.Undefined(), b.protocolError(vm, invalidRequestf("expected one array argument"))
	}
	values, err := vm.ProtocolSequence(args[0])
	if err != nil {
		return jsvm.Undefined(), b.protocolError(vm, jsValueError(err))
	}
	tasks := make([]*Description, len(values))
	for i, v := range values {
		opaque, _ := v.ProtocolHandle()
		d, ok := opaque.(*jsTask)
		if !ok || d == nil || d.owner != b {
			return jsvm.Undefined(), b.protocolError(vm, invalidRequestf("element %d is not a task from this session", i))
		}
		tasks[i] = d.task
	}
	return b.submit(tasks, false)
}

func (b *jsPrimitives) submit(tasks []*Description, single bool) (jsvm.Value, error) {
	c := b.cell
	promise, settle := b.vm.NewProtocolPromise()
	calls, err := c.host.prepareBatch(tasks)
	if err != nil {
		return jsvm.Undefined(), b.protocolError(b.vm, err)
	}
	if len(calls) == 0 {
		return promise, settle(b.vm.NewArray(), true)
	}
	c.next++
	id := c.next
	c.pending[id] = jsSettlement{settle: settle, single: single}
	c.batches.Go(func() { runJSBatch(c.host, calls, id, c.completed) })
	return promise, nil
}

func runJSBatch(cell *MockCell, calls []mockCall, id int, done chan<- jsBatch) {
	results, err := cell.runBatch(calls)
	select {
	case <-cell.ctx.Done():
		cell.dropUndelivered(calls)
	case done <- jsBatch{id: id, results: results, calls: calls, err: err}:
	}
}

func (b *jsPrimitives) settle(p jsSettlement, result jsBatch) error {
	if result.err != nil {
		return p.settle(b.vm.NewError("Error", result.err.Error()), false)
	}
	var output any = result.results
	if p.single {
		output = result.results[0]
	}
	data, err := json.Marshal(output)
	if err == nil {
		var v jsvm.Value
		v, err = b.vm.JSONParse(string(data))
		if err == nil {
			return p.settle(v, true)
		}
	}
	return p.settle(b.vm.NewError("Error", err.Error()), false)
}

func jsValueError(err error) error {
	if errors.Is(err, jsvm.ErrInterrupted) {
		return err
	}
	return invalidRequestf("%v", err)
}

func (b *jsPrimitives) protocolError(vm *jsvm.VM, err error) error {
	var p *ProtocolError
	if !errors.As(err, &p) {
		return err
	}
	v := vm.NewError(p.Code, p.Message)
	_ = vm.SetProp(v, "code", jsvm.Str(p.Code))
	if b.cell != nil {
		if b.cell.errors == nil {
			b.cell.errors = make(map[jsvm.Value]*ProtocolError)
		}
		b.cell.errors[v] = p
	}
	return vm.Exception(v)
}

func (c *jsCell) cellError(err error) error {
	var ex *jsvm.Exception
	if errors.As(err, &ex) && ex.Value.Kind() == jsvm.KindObject {
		if p := c.errors[ex.Value]; p != nil {
			return p
		}
	}
	return err
}
