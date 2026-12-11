package tools

import (
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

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
