package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const workflowDoc = "workflow(action, {items, id}) → object — keep a checklist of the steps of the task. workflow(\"create\", {items: [{id, text, requires_evidence}]}) replaces the list, workflow(\"start\" | \"complete\" | \"fail\" | \"skip\", {id}) moves one item, workflow(\"clear\") empties it, and every call returns the list. An item with requires_evidence can only be completed after bash, write or edit has succeeded this turn: complete then returns {ok: false, next} instead. The list lives in memory only: it is gone on /clear and on resume."

func Workflow() *Function {
	return &Function{
		Name:  "workflow",
		Label: workflowLabel,
		Code: CodeSpec{
			Name:     "workflow",
			Params:   []string{"action"},
			Required: 1,
			Options:  []string{"items", "id"},
			Doc:      workflowDoc,
		},
		Run: runWorkflow,
	}
}

type wfArgs struct {
	Action string   `json:"action"`
	Items  []wfItem `json:"items"`
	ID     string   `json:"id"`
}

type wfItem struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Status   string `json:"status,omitempty"`
	Evidence bool   `json:"requires_evidence,omitempty"`
}

var wfStatus = map[string]string{"start": "running", "complete": "done", "fail": "failed", "skip": "skipped"}

const workflowNoEvidence = "Run a check with bash or make the change with write or edit; after it succeeds, complete this item again."

func runWorkflow(_ context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
	a, err := decode[wfArgs](in)
	if err != nil {
		return errResult("%v", err)
	}
	a.Action = strings.TrimSpace(a.Action)
	env.wfMu.Lock()
	defer env.wfMu.Unlock()
	switch a.Action {
	case "create":
		if len(a.Items) == 0 {
			return errResult("workflow create: items is required")
		}
		for i := range a.Items {
			if strings.TrimSpace(a.Items[i].ID) == "" || strings.TrimSpace(a.Items[i].Text) == "" {
				return errResult("workflow create: item %d needs id and text", i+1)
			}
			a.Items[i].Status = "pending"
		}
		env.wf = a.Items
	case "clear":
		env.wf = nil
	case "start", "complete", "fail", "skip":
		it := env.findItem(a.ID)
		if it == nil {
			return errResult("workflow %s: no item %q", a.Action, a.ID)
		}
		if a.Action == "complete" && it.Evidence && !env.hasEvidence() {
			return wfResult(a.Action, nil, map[string]any{"ok": false, "id": a.ID, "next": workflowNoEvidence})
		}
		it.Status = wfStatus[a.Action]
	default:
		return errResult("workflow: unknown action %q (create, start, complete, fail, skip, clear)", a.Action)
	}
	if env.Activity != nil {
		env.Activity(ActivityWorkflow, workflowProgress(env.wf))
	}
	return wfResult(a.Action, env.wf, map[string]any{"ok": true})
}

func workflowProgress(items []wfItem) string {
	if len(items) == 0 {
		return ""
	}
	var done, failed, skipped int
	active := ""
	for _, item := range items {
		switch item.Status {
		case "done":
			done++
		case "failed":
			failed++
		case "skipped":
			skipped++
		case "running":
			if active == "" {
				active = OneLine(item.Text, 48)
			}
		}
	}
	text := fmt.Sprintf("workflow %d/%d done", done, len(items))
	if failed > 0 {
		text += fmt.Sprintf(" · %d failed", failed)
	}
	if skipped > 0 {
		text += fmt.Sprintf(" · %d skipped", skipped)
	}
	if active != "" {
		text += " · " + active
	}
	return text
}

func (e *Env) findItem(id string) *wfItem {
	for i := range e.wf {
		if e.wf[i].ID == id {
			return &e.wf[i]
		}
	}
	return nil
}

func wfResult(action string, items []wfItem, out map[string]any) Result {
	out["action"] = action
	if items != nil {
		out["items"] = items
	}
	b, _ := json.Marshal(out)
	return Result{Text: string(b), Value: b, Summary: OneLine(string(b), 80)}
}

func workflowLabel(_ *Env, in json.RawMessage) string {
	a, _ := decode[wfArgs](in)
	action := strings.TrimSpace(a.Action)
	if action == "" {
		return "workflow"
	}
	if a.ID == "" {
		return "workflow " + action
	}
	return fmt.Sprintf("workflow %s %s", action, OneLine(a.ID, 40))
}
