package tools

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

func TestSubagentHardLimitExpiresAfterSoftWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast", Concurrency: 1}}), SubagentStatus(), SubagentCancel())
		s := k.env.Subagents
		s.SetHardLimit(time.Minute)
		s.SetStallAfter(time.Second)
		t.Cleanup(s.KillAll)
		started := time.Now()
		k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string), _ func(string)) (string, error) {
			if task.Prompt == "next" {
				return "slot available", nil
			}
			progress("working")
			<-ctx.Done()
			return "late report", nil
		}
		k.want(`const t = await subagent("slow", {wait: 5}); return t.status + ":" + t.stalled`, "running:true")
		<-s.Changed()
		if elapsed := time.Since(started); elapsed != time.Minute {
			t.Fatalf("expired at %v, want one minute from dispatch", elapsed)
		}
		k.want(`const t = await subagent_status(1); return [t.status, typeof t.report, typeof t.error, typeof t.stalled].join(":")`, "timed_out:undefined:string:undefined")
		k.want(`(await subagent_cancel(1)).status`, "timed_out")
		k.want(`(await subagent("next")).report`, "slot available")
		if notices := s.TakeNotices(); len(notices) != 1 || notices[0].ID != 1 || notices[0].Status != "timed_out" {
			t.Fatalf("notices %+v", notices)
		}
	})
}

func TestSubagentHardLimitCleansUpBeforeNotifying(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := NewSubagents()
		s.SetHardLimit(time.Minute)
		ctx, info := s.newTask(t.Context(), "run.1", "fast", true)
		expired := make(chan struct{})
		cleanup := make(chan struct{})
		go s.run(ctx, func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
			<-ctx.Done()
			close(expired)
			<-cleanup
			return "late report", nil
		}, info, SubagentTask{}, 1, nil)
		<-expired
		s.stop(info)
		held, noticed := len(s.slotsFor("fast", 1).ch), s.HasNotices()
		close(cleanup)
		<-info.gone
		if held != 1 || noticed || len(s.slotsFor("fast", 1).ch) != 0 {
			t.Fatalf("cleanup order: held=%d, noticed=%v, slots after=%d", held, noticed, len(s.slotsFor("fast", 1).ch))
		}
		if task, ok := s.Task(info.id); !ok || task.Status != "timed_out" || task.Report != "" {
			t.Fatalf("late cancellation or report changed the timeout: %+v", task)
		}
		if notices := s.TakeNotices(); len(notices) != 1 || notices[0].Status != "timed_out" {
			t.Fatalf("notices %+v", notices)
		}
	})
}

func TestSubagentHardLimitReturnsSynchronousStatus(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast"}}))
		k.env.Subagents.SetHardLimit(time.Minute)
		k.env.Subagent = func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		k.want(`const t = await subagent("slow"); return [typeof t.id, t.status, typeof t.report].join(":")`, "string:timed_out:undefined")
	})
}

func TestSubagentHardLimitExpiresInQueue(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := NewSubagents()
		slot := s.slotsFor("fast", 1).ch
		slot <- struct{}{}
		s.SetHardLimit(time.Minute)
		ctx, info := s.newTask(t.Context(), "run.1", "fast", false)
		report := s.run(ctx, func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
			t.Error("queued child launched despite all slots being held")
			return "unexpected", nil
		}, info, SubagentTask{}, 1, nil)
		if report.Status != "timed_out" || info.running || len(slot) != 1 || s.HasNotices() {
			t.Fatalf("result %+v, task %+v, held slots %d", report, s.info(info), len(slot))
		}
	})
}

func TestSubagentHardLimitStopsOnCompletionOrCancel(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"completed", "canceled"} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := NewSubagents()
				s.SetHardLimit(time.Minute)
				ctx, info := s.newTask(t.Context(), "run.1", "fast", true)
				start := time.Now()
				started := make(chan struct{})
				gate := make(chan struct{})
				go s.run(ctx, func(ctx context.Context, _ SubagentTask, _ func(string), _ func(string)) (string, error) {
					close(started)
					select {
					case <-ctx.Done():
						return "", ctx.Err()
					case <-gate:
						return "on time", nil
					}
				}, info, SubagentTask{}, 1, nil)
				<-started
				if want == "canceled" {
					if _, err := s.Cancel(t.Context(), info.id); err != nil {
						t.Fatal(err)
					}
				} else {
					close(gate)
				}
				<-info.gone
				if context.Cause(ctx) != context.Canceled || time.Since(start) >= time.Minute {
					t.Fatalf("timer not canceled at settlement: %v after %v", context.Cause(ctx), time.Since(start))
				}
				if task, ok := s.Task(info.id); !ok || task.Status != want {
					t.Fatalf("task %+v, want %s", task, want)
				}
				if notices := s.TakeNotices(); (want == "completed" && (len(notices) != 1 || notices[0].Status != want)) || (want == "canceled" && len(notices) != 0) {
					t.Fatalf("notices %+v", notices)
				}
			})
		})
	}
}

func TestSubagentHardLimitDisabledByDefault(t *testing.T) {
	t.Parallel()
	s := NewSubagents()
	ctx, info := s.newTask(t.Context(), "run.1", "fast", false)
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("default task has a deadline")
	}
	s.finish(ctx, info, canceledReport())
}
