package orchestration

import (
	"bufio"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"go/version"
	"io"
	"slices"
)

func ReportPairedFormal(in io.Reader, out io.Writer, dir string) error {
	return pairedOpenAI.report(in, out, dir)
}

func ReportPairedBasalt(in io.Reader, out io.Writer, dir string) error {
	return pairedBasalt.report(in, out, dir)
}

func (run pairedRun) report(in io.Reader, out io.Writer, dir string) error {
	plan, err := run.plan(dir)
	if err != nil {
		return err
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		return err
	}
	tasks := make([]pairedTask, 0, len(fixtures))
	byID := make(map[string]pairedTask, len(fixtures))
	for _, f := range fixtures {
		tasks = append(tasks, f.task)
		byID[f.task.ID] = f.task
	}
	header, results, accepted, err := readPairedFormal(in, plan, byID, run)
	if err != nil {
		return err
	}
	type issue struct {
		pairedPlanSample
		Reason       string
		FirstFailure string `json:",omitempty"`
	}
	var missing, infrastructure []issue
	for _, s := range plan.Samples {
		r, started := results[s.ID]
		switch r.Status {
		case "":
			reason := "not-started"
			if started {
				reason = "missing-terminal-record"
			}
			missing = append(missing, issue{s, reason, ""})
		case "infrastructure-failure":
			reason := "worker-startup"
			if n := len(r.Stats.Requests); n > 0 {
				last := r.Stats.Requests[n-1]
				switch {
				case last.Model != "" && last.Model != run.Snapshot:
					reason = "snapshot-mismatch"
				case last.Status == "ok" || last.Status == "cancelled":
					reason = "worker-finish"
				case last.WorkerMS != nil:
					reason = "worker-or-scoring"
				default:
					reason = "model-api-or-transport"
				}
			}
			infrastructure = append(infrastructure, issue{s, reason, r.Stats.FirstFailure})
		}
	}
	return json.NewEncoder(out).Encode(struct {
		Header                  pairedFormalHeader
		Accepted                bool
		Missing, Infrastructure []issue
		Analysis                pairedAnalysis
	}{header, accepted, missing, infrastructure, analyzePaired(plan, tasks, results, accepted)})
}

func readPairedFormal(in io.Reader, plan pairedPlan, tasks map[string]pairedTask, run pairedRun) (h pairedFormalHeader, results map[string]pairedResult, accepted bool, err error) {
	r := bufio.NewReaderSize(in, 16*1024)
	line := 0
	next := func(v any) error {
		line++
		b, e := r.ReadSlice('\n')
		if errors.Is(e, io.EOF) {
			return io.EOF
		}
		if e != nil {
			return fmt.Errorf("line %d: %w", line, e)
		}
		if e = jsonv2.Unmarshal(b, v, jsonv2.RejectUnknownMembers(true)); e != nil {
			return fmt.Errorf("line %d: %w", line, e)
		}
		return nil
	}
	if err = next(&h); err != nil {
		return
	}
	want, e := pairedMatrixHeader(plan, run.Mode)
	if e != nil {
		err = e
		return
	}
	if h.pairedMatrixRecord != want || !formalHex(h.SourceRevision, 40) || !formalHex(h.ExecutableSHA256, 64) || !version.IsValid(h.GoVersion) || version.Compare(h.GoVersion, "go1.27.4") < 0 || h.Isolation != pairedIsolation || h.Snapshot != run.Snapshot || h.Modified {
		err = errors.New("invalid formal matrix header")
		return
	}
	results = make(map[string]pairedResult, len(plan.Samples))
	stop := false
	for _, s := range plan.Samples {
		start := pairedMatrixRecord{pairedPlanSample: new(pairedPlanSample)}
		if err = next(&start); err != nil {
			if err == io.EOF {
				err = nil
			}
			return
		}
		if stop || !formalRecordMatches(start, "start", s) || start.Status != "" {
			err = fmt.Errorf("line %d: unexpected start", line)
			return
		}
		results[s.ID] = pairedResult{}
		end := pairedFormalEnd{pairedMatrixRecord: pairedMatrixRecord{pairedPlanSample: new(pairedPlanSample)}}
		if err = next(&end); err != nil {
			if err == io.EOF {
				err = nil
			}
			return
		}
		if !formalRecordMatches(end.pairedMatrixRecord, "end", s) {
			err = fmt.Errorf("line %d: unexpected end", line)
			return
		}
		if e = validateFormalResult(tasks[s.Task], s, end.Status, end.Stats, run.Snapshot); e != nil {
			err = fmt.Errorf("line %d: %w", line, e)
			return
		}
		stop = end.Aborted
		if stop && end.Status != "infrastructure-failure" {
			err = fmt.Errorf("line %d: abort without an infrastructure failure", line)
			return
		}
		for _, req := range end.Stats.Requests {
			if req.Model != "" && req.Model != run.Snapshot && !stop {
				err = fmt.Errorf("line %d: snapshot mismatch without abort", line)
				return
			}
		}
		results[s.ID] = pairedResult{Status: end.Status, Stats: end.Stats}
	}
	var done pairedMatrixRecord
	if err = next(&done); err != nil {
		if err == io.EOF {
			err = nil
		}
		return
	}
	if stop || done != (pairedMatrixRecord{Kind: "complete", Samples: len(plan.Samples)}) {
		err = fmt.Errorf("line %d: invalid completion", line)
		return
	}
	if _, e = r.Peek(1); e != io.EOF {
		err = errors.New("unexpected data after completion")
		return
	}
	accepted = true
	return
}

