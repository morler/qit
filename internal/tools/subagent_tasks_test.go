package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

func cancelTask(s *Subagents, id int) error {
	s.mu.Lock()
	info, ok := s.live[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("no subagent task %d", id)
	}
	if info.settled {
		s.mu.Unlock()
		return fmt.Errorf("subagent task %d already finished: %s", id, info.status)
	}
	info.canceled = true
	if info.cancel != nil {
		info.cancel()
	}
	s.mu.Unlock()
	return nil
}

func taskStatus(s *Subagents, id int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info, ok := s.live[id]; ok {
		return string(info.status)
	}
	return ""
}

func statusIn(res Result, st string) bool {
	return strings.Contains(string(res.Value), fmt.Sprintf("\"status\":%q", st))
}

func TestSubagentTaskIDsAndStates(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(ctx context.Context, task SubagentTask, _ func(string), child func(string)) (string, error) {
		child("child-1")
		return "answer", nil
	}}
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	if info.status != subagentQueued || info.running || info.callID != "run.1" {
		t.Fatalf("fresh task %+v", info.info())
	}
	res := s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
	if !statusIn(res, string(subagentDone)) || statusIn(res, string(subagentCanceled)) {
		t.Fatalf("result %s", res.Value)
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
		if _, err := s.reserve("run.1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.reserve("run.2"); !strings.Contains(err.Error(), "session quota exhausted") {
		t.Fatalf("quota error %v", err)
	}
}

func TestSubagentStartupFailureSettlesFailed(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	env := &Env{Subagents: s, Subagent: func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		return "", fmt.Errorf("child launch failed")
	}}
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	res := s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
	if !statusIn(res, string(subagentFailed)) {
		t.Fatalf("result %s", res.Value)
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
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	res := s.run(ctx, env, info, SubagentTask{}, "fast", 0, nil)
	if !statusIn(res, string(subagentCanceled)) {
		t.Fatalf("result %s", res.Value)
	}
	if st := taskStatus(s, info.id); st != string(subagentCanceled) {
		t.Fatalf("status %q", st)
	}
	if err := cancelTask(s, info.id); err == nil {
		t.Fatal("cancelling a settled task should error")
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
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	s.Reset(5)
	s.KillAll()
	if st := taskStatus(s, info.id); st != "" {
		t.Fatalf("task survived reset: %q", st)
	}
	if task, ok := s.Task(info.id); ok {
		t.Fatalf("task still visible: %+v", task)
	}
	res := s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
	if !statusIn(res, string(subagentCanceled)) {
		t.Fatalf("late run result %s", res.Value)
	}
	if st := taskStatus(s, info.id); st != "" {
		t.Fatalf("late run restored the task: %q", st)
	}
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
		infos := make([]*subagentTaskInfo, 8)
		for i := range infos {
			info, err := s.reserve(fmt.Sprintf("run.%d", i))
			if err != nil {
				t.Fatal(err)
			}
			infos[i] = info
		}
		for _, info := range infos {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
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
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
	}()
	<-started
	s.KillAll()
	<-done
	if task, ok := s.Task(info.id); !ok || task.Status != string(subagentCanceled) {
		t.Fatalf("task not canceled: %+v", task)
	}
	if err := cancelTask(s, info.id); err == nil {
		t.Fatal("double cancel should error")
	}
}

func TestSubagentBindChildBindsOnce(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	s.bindChild("run.1", "child-1")
	s.bindChild("run.1", "child-2")
	s.bindChild("run.2", "child-3")
	s.bindChild("", "child-4")
	if info.child != "child-1" {
		t.Fatalf("child %q", info.child)
	}
}

func TestSubagentSlotsUnlimitedWithoutLimit(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	for _, n := range []int{0, cellParallel, cellParallel + 1} {
		if p := s.slotsFor("fast", n); p == nil || p.ch != nil {
			t.Fatalf("concurrency %d created a limiter: %+v", n, p)
		}
	}
	p := s.slotsFor("fast", 2)
	if p == nil || p.ch == nil || cap(p.ch) != 2 {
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
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	info.canceled = true
	res := s.run(context.Background(), env, info, SubagentTask{}, "fast", 0, nil)
	if !statusIn(res, string(subagentCanceled)) {
		t.Fatalf("result %s", res.Value)
	}
	if st := taskStatus(s, info.id); st != string(subagentCanceled) {
		t.Fatalf("status %q", st)
	}
	if err := cancelTask(s, info.id); err == nil {
		t.Fatal("cancelling a settled task should error")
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
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	info.canceled = true
	res := s.run(context.Background(), env, info, SubagentTask{}, "fast", 1, func(string) {})
	if !statusIn(res, string(subagentCanceled)) {
		t.Fatalf("result %s", res.Value)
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
