package tools

import (
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/llm"
)

const wfCreate = `return await workflow("create", {items: [{id: "test", text: "run the suite", requires_evidence: true}, {id: "read", text: "read the file"}]})`

func TestWorkflowEvidenceGate(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Workflow())
	created := k.cell(wfCreate)
	if created.IsError || !strings.Contains(created.Text, `"status": "pending"`) {
		t.Fatalf("create: %q (error=%v)", created.Text, created.IsError)
	}
	gated := k.cell(`return await workflow("complete", {id: "test"})`)
	if gated.IsError || !strings.Contains(gated.Text, `"ok": false`) || !strings.Contains(gated.Text, "next") {
		t.Fatalf("complete without evidence: %q (error=%v)", gated.Text, gated.IsError)
	}
	plain := k.cell(`return await workflow("complete", {id: "read"})`)
	if plain.IsError || !strings.Contains(plain.Text, `"ok": true`) {
		t.Fatalf("complete without gate: %q (error=%v)", plain.Text, plain.IsError)
	}
	if res := k.cell(`return await write("note.txt", "hi")`); res.IsError {
		t.Fatalf("write: %q", res.Text)
	}
	done := k.cell(`return await workflow("complete", {id: "test"})`)
	if done.IsError || !strings.Contains(done.Text, `"status": "done"`) {
		t.Fatalf("complete after write: %q (error=%v)", done.Text, done.IsError)
	}
	k.env.NewTurn()
	if res := k.cell(`return await workflow("fail", {id: "test"})`); res.IsError || !strings.Contains(res.Text, `"status": "failed"`) {
		t.Fatalf("fail: %q (error=%v)", res.Text, res.IsError)
	}
	k.wantErr(`return await workflow("complete", {id: "gone"})`, "no item")
	k.wantErr(`return await workflow("later", {id: "test"})`, "unknown action")
	k.wantErr(`return await workflow("create", {items: [{id: "a"}]})`, "needs id and text")
}

func TestWorkflowEvidenceCountsBashOnly(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Workflow())
	k.cell(wfCreate)
	k.cell(`return await bash("false")`)
	if res := k.cell(`return await workflow("complete", {id: "test"})`); strings.Contains(res.Text, `"ok": true`) {
		t.Errorf("a failed command counted as evidence: %q", res.Text)
	}
	k.cell(`return await bash("true")`)
	if res := k.cell(`return await workflow("complete", {id: "test"})`); !strings.Contains(res.Text, `"ok": true`) {
		t.Errorf("a successful command left the item gated: %q", res.Text)
	}
}

func TestWorkflowLabelAndDoc(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Workflow())
	f := k.run.r.funcs["workflow"]
	if got := f.label(k.env, llm.Block{Input: []byte(`{"action":"complete","id":"run tests"}`)}); got != "workflow complete run tests" {
		t.Errorf("label %q", got)
	}
	k.wantErr(`return await workflow()`, "action is undefined")
}