func formalRecordMatches(r pairedMatrixRecord, kind string, s pairedPlanSample) bool {
	return r.Kind == kind && r.pairedPlanSample != nil && *r.pairedPlanSample == s && r.Mode == "" && r.PlanSHA256 == "" && r.Samples == 0
}

func formalHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validateFormalResult(t pairedTask, s pairedPlanSample, status string, st pilotStats, snapshot string) error {
	if st.Requests == nil || len(st.Requests) > s.MaxRequests || len(t.Cells) == 0 {
		return errors.New("invalid request count")
	}
	cell := 0
	first, last := "", ""
	repair, used := false, false
	for i, r := range st.Requests {
		if cell >= len(t.Cells) {
			return errors.New("request exceeds cell count")
		}
		c := t.Cells[cell]
		attempt := c.ID
		if repair {
			attempt += pilotRepairSuffix
		}
		if r.Attempt != attempt || r.ModelMS < 0 || r.WorkerMS != nil && *r.WorkerMS < 0 || r.Status != "infrastructure-failure" && r.Model != snapshot || r.Model != snapshot && r.WorkerMS != nil {
			return fmt.Errorf("invalid request %d metadata", i+1)
		}
		for _, n := range []*int{r.Usage.Input, r.Usage.Output, r.Usage.Cached, r.Usage.Reasoning} {
			if n != nil && *n < 0 {
				return errors.New("negative token usage")
			}
		}
		last = r.Status
		switch {
		case last == c.Status:
			if r.WorkerMS == nil {
				return errors.New("successful cell without worker timing")
			}
			cell++
			repair = false
			continue
		case !slices.Contains([]string{"language-error", "semantic-failure", "model-format-failure", "source-limit", "result-limit", "unexpected-cancellation", "cell-timeout", "worker-timeout", "step-limit", "infrastructure-failure"}, last):
			return fmt.Errorf("unexpected request status %q", last)
		case slices.Contains([]string{"language-error", "semantic-failure", "result-limit", "unexpected-cancellation", "cell-timeout", "worker-timeout", "step-limit"}, last) && r.WorkerMS == nil:
			return errors.New("worker failure without worker timing")
		}
		if first == "" {
			first = last
		}
		if i < len(st.Requests)-1 {
			if last != "language-error" || used {
				return errors.New("unexpected request after terminal failure")
			}
			repair = true
			used = true
		}
	}
	switch {
	case cell == len(t.Cells):
		if status != "success" && status != "infrastructure-failure" && status != "worker-timeout" || !st.TracePassed {
			return errors.New("invalid terminal status or trace for completed cells")
		}
	case len(st.Requests) == 0:
		if status != "infrastructure-failure" && status != "worker-timeout" || st.TracePassed {
			return errors.New("invalid terminal status before model requests")
		}
	default:
		if status != last || last == "ok" || last == "cancelled" || st.TracePassed && (status != "semantic-failure" || cell != len(t.Cells)-1) {
			return errors.New("invalid terminal status or trace")
		}
	}
	if first == "" && status != "success" {
		first = status
	}
	if st.FirstFailure != first {
		return errors.New("invalid first failure")
	}
	for k, n := range st.FailedCalls {
		if first != "language-error" || !slices.Contains([]string{"echo", "fail", "mark", "other"}, k) || n < 1 || n > frozenDryBudget.limits.Calls {
			return errors.New("invalid failed call count")
		}
	}
	return nil
}
