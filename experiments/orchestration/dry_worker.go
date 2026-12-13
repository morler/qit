package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const dryWorkerTimeout = 10 * time.Second
const dryWireLimit = 1 << 20

var errPlannedDryCancel = errors.New("planned dry-run tool cancellation")

type dryEvaluator interface {
	Eval(context.Context, string, string) (any, error)
}

type dryReply struct {
	Outcomes   []pairedOutcome
	Trace      []dryTrace
	Marks      []string
	Failure    string
	Diagnostic string `json:",omitempty"`
}

type dryResult Result

type dryTrace struct {
	Session string
	Cell    string
	ID      uint64
	Index   int
	Tool    string
	Args    map[string]any
	Kind    string
	Result  *dryResult
}

func (r dryReply) traceEvents() []TraceEvent {
	trace := make([]TraceEvent, len(r.Trace))
	for i, e := range r.Trace {
		trace[i] = TraceEvent{e.Session, e.Cell, e.ID, e.Index, e.Tool, e.Args, e.Kind, (*Result)(e.Result)}
	}
	return trace
}

type dryBudget struct {
	limits                   MockLimits
	timeout                  time.Duration
	steps                    int64
	sourceBytes, resultBytes int
}

var frozenDryBudget = dryBudget{MockLimits{Parallel: 2, Calls: 16}, 2 * time.Second, 1000000, 8192, 16384}

func DryWorker(sample, group, scenario string, fixtureIndex int) ([]byte, error) {
	fixtures := dryFixtures()
	if fixtureIndex < 0 || fixtureIndex >= len(fixtures) {
		return nil, fmt.Errorf("unknown fixture %d", fixtureIndex)
	}
	b := frozenDryBudget
	fixture := fixtures[fixtureIndex]
	var reply dryReply
	switch scenario {
	case "normal", "source-limit", "cell-timeout", "step-limit", "result-limit":
		reply = executeDry(context.Background(), b, fixture, sample, group, scenario)
	default:
		return nil, fmt.Errorf("unknown fixed scenario %q", scenario)
	}
	return json.Marshal(reply)
}

func newDryEvaluator(b dryBudget, sample, group string) (dryEvaluator, *MockSession, error) {
	host, err := NewMockSession(sample, b.limits)
	if err != nil {
		return nil, nil, err
	}
	host.before = func(ctx context.Context, cell string, _ int) {
		if c, ok := ctx.Value(dryCancelKey{}).(dryCancel); ok && c.enabled && c.id == cell {
			c.cancel(errPlannedDryCancel)
		}
	}
	var ev dryEvaluator
	switch group {
	case "A", "B":
		ev, err = NewJSOrchestration(JSGroup(group), host)
	case "C":
		ev, err = NewELPSOrchestration(host, b.steps)
	default:
		err = errors.New("unknown group")
	}
	return ev, host, err
}

func executeDry(ctx context.Context, b dryBudget, f dryFixture, sample, group, scenario string) dryReply {
	ev, host, err := newDryEvaluator(b, sample, group)
	sources := f.sources[group]
	if err != nil || len(sources) != len(f.task.Cells) {
		return dryReply{Failure: "infrastructure-failure"}
	}
	var reply dryReply
	for i, cell := range f.task.Cells {
		source := sources[i]
		if i == 0 {
			switch scenario {
			case "source-limit":
				source = strings.Repeat(" ", b.sourceBytes+1)
			case "cell-timeout":
				source = "while(true) {}"
			case "step-limit":
				source = "(dotimes (i 2000000000))"
			case "result-limit":
				source = "return 'x'.repeat(17000);"
			}
		}
		outcome, failure, _ := evalDrySource(ctx, b, ev, cell, source)
		if failure != "" {
			reply.Failure = failure
			break
		}
		reply.Outcomes = append(reply.Outcomes, outcome)
	}
	return drySnapshot(reply, host)
}

func drySnapshot(reply dryReply, host *MockSession) dryReply {
	for _, e := range host.Trace() {
		reply.Trace = append(reply.Trace, dryTrace{e.Session, e.Cell, e.ID, e.Index, e.Tool, e.Args, e.Kind, (*dryResult)(e.Result)})
	}
	reply.Marks = host.Marks()
	return reply
}

func evalDrySource(ctx context.Context, b dryBudget, ev dryEvaluator, cell pairedCell, source string) (pairedOutcome, string, string) {
	if len(source) > b.sourceBytes {
		return pairedOutcome{}, "source-limit", ""
	}
	if strings.TrimSpace(source) == "" || !utf8.ValidString(source) || strings.Contains(source, "```") {
		return pairedOutcome{}, "model-format-failure", ""
	}
	return evalDryCell(ctx, b, ev, cell, source)
}

func evalDryCell(parent context.Context, b dryBudget, ev dryEvaluator, cell pairedCell, source string) (pairedOutcome, string, string) {
	deadline, stop := context.WithTimeout(parent, b.timeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	elps, isELPS := ev.(*ELPSOrchestration)
	if isELPS {
		elps.sess.env.Runtime.ResetSteps()
	}
	v, err := ev.Eval(context.WithValue(ctx, dryCancelKey{}, dryCancel{cell.ID, cell.CancelOnStart, cancel}), cell.ID, source)
	outcome := pairedOutcome{Cell: cell.ID, Status: "ok", Value: v}
	switch cause := context.Cause(ctx); {
	case cause == errPlannedDryCancel && errors.Is(err, errPlannedDryCancel) && v == nil:
		outcome.Status = "cancelled"
	case errors.Is(cause, context.DeadlineExceeded):
		return pairedOutcome{}, "cell-timeout", ""
	case cause != nil:
		return pairedOutcome{}, "unexpected-cancellation", ""
	case err != nil:
		if isELPS && elps.sess.env.Runtime.Steps() > b.steps {
			return pairedOutcome{}, "step-limit", ""
		}
		text := strings.ToValidUTF8(err.Error(), "�")
		if len(text) > b.resultBytes {
			return pairedOutcome{}, "result-limit", ""
		}
		if len(text) > 512 {
			end := 512
			for !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end]
		}
		return pairedOutcome{}, "language-error", text
	}
	data, marshalErr := json.Marshal(v)
	if marshalErr != nil {
		return pairedOutcome{}, "infrastructure-failure", ""
	}
	if text, ok := v.(string); ok && len(text) > b.resultBytes || len(data) > b.resultBytes {
		return pairedOutcome{}, "result-limit", ""
	}
	return outcome, "", ""
}

type dryCancelKey struct{}

type dryCancel struct {
	id      string
	enabled bool
	cancel  context.CancelCauseFunc
}
