package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

func taskStatus(s *Subagents, id int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info, ok := s.live[id]; ok {
		return string(info.status)
	}
	return ""
}

func TestSubagentTaskIDsAndStates(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(ctx context.Context, task SubagentTask, _ func(string), child func(string)) (string, error) {
		child("child-1")
		return "answer", nil
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	if info.status != subagentQueued || info.running || info.callID != "run.1" {
		t.Fatalf("fresh task %+v", s.info(info))
	}
	res := s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
	if res.Status != string(subagentDone) {
		t.Fatalf("result %+v", res)
	}
	if st := taskStatus(s, info.id); st != string(subagentDone) {
		t.Fatalf("status %q", st)
	}
	task, ok := s.Task(info.id)
	if !ok || task.ChildID != "child-1" || task.Profile != "fast" || !task.Running {
		t.Fatalf("task %+v", task)
	}
}

func TestSubagentQuotaExhausted(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	for range maxSessionSubagents {
		if err := s.reserve(); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.reserve(); !strings.Contains(err.Error(), "session quota exhausted") {
		t.Fatalf("quota error %v", err)
	}
}

func TestSubagentStartupFailureSettlesFailed(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		return "", fmt.Errorf("child launch failed")
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	res := s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
	if res.Status != string(subagentFailed) {
		t.Fatalf("result %+v", res)
	}
	if st := taskStatus(s, info.id); st != string(subagentFailed) {
		t.Fatalf("status %q", st)
	}
	if task, ok := s.Task(info.id); !ok || task.Status != string(subagentFailed) {
		t.Fatalf("task %+v", task)
	}
}

func TestSubagentCancelRace(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := &Env{Subagents: s, Subagent: func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	}}
	taskCtx, info := s.newTask(ctx, "run.1", "fast", false)
	res := s.run(taskCtx, env.Subagent, info, SubagentTask{}, 0, nil)
	if res.Status != string(subagentCanceled) {
		t.Fatalf("result %+v", res)
	}
	if st := taskStatus(s, info.id); st != string(subagentCanceled) {
		t.Fatalf("status %q", st)
	}
	if task, err := s.Cancel(context.Background(), info.id); err != nil || task.Status != string(subagentCanceled) {
		t.Fatalf("late cancel: %+v, %v", task, err)
	}
	if st := taskStatus(s, info.id); st != string(subagentCanceled) {
		t.Fatalf("late cancel changed status to %q", st)
	}
}

func TestSubagentKillAllRejectsLateUpdates(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(_ context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
		return "late", nil
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	go s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
	s.Reset(5)
	nextCtx, next := s.newTask(context.Background(), "run.1", "fast", false)
	s.bindChild(info, "late-child")
	if _, ok := s.Task(info.id); ok {
		t.Fatal("old task survived reset")
	}
	if task, ok := s.Task(next.id); !ok || task.ChildID != "" {
		t.Fatalf("late update reached new task: %+v", task)
	}
	s.finish(nextCtx, next, canceledReport())
}

func TestSubagentConcurrentKillAllRace(t *testing.T) {
	t.Parallel()
	for range 50 {
		s := NewSubagents()
		env := &Env{Subagents: s, Subagent: func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}}
		var wg sync.WaitGroup
		for i := range 8 {
			ctx, info := s.newTask(context.Background(), fmt.Sprintf("run.%d", i), "fast", false)
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.KillAll()
		}()
		wg.Wait()
		for _, task := range s.Tasks() {
			switch task.Status {
			case string(subagentCanceled), string(subagentFailed), string(subagentDone), string(subagentNoReport):
			default:
				t.Fatalf("task not settled: %+v", task)
			}
		}
	}
}

func TestSubagentKillAllWaitsForRunningTask(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	started := make(chan struct{})
	env := &Env{Subagents: s, Subagent: func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
	}()
	<-started
	s.KillAll()
	<-done
	if task, ok := s.Task(info.id); !ok || task.Status != string(subagentCanceled) {
		t.Fatalf("task not canceled: %+v", task)
	}
	if task, err := s.Cancel(context.Background(), info.id); err != nil || task.Status != string(subagentCanceled) {
		t.Fatalf("late cancel: %+v, %v", task, err)
	}
}

func TestSubagentBindChildBindsOnce(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	_, info := s.newTask(context.Background(), "run.1", "fast", false)
	s.bindChild(info, "child-1")
	s.bindChild(info, "child-2")
	if info.child != "child-1" {
		t.Fatalf("child %q", info.child)
	}
}

func TestSubagentSlotsUnlimitedWithoutLimit(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	for _, n := range []int{0, maxSessionSubagents, maxSessionSubagents + 1} {
		if p := s.slotsFor("fast", n); p == nil || p.ch != nil {
			t.Fatalf("concurrency %d created a limiter: %+v", n, p)
		}
	}
	p := s.slotsFor("fast", cellParallel)
	if p == nil || p.ch == nil || cap(p.ch) != cellParallel {
		t.Fatalf("limiter %+v", p)
	}
	if q := s.slotsFor("fast", 3); q == p {
		t.Fatal("a changed concurrency reused the old limiter")
	}
}

func TestSubagentCancelBeforeStart(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		t.Error("canceled child launched")
		return "unexpected", nil
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	info.stop()
	res := s.run(ctx, env.Subagent, info, SubagentTask{}, 0, nil)
	if res.Status != string(subagentCanceled) {
		t.Fatalf("result %+v", res)
	}
	if st := taskStatus(s, info.id); st != string(subagentCanceled) {
		t.Fatalf("status %q", st)
	}
	if task, err := s.Cancel(context.Background(), info.id); err != nil || task.Status != string(subagentCanceled) {
		t.Fatalf("late cancel: %+v, %v", task, err)
	}
}

func TestSubagentCanceledBeforeSlotAcquire(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	s.slotsFor("fast", 1).ch <- struct{}{}
	env := &Env{Subagents: s, Subagent: func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		t.Error("canceled child launched")
		return "unexpected", nil
	}}
	ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
	info.stop()
	res := s.run(ctx, env.Subagent, info, SubagentTask{}, 1, func(string) {})
	if res.Status != string(subagentCanceled) {
		t.Fatalf("result %+v", res)
	}
	if held := len(s.slotsFor("fast", 1).ch); held != 1 {
		t.Fatalf("slots held %d", held)
	}
}

func TestSubagentQuotaExhaustedViaCell(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}))
	k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
		return task.Prompt + " report", nil
	}
	for i := range maxSessionSubagents {
		if res := k.cell(`return await subagent("x", {profile: "fast"})`); res.IsError {
			t.Fatalf("reserve %d failed early: %s", i, res.Text)
		}
	}
	k.wantErr(`return await subagent("x", {profile: "fast"})`, "session quota exhausted")
}
