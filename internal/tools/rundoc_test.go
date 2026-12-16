package tools

import (
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

func TestJevRunDescription(t *testing.T) {
	t.Parallel()
	jk := newCellKit(t, Jev())
	if desc := jk.run.Def.Description; !strings.Contains(desc, "jobs, tick, jev and sleep") || !strings.Contains(desc, "jev(state, questions,") {
		t.Errorf("jev description:\n%s", desc)
	}
	if desc := newCellKit(t).run.Def.Description; strings.Contains(desc, "jev(") {
		t.Errorf("the default run description should not mention jev:\n%s", desc)
	}
}

func TestRunDescriptionReservedNames(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	want := "- The names read, write, edit, bash, jobs, tick and sleep are set again at the start of every run call: don't use them for your own variables.\n"
	if desc := k.run.Def.Description; !strings.Contains(desc, want) || strings.Contains(desc, "subagent,") {
		t.Errorf("description:\n%s", desc)
	}
	wk := newCellKit(t, Workflow())
	if desc := wk.run.Def.Description; !strings.Contains(desc, "jobs, tick, workflow and sleep") {
		t.Errorf("reserved names:\n%s", desc)
	}
	sk := newCellKit(t, Subagent(config.Config{Model: "m"}.SubagentChoices()), SubagentStatus(), SubagentCancel())
	if desc := sk.run.Def.Description; !strings.Contains(desc, "jobs, tick, subagent, subagent_status, subagent_cancel and sleep") {
		t.Errorf("reserved names:\n%s", desc)
	}
}
