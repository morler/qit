package orchestration

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/luthersystems/elps/elpsutil"
	"github.com/luthersystems/elps/lisp"
)

type ELPSOrchestration struct {
	host *MockSession
	sess *Session
	cell *MockCell
}

type elpsDescription struct {
	owner *ELPSOrchestration
	task  *Description
}

func NewELPSOrchestration(host *MockSession, maxSteps int64) (*ELPSOrchestration, error) {
	if host == nil {
		return nil, errors.New("host must not be nil")
	}
	sess, err := NewSession(maxSteps)
	if err != nil {
		return nil, err
	}
	o := &ELPSOrchestration{host: host, sess: sess}
	formals := lisp.Formals(lisp.VarArgSymbol, "args")
	sess.env.AddBuiltins(true,
		elpsutil.Function("call", formals, o.builtinCall),
		elpsutil.Function("task", formals, o.builtinTask),
		elpsutil.Function("run-all", formals, o.builtinRunAll),
	)
	return o, nil
}

func (o *ELPSOrchestration) Eval(ctx context.Context, cellID, src string) (any, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if !utf8.ValidString(src) {
		return nil, invalidRequestf("cell source must be valid UTF-8")
	}
	o.cell = o.host.NewCell(ctx, cellID)
	defer func() { o.cell = nil }()
	v := o.sess.env.LoadStringContext(ctx, cellID, src)
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := lisp.GoError(v); err != nil {
		return nil, err
	}
	result, err := toGoValue(v)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	return result, err
}

func (o *ELPSOrchestration) builtinCall(env *lisp.LEnv, args *lisp.LVal) *lisp.LVal {
	tool, obj, err := elpsRequest(args)
	if err != nil {
		return elpsHostError(env, err)
	}
	result, err := o.cell.Call(tool, obj)
	if err != nil {
		return elpsHostError(env, err)
	}
	return resultToLisp(env, result)
}

func (o *ELPSOrchestration) builtinTask(env *lisp.LEnv, args *lisp.LVal) *lisp.LVal {
	tool, obj, err := elpsRequest(args)
	if err != nil {
		return elpsHostError(env, err)
	}
	d, err := o.host.Task(tool, obj)
	if err != nil {
		return elpsHostError(env, err)
	}
	return lisp.Native(&elpsDescription{owner: o, task: d})
}

func (o *ELPSOrchestration) builtinRunAll(env *lisp.LEnv, args *lisp.LVal) *lisp.LVal {
	if len(args.Cells) != 1 {
		return elpsHostError(env, invalidRequestf("expected one sequence argument"))
	}
	elements, ok := args.Cells[0].SeqCells()
	if !ok {
		return elpsHostError(env, invalidRequestf("expected a list or vector"))
	}
	tasks := make([]*Description, len(elements))
	for i, v := range elements {
		d, ok := v.Native.(*elpsDescription)
		if v.Type != lisp.LNative || !ok || d == nil || d.owner != o {
			return elpsHostError(env, invalidRequestf("element %d is not a task from this session", i))
		}
		tasks[i] = d.task
	}
	results, err := o.cell.RunAll(tasks)
	if err != nil {
		return elpsHostError(env, err)
	}
	cells := make([]*lisp.LVal, len(results))
	for i, result := range results {
		cells[i] = resultToLisp(env, result)
		if cells[i].IsError() {
			return cells[i]
		}
	}
	return lisp.Vector(cells)
}

func elpsRequest(args *lisp.LVal) (string, map[string]any, error) {
	if len(args.Cells) != 2 {
		return "", nil, invalidRequestf("expected a tool name and arguments")
	}
	tool, obj := args.Cells[0], args.Cells[1]
	if tool.Type != lisp.LString || tool.Str == "" || !utf8.ValidString(tool.Str) {
		return "", nil, invalidRequestf("tool name must be a nonempty Unicode string")
	}
	if obj.Type != lisp.LSortMap {
		return "", nil, invalidRequestf("args must be a sorted-map")
	}
	value, err := toGoValue(obj)
	if err != nil {
		return "", nil, err
	}
	return tool.Str, value.(map[string]any), nil
}

func elpsHostError(env *lisp.LEnv, err error) *lisp.LVal {
	var pe *ProtocolError
	if errors.As(err, &pe) {
		return env.ErrorCondition(pe.Code, err)
	}
	if env.Context().Err() != nil {
		return env.ErrorCondition(lisp.CondContextCancelled, err)
	}
	return env.Error(err)
}

func resultToLisp(env *lisp.LEnv, r Result) *lisp.LVal {
	value := map[string]any{"ok": true, "value": r.Value}
	if r.Error != nil {
		value = map[string]any{"ok": false, "error": map[string]any{"code": r.Error.Code, "message": r.Error.Message}}
	}
	v, err := toLispValue(value)
	if err != nil {
		return elpsHostError(env, err)
	}
	return v
}
