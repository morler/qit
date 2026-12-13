package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStrataPilotRepair(t *testing.T) {
	exe := pilotTestBinary(t)
	fixture := dryFixtures()[0]
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		var body struct{ Messages []json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || i > 2 || len(body.Messages) != 2+2*i || (i == 1 && !strings.Contains(string(body.Messages[3]), "language-error")) {
			t.Errorf("unexpected Chat Completions request %d: %v", i, err)
			w.WriteHeader(400)
			return
		}
		source := []string{"(", fixture.sources["C"][0], fixture.sources["C"][1]}[i]
		if err := json.NewEncoder(w).Encode(map[string]any{
			"model":   strataModel,
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": source}}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 2},
		}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	model, err := newPilotTransport(srv.URL+"/v1/chat/completions", "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	model.snapshot, model.chat = strataModel, true
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sample := drySample{ID: strataSamplePrefix + "test", Group: "C"}
	cmd := exec.CommandContext(ctx, exe, "--launch", "pilot", sample.ID, sample.Group, "0")
	cmd.Env = []string{}
	pipe, err := startPilotPipe(ctx, cancel, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.close()
	stats := &pilotStats{}
	status, err := runPilotCells(ctx, model, pilotInstruction, sample, fixture, stats, pipe)
	if err != nil || status != "success" || calls.Load() != 3 || stats.FirstFailure != "language-error" || len(stats.Requests) != 3 || stats.Requests[1].Attempt != "gather-repair" || stats.Requests[1].Usage.Input == nil || *stats.Requests[1].Usage.Input != 10 {
		t.Fatalf("status=%q, err=%v, calls=%d, stats=%+v", status, err, calls.Load(), stats)
	}
}

func TestLocalPilotRepair(t *testing.T) {
	exe := pilotTestBinary(t)
	fixture := dryFixtures()[0]
	for _, c := range []struct {
		name, group, first, second, third, want string
		requests                                int32
	}{
		{"success", "B", `await call("echo", {value: 99}); await call("unknown-generated-name", {}); let kept = 5; throw new Error("雪".repeat(300));`, strings.Replace(fixture.sources["B"][0], "value:5", "value:kept", 1), fixture.sources["B"][1], "success", 3},
		{"ledger", "B", `await call("mark", {id: "extra"}); throw new Error("probe");`, fixture.sources["B"][0], "", "semantic-failure", 2},
		{"second-error", "C", "(", fixture.sources["C"][0], "(", "language-error", 3},
		{"not-a-step-limit", "C", `(error 'step-limit-exceeded "probe")`, fixture.sources["C"][0], fixture.sources["C"][1], "success", 3},
		{"step-limit", "C", "(dotimes (i 2000000000))", "", "", "step-limit", 1},
		{"invalid-repair", "B", "throw new Error('probe');", "```js\n1\n```", "", "model-format-failure", 2},
		{"http-failed-repair", "B", "throw new Error('probe');", "", "", "infrastructure-failure", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := count.Add(1) - 1
				if i >= c.requests {
					t.Error("extra request")
					w.WriteHeader(500)
					return
				}
				var body struct{ Input []json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Input) != int(1+2*i) {
					t.Errorf("invalid history length or request: %d, %v", len(body.Input), err)
					w.WriteHeader(400)
					return
				}
				if i == 1 {
					var last struct{ Content string }
					if json.Unmarshal(body.Input[2], &last) != nil {
						t.Error("invalid repair prompt")
					}
					line, prompt, _ := strings.Cut(last.Content, "\n\n")
					var feedback map[string]string
					if json.Unmarshal([]byte(line), &feedback) != nil || feedback["status"] != "language-error" || len(feedback["error"]) == 0 || len(feedback["error"]) > 512 || prompt != pilotPrompts[0][0] {
						t.Errorf("incorrect repair feedback: %q", last.Content)
					}
				}
				if i == 1 && c.name == "http-failed-repair" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				source := []string{c.first, c.second, c.third}[i]
				fmt.Fprint(w, pilotSSEUsage("completed", map[string]int{"input_tokens": int(i), "output_tokens": 2}, pilotMessage("output_text", source)))
			}))
			defer srv.Close()
			model, err := newPilotModel(srv.URL + "/v1/responses")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			sample := drySample{ID: basaltSamplePrefix + "test", Group: c.group}
			cmd := exec.CommandContext(ctx, exe, "--launch", "pilot", sample.ID, sample.Group, "0")
			cmd.Env = []string{}
			pipe, err := startPilotPipe(ctx, cancel, cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer pipe.close()
			stats := &pilotStats{}
			got, err := runPilotCells(ctx, model, pilotInstruction, sample, fixture, stats, pipe)
			if err != nil || got != c.want || count.Load() != c.requests || len(stats.Requests) != int(c.requests) {
				t.Fatalf("got %q, %v, %d requests, stats %+v; want %q and %d requests", got, err, count.Load(), stats, c.want, c.requests)
			}
			for i, entry := range stats.Requests {
				if i == 1 && c.name == "http-failed-repair" {
					if entry.Usage != (pilotUsage{}) || entry.WorkerMS != nil || entry.Status != "infrastructure-failure" {
						t.Errorf("failed repair request misrecorded: %+v", entry)
					}
					continue
				}
				if entry.Usage.Input == nil || *entry.Usage.Input != i || entry.Usage.Cached != nil {
					t.Errorf("wrong usage for request %d: %+v", i, entry)
				}
			}
			if c.requests > 1 && (stats.FirstFailure != "language-error" || stats.Requests[1].Attempt != "gather-repair") {
				t.Errorf("repair not recorded: %+v", stats)
			}
			if c.name == "success" && (stats.FailedCalls["echo"] != 1 || stats.FailedCalls["other"] != 1 || len(stats.FailedCalls) != 2) || c.name == "ledger" && stats.FailedCalls["mark"] != 1 {
				t.Errorf("failed tool call not recorded: %+v", stats)
			}
		})
	}
}
