package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/paul-nameless/qit/internal/config"
)

func TestSubagentBackgroundDispatchAndCancel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast", Concurrency: 1}}), SubagentStatus(), SubagentCancel())
		t.Cleanup(k.env.Subagents.KillAll)
		started := make(chan context.Context, 1)
		k.env.Subagent = func(ctx context.Context, task SubagentTask, _ func(string), child func(string)) (string, error) {
			if task.Prompt != "first" {
				t.Errorf("queued task started: %s", task.Prompt)
				return "", nil
			}
			child("child-first")
			started <- ctx
			<-ctx.Done()
			return "a late answer must not be published", nil
		}
		ctx, interrupt := context.WithCancel(context.Background())
		res := k.cellCtx(ctx, `const first = await subagent("first", {background: true}); return first.status`, 0)
		interrupt()
		if res.IsError || res.Text != "queued" {
			t.Fatalf("dispatch: %+v", res)
		}
		child := <-started
		if child.Err() != nil {
			t.Fatal("child did not outlive dispatch context")
		}
		k.want(`const second = await subagent("second", {background: true}); return second.status`, "queued")
		synctest.Wait()
		k.env.NewTurn()
		if got := k.env.Subagents.BackgroundProgress(); !slices.Equal(got, []string{"subagent #1 · running", "subagent #2 · queued"}) {
			t.Fatalf("background rows: %q", got)
		}
		k.want(`const a = await subagent_status(first.id); const b = await subagent_status(second.id); return [a.status, a.child_session_id, b.status].join(":")`, "running:child-first:queued")
		k.want(`const stopped = await subagent_cancel(second.id); return stopped.status + ":" + typeof stopped.child_session_id`, "canceled:undefined")
		k.want(`const stopped = await subagent_cancel(first.id); return stopped.status + ":" + typeof stopped.report`, "canceled:undefined")
		k.want(`return (await subagent_cancel(first.id)).status`, "canceled")
		if got := k.env.Subagents.BackgroundProgress(); len(got) != 0 {
			t.Fatalf("canceled tasks left background rows: %q", got)
		}
		if k.env.Subagents.HasNotices() || k.env.Subagents.Exited() {
			t.Fatal("a canceled task posted a notice")
		}
		k.wantErr(`await subagent_status(999)`, "unknown subagent task 999")
		k.env.Subagents.Reset(0)
		k.wantErr(`await subagent_cancel(first.id)`, "unknown subagent task")
	})
}

func TestSubagentBackgroundReports(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus(), SubagentCancel())
		t.Cleanup(k.env.Subagents.KillAll)
		k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
			switch task.Prompt {
			case "fail":
				return "partial", errors.New("private failure")
			case "empty":
				return " ", nil
			case "panic":
				panic("private panic")
			}
			return "final answer", nil
		}
		k.want(`const ids = []; for (const p of ["ok", "empty", "fail", "panic"]) ids.push((await subagent(p, {background: true})).id); return ids.length`, "4")
		synctest.Wait()
		k.want(`const states = []; for (const id of ids) { const r = await subagent_status(id); states.push(r.status + ":" + typeof r.report); } return states.join(",")`, "completed:string,no_report:undefined,failed:undefined,failed:undefined")
		k.want(`return (await subagent_cancel(ids[0])).report`, "final answer")
		k.want(`const r = await subagent("ok"); return [typeof r.id, r.status, r.report].join(":")`, "string:completed:final answer")
	})
}

func TestSubagentBackgroundUsesHooksAndQuota(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus())
		t.Cleanup(k.env.Subagents.KillAll)
		k.env.Subagents.Reset(maxSessionSubagents - 2)
		k.env.PreHook = func(_ context.Context, call HookCall) (bool, string, json.RawMessage) {
			if call.Tool != "Agent" {
				return false, "", nil
			}
			a, _ := decode[subagentArgs](call.Input)
			if a.Prompt == "blocked" {
				return true, "test policy", nil
			}
			return false, "", json.RawMessage(`{"prompt":"allowed by hook","background":true,"inspect":true}`)
		}
		k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
			if task.Prompt != "allowed by hook" || !task.Inspect {
				t.Errorf("hook rewrite not applied: %+v", task)
			}
			return "ok", nil
		}
		k.wantErr(`await subagent("blocked", {background: true})`, "blocked by hook: test policy")
		k.want(`const pending = await subagent("rewrite"); return pending.status`, "queued")
		k.wantErr(`await subagent("over quota", {background: true})`, "session quota exhausted")
		synctest.Wait()
		k.want(`return (await subagent_status(pending.id)).report`, "ok")
	})
}

func TestSubagentBackgroundNotices(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus())
		t.Cleanup(k.env.Subagents.KillAll)
		k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
			switch task.Prompt {
			case "fail":
				return "partial answer that must not leak", errors.New("private failure detail")
			}
			return "the private report body", nil
		}
		k.want(`const ids = []; for (const p of ["report", "fail"]) ids.push((await subagent(p, {background: true})).id); return ids.length`, "2")
		synctest.Wait()
		s := k.env.Subagents
		if len(s.Waiting()) != 0 || !s.HasNotices() || !s.Exited() {
			t.Fatalf("finished tasks: waiting %v notices %v exited %v", s.Waiting(), s.HasNotices(), s.Exited())
		}
		notices := s.TakeNotices()
		slices.SortFunc(notices, func(a, b subagentNotice) int { return cmp.Compare(a.ID, b.ID) })
		if len(notices) != 2 || notices[0].ID != 1 || notices[1].ID != 2 {
			t.Fatalf("notices %+v", notices)
		}
		if notices[0].Status != "completed" || notices[1].Status != "failed" {
			t.Fatalf("statuses %+v", notices)
		}
		for _, n := range notices {
			for _, hidden := range []string{"the private report body", "partial answer that must not leak", "private failure detail"} {
				if strings.Contains(n.Text, hidden) {
					t.Fatalf("notice leaked child output %q: %q", hidden, n.Text)
				}
			}
		}
		if !strings.Contains(notices[0].Text, `id="1"`) || !strings.Contains(notices[0].Text, "completed") || !strings.Contains(notices[0].Text, "subagent_status(1)") {
			t.Fatalf("completed notice %q", notices[0].Text)
		}
		if s.HasNotices() || len(s.TakeNotices()) != 0 {
			t.Fatal("a notice was delivered twice")
		}
		k.want(`return (await subagent("report")).status`, "completed")
		if s.HasNotices() {
			t.Fatal("a synchronous task left a notice")
		}
	})
}

func TestSubagentNoticesWaitForHoldAndReset(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus())
		t.Cleanup(k.env.Subagents.KillAll)
		k.env.Subagent = func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
			return "ok", nil
		}
		k.want(`return (await subagent("one", {background: true})).status`, "queued")
		synctest.Wait()
		s := k.env.Subagents
		s.Hold()
		if !s.HasNotices() || s.Exited() {
			t.Fatal("a held notice should stay readable without waking")
		}
		if n := s.TakeNotices(); len(n) != 1 || !n[0].Quiet {
			t.Fatalf("held notices %+v", n)
		}
		k.want(`return (await subagent("two", {background: true})).status`, "queued")
		synctest.Wait()
		s.Reset(0)
		if s.HasNotices() || s.Exited() || len(s.Waiting()) != 0 {
			t.Fatal("reset delivered an old notice")
		}
	})
}
