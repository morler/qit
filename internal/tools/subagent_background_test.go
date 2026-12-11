package tools

import (
	"context"
	"encoding/json"
	"errors"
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
		k.want(`const a = await subagent_status(first.id); const b = await subagent_status(second.id); return [a.status, a.child_session_id, b.status].join(":")`, "running:child-first:queued")
		k.want(`const stopped = await subagent_cancel(second.id); return stopped.status + ":" + typeof stopped.child_session_id`, "canceled:undefined")
		k.want(`const stopped = await subagent_cancel(first.id); return stopped.status + ":" + typeof stopped.report`, "canceled:undefined")
		k.want(`return (await subagent_cancel(first.id)).status`, "canceled")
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
