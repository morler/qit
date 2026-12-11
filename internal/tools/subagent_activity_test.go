package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func mustTask(t *testing.T, s *Subagents, id int) SubagentTaskInfo {
	t.Helper()
	task, ok := s.Task(id)
	if !ok {
		t.Fatalf("task %d is gone", id)
	}
	return task
}

func TestSubagentActivityTracksProgressAndStalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := NewSubagents()
		s.SetStallAfter(30 * time.Second)
		progressCh := make(chan func(string), 1)
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		done := make(chan struct{})
		ctx, info := s.newTask(context.Background(), "run.1", "fast", false)
		go func() {
			defer close(done)
			s.run(ctx, func(_ context.Context, _ SubagentTask, progress func(string), _ func(string)) (string, error) {
				progressCh <- progress
				<-gate
				return "the final report", nil
			}, info, SubagentTask{}, 0, nil)
		}()
		progress := <-progressCh
		synctest.Wait()
		if task := mustTask(t, s, info.id); task.Status != string(subagentRunning) || task.LastActivity != "" || task.Progress != "" || task.Stalled {
			t.Fatalf("before activity: %+v", task)
		}
		time.Sleep(time.Hour)
		if task := mustTask(t, s, info.id); task.Stalled || task.LastActivity != "" {
			t.Fatalf("a task stalled before its first activity: %+v", task)
		}
		progress("read go.mod")
		task := mustTask(t, s, info.id)
		if task.Stalled || task.Progress != "read go.mod" || task.LastActivity == "" {
			t.Fatalf("after activity: %+v", task)
		}
		first := task.LastActivity
		time.Sleep(10 * time.Second)
		if task := mustTask(t, s, info.id); task.LastActivity != first {
			t.Fatalf("a status query refreshed the activity time: %q, want %q", task.LastActivity, first)
		}
		time.Sleep(21 * time.Second)
		if task := mustTask(t, s, info.id); !task.Stalled || task.Status != string(subagentRunning) || task.Report != "" {
			t.Fatalf("after the threshold: %+v", task)
		}
		progress("bash go test")
		if task := mustTask(t, s, info.id); task.Stalled || task.Progress != "bash go test" {
			t.Fatalf("after recovery: %+v", task)
		}
		progress(strings.Repeat("x", subagentProgressLen*3))
		bounded := strings.Repeat("x", subagentProgressLen-1) + "…"
		if task := mustTask(t, s, info.id); task.Progress != bounded {
			t.Fatalf("progress is not bounded: %q", task.Progress)
		}
		release()
		<-done
		synctest.Wait()
		final := mustTask(t, s, info.id)
		if final.Status != string(subagentDone) || final.Report != "the final report" || final.Stalled || final.Progress != bounded {
			t.Fatalf("final state: %+v", final)
		}
		progress("activity after the final report")
		time.Sleep(time.Hour)
		if task := mustTask(t, s, info.id); task.Status != final.Status || task.LastActivity != final.LastActivity || task.Progress != final.Progress || task.Stalled {
			t.Fatalf("the terminal state changed: %+v", task)
		}
	})
}

func TestSubagentStallIgnoresQueuedTasks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := NewSubagents()
		s.SetStallAfter(10 * time.Second)
		s.slotsFor("fast", 1).ch <- struct{}{}
		progressCh := make(chan func(string), 1)
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		done := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx, info := s.newTask(ctx, "run.1", "fast", false)
		go func() {
			defer close(done)
			s.run(ctx, func(_ context.Context, _ SubagentTask, progress func(string), _ func(string)) (string, error) {
				progressCh <- progress
				<-gate
				return "queued report", nil
			}, info, SubagentTask{}, 1, nil)
		}()
		synctest.Wait()
		time.Sleep(time.Hour)
		if task := mustTask(t, s, info.id); task.Status != string(subagentQueued) || task.Stalled || task.LastActivity != "" || task.Progress != "" {
			t.Fatalf("a queued task was marked stalled: %+v", task)
		}
		<-s.slotsFor("fast", 1).ch
		progress := <-progressCh
		progress("read after the queue")
		if task := mustTask(t, s, info.id); task.Status != string(subagentRunning) || task.Stalled || task.Progress != "read after the queue" {
			t.Fatalf("after the queue: %+v", task)
		}
		release()
		<-done
		synctest.Wait()
	})
}
