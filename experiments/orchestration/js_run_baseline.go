package orchestration

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/tools"
)

type baselineCellKey struct{}

type jsBaseline struct {
	host *MockSession
	run  *tools.Tool
	env  *tools.Env
}

func newJSBaseline(host *MockSession) *jsBaseline {
	b := &jsBaseline{host: host, env: &tools.Env{}}
	b.run = tools.Run(
		b.mockTool("echo", "value"),
		b.mockTool("fail", "reason"),
		b.mockTool("mark", "id"),
	)
	return b
}

func (b *jsBaseline) mockTool(name, param string) *tools.Function {
	return &tools.Function{
		Name: name,
		Code: tools.CodeSpec{
			Name:   name,
			Params: []string{param},
			Doc:    name + "(" + param + ") → the mock result for this experiment",
		},
		Run: func(ctx context.Context, _ *tools.Env, in json.RawMessage, _ func(string)) tools.Result {
			var args map[string]any
			if err := json.Unmarshal(in, &args); err != nil {
				return tools.Result{Text: name + ": bad arguments: " + err.Error(), IsError: true}
			}
			cell, ok := ctx.Value(baselineCellKey{}).(MockCell)
			if !ok {
				return tools.Result{Text: name + ": no cell is running", IsError: true}
			}
			cell.ctx = ctx
			result, err := cell.Call(name, args)
			switch {
			case err != nil:
				return tools.Result{Text: err.Error(), IsError: true}
			case result.Error != nil:
				return tools.Result{Text: result.Error.Error(), IsError: true}
			}
			data, err := json.Marshal(result.Value)
			if err != nil {
				return tools.Result{Text: name + ": result is not JSON: " + err.Error(), IsError: true}
			}
			return tools.Result{Text: string(data), Value: data}
		},
	}
}

func (b *jsBaseline) Eval(ctx context.Context, cellID, src string) (any, error) {
	ctx = context.WithValue(ctx, baselineCellKey{}, *b.host.NewCell(ctx, cellID))
	in, _ := json.Marshal(struct {
		Code string `json:"code"`
	}{Code: src})
	block := llm.Block{ID: cellID, Name: tools.RunName, Input: in}
	res := b.run.Execute(ctx, b.env, []llm.Block{block}, silentUI{})[0]
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if res.IsError {
		return nil, errors.New(res.Text)
	}
	return res.Text, nil
}

type silentUI struct{}

func (silentUI) ToolStart(string, string)      {}
func (silentUI) ToolProgress(string, string)   {}
func (silentUI) ToolDone(string, bool, string) {}
