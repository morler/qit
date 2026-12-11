package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

func TestSubagentConcurrentSlots(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{1, 2} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			k := newCellKit(t, Subagent([]config.SubagentChoice{{Name: "fast", Concurrency: limit}, {Name: "other"}}))
			gate := make(chan struct{})
			started := make(chan string, maxSessionSubagents)
			queued := make(chan struct{}, maxSessionSubagents)
			ui := &queueUI{queued: queued}
			k.env.Subagent = func(ctx context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
				started <- task.Profile
				if task.Profile == "fast" {
					select {
					case <-gate:
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				return "ok", nil
			}
			done := make(chan struct{})
			var res Result
			go func() {
				defer close(done)
				res = k.cellCtx(withCall(ctx, "run", ui), `
    const fast = Array.from({length: 12}, () => subagent("fast"));
    const other = subagent("other", {profile: "other"});
    return (await Promise.all([...fast, other])).filter(x => x.status === "completed").length;
   `, 0)
			}()
			defer func() { cancel(); <-done }()
			counts := map[string]int{}
			for range limit + 1 {
				select {
				case name := <-started:
					counts[name]++
				case <-ctx.Done():
					t.Fatal("available slots were not used")
				}
			}
			if counts["fast"] != limit || counts["other"] != 1 {
				t.Fatalf("started with gate closed: %v", counts)
			}
			for range 12 - limit {
				select {
				case <-queued:
				case <-ctx.Done():
					t.Fatal("excess calls did not queue")
				}
			}
			close(gate)
			<-done
			if res.IsError || strings.SplitN(res.Text, "\n", 2)[0] != "13" {
				t.Fatalf("queued calls did not finish: %s", res.Text)
			}
		})
	}
}

type queueUI struct {
	silentUI
	queued chan struct{}
}

func (u *queueUI) ToolProgress(_ string, text string) {
	if strings.HasPrefix(text, "queued:") {
		u.queued <- struct{}{}
	}
}

func TestSubagentQueueCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSubagents()
	info, err := s.reserve("run.1")
	if err != nil {
		t.Fatal(err)
	}
	env := &Env{Subagents: s, Subagent: func(context.Context, SubagentTask, func(string), func(string)) (string, error) {
		t.Error("canceled child launched")
		return "unexpected", nil
	}}
	s.slotsFor("fast", 1).ch <- struct{}{}
	res := s.run(ctx, env, info, SubagentTask{}, "fast", 1, func(string) { cancel() })
	if !strings.Contains(string(res.Value), `"status":"canceled"`) {
		t.Fatalf("result %s", res.Value)
	}
	if held := len(s.slotsFor("fast", 1).ch); held != 1 {
		t.Fatalf("slots held %d after cancel", held)
	}
}
