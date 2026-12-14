package orchestration

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
)

type drySample struct {
	Group    string `json:"group"`
	ID       string `json:"sampleId"`
	Task     string `json:"taskId"`
	Position int    `json:"position"`
	Index    int    `json:"-"`
	Scenario string `json:"-"`
	Matrix   bool   `json:"-"`
	Formal   bool   `json:"-"`
}

type dryRecord struct {
	Kind string `json:"kind"`
	drySample
	Status string `json:"status,omitempty"`
}

type dryRunner func(context.Context, drySample) ([]byte, error)

func DryRun(ctx context.Context, out io.Writer, dir string, scenarios bool) error {
	c, err := loadDryConfig(dir)
	if err != nil {
		return err
	}
	if err := verifyDrySandbox(ctx); err != nil {
		return err
	}
	return runDry(ctx, out, c, scenarios, invokeDryWorker)
}

func runDry(ctx context.Context, out io.Writer, c dryConfig, scenarios bool, run dryRunner) error {
	log := json.NewEncoder(out)
	if err := log.Encode(makeDryHeader(c)); err != nil {
		return err
	}
	fixtures := dryFixtures()
	samples := dryPlan(c, fixtures, scenarios)
	failed := 0
	for _, s := range samples {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := log.Encode(dryRecord{Kind: "start", drySample: s}); err != nil {
			return err
		}
		data, err := run(ctx, s)
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		status := dryStatus(data, err, s, fixtures[s.Index].task)
		if err := log.Encode(dryRecord{Kind: "end", drySample: s, Status: status}); err != nil {
			return err
		}
		if status != expectedDryStatus(s.Scenario) {
			failed++
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err := log.Encode(map[string]any{"kind": "complete", "samples": len(samples), "unexpected": failed}); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d dry-run samples did not match expectations", failed)
	}
	return nil
}

func dryPlan(c dryConfig, fixtures []dryFixture, scenarios bool) []drySample {
	var samples []drySample
	for i, f := range fixtures {
		for pos, g := range c.GroupOrders[i%len(c.GroupOrders)] {
			samples = append(samples, drySample{Group: string(g), ID: fmt.Sprintf("%s-r0-%c", f.task.ID, g), Task: f.task.ID, Position: pos + 1, Index: i, Scenario: "normal"})
		}
	}
	if scenarios {
		for _, p := range []struct{ group, scenario string }{
			{"A", "request-failure"}, {"B", "source-limit"}, {"B", "cell-timeout"}, {"B", "result-limit"}, {"C", "step-limit"}, {"C", "worker-timeout"},
		} {
			samples = append(samples, drySample{Group: p.group, ID: "fault-" + p.scenario, Task: fixtures[0].task.ID, Position: 1, Scenario: p.scenario})
		}
	}
	return samples
}

func expectedDryStatus(scenario string) string {
	switch scenario {
	case "normal":
		return "success"
	case "request-failure":
		return "infrastructure-failure"
	default:
		return scenario
	}
}

func dryStatus(data []byte, err error, sample drySample, task pairedTask) string {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "worker-timeout"
		}
		return "infrastructure-failure"
	}
	if len(data) > dryWireLimit {
		return "infrastructure-failure"
	}
	var reply dryReply
	if jsonv2.Unmarshal(data, &reply, jsonv2.RejectUnknownMembers(true)) != nil {
		return "infrastructure-failure"
	}
	if reply.Failure != "" {
		if slices.Contains([]string{"infrastructure-failure", "model-format-failure", "source-limit", "result-limit", "cell-timeout", "step-limit", "unexpected-cancellation", "language-error"}, reply.Failure) {
			return reply.Failure
		}
		return "infrastructure-failure"
	}
	if !scorePaired(task, sample.Group, sample.ID, reply.Outcomes, reply.traceEvents(), reply.Marks).passed() {
		return "semantic-failure"
	}
	return "success"
}
