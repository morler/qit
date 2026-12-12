package tools

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

func TestSubagentSoftWaitExpiresWhileRunning(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus(), SubagentCancel())
		t.Cleanup(k.env.Subagents.KillAll)
		started := make(chan struct{}, 1)
		checkpoint, gate := make(chan struct{}), make(chan struct{})
		k.env.Subagent = func(ctx context.Context, _ SubagentTask, progress func(string), child func(string)) (string, error) {
			child("child-1")
			progress("workflow 0/2 done · Inspect")
			started <- struct{}{}
			select {
			case <-checkpoint:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			progress("workflow 1/2 done · Verify")
			select {
			case <-gate:
				return "the final report", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		got := make(chan Result, 1)
		go func() {
			got <- k.cell(`const t = await subagent("slow", {wait: 5}); return JSON.stringify(t)`)
		}()
		<-started
		synctest.Wait()
		res := <-got
		if res.IsError || !strings.Contains(res.Text, `"id":1`) || !strings.Contains(res.Text, `"status":"running"`) || !strings.Contains(res.Text, `"child_session_id":"child-1"`) {
			t.Fatalf("expiry result: %+v", res)
		}
		s := k.env.Subagents
		if n := len(s.Tasks()); n != 1 {
			t.Fatalf("expiry created %d task records", n)
		}
		assertBackground := func(want string) {
			t.Helper()
			select {
			case <-s.BackgroundChanged():
			default:
				t.Fatal("no background display event")
			}
			if got := strings.Join(s.BackgroundProgress(), "\n"); got != want {
				t.Fatalf("background rows %q, want %q", got, want)
			}
		}
		assertBackground("subagent #1 · workflow 0/2 done · Inspect")
		close(checkpoint)
		synctest.Wait()
		assertBackground("subagent #1 · workflow 1/2 done · Verify")
		if s.HasNotices() {
			t.Fatal("a running task posted a notice")
		}
		select {
		case <-s.Changed():
			t.Fatal("progress woke the parent turn")
		default:
		}
		close(gate)
		synctest.Wait()
		assertBackground("")
		k.want(`return (await subagent_status(1)).report`, "the final report")
		n := s.TakeNotices()
		if len(n) != 1 || n[0].ID != 1 || n[0].Status != "completed" {
			t.Fatalf("notices %+v", n)
		}
	})
}

func TestSubagentSoftWaitExpiresWhileQueued(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast", Concurrency: 1}}), SubagentStatus(), SubagentCancel())
		t.Cleanup(k.env.Subagents.KillAll)
		holdStarted := make(chan struct{}, 1)
		k.env.Subagent = func(ctx context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
			if task.Prompt == "hold" {
				holdStarted <- struct{}{}
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "ran after the queue", nil
		}
		k.want(`const t = await subagent("hold", {background: true}); return t.status`, "queued")
		<-holdStarted
		got := make(chan Result, 1)
		go func() {
			got <- k.cell(`const t = await subagent("later", {wait: 5}); return JSON.stringify(t)`)
		}()
		synctest.Wait()
		res := <-got
		if res.IsError || !strings.Contains(res.Text, `"id":2`) || !strings.Contains(res.Text, `"status":"queued"`) {
			t.Fatalf("queue expiry result: %+v", res)
		}
		k.want(`return (await subagent_cancel(1)).status`, "canceled")
		synctest.Wait()
		k.want(`return (await subagent_status(2)).report`, "ran after the queue")
		if n := len(k.env.Subagents.TakeNotices()); n != 1 {
			t.Fatalf("queued task notices %d", n)
		}
	})
}

func TestSubagentSoftWaitCompletedInTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}), SubagentStatus())
		t.Cleanup(k.env.Subagents.KillAll)
		k.env.Subagent = func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
			return "on time", nil
		}
		k.want(`const r = await subagent("quick", {wait: 30}); return [typeof r.id, r.status, r.report].join(":")`, "string:completed:on time")
		if k.env.Subagents.HasNotices() {
			t.Fatal("a synchronous task that met its deadline posted a notice")
		}
	})
}

func TestSubagentSoftWaitArguments(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}))
	k.env.Subagent = func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		return "ok", nil
	}
	k.wantErr(`await subagent("x", {wait: -1})`, "between 0 and")
	k.wantErr(`await subagent("x", {wait: 86401})`, "between 0 and")
	k.wantErr(`await subagent("x", {background: true, wait: 5})`, "synchronous dispatch")
}

func TestSubagentDetachAfterFinish(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	runner := func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		return "done", nil
	}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	s.run(ctx, runner, info, SubagentTask{}, 0, nil)
	if pending, ok := s.detach(info); ok {
		t.Fatalf("settled task detached as %+v", pending)
	}
	if info.background || s.HasNotices() {
		t.Fatal("a settled task was marked background")
	}
}

func TestSubagentSoftWaitParentCancel(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	started := make(chan struct{})
	runner := func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	taskCtx, info := s.newTask(context.Background(), "run.1", "fast", false)
	type waited struct {
		report  subagentReport
		pending SubagentTaskInfo
		ok      bool
	}
	done := make(chan waited, 1)
	go func() {
		report, pending, ok := s.waitFor(ctx, taskCtx, runner, info, SubagentTask{}, 0, nil, time.Hour)
		done <- waited{report, pending, ok}
	}()
	<-started
	cancel()
	got := <-done
	if got.ok || got.report.Status != string(subagentCanceled) {
		t.Fatalf("cancel result %+v", got)
	}
	if task, ok := s.Task(info.id); !ok || task.Status != string(subagentCanceled) {
		t.Fatalf("task %+v", task)
	}
	if s.HasNotices() || len(s.Waiting()) != 0 {
		t.Fatalf("cancel left notices %v waiting %v", s.HasNotices(), s.Waiting())
	}
}
