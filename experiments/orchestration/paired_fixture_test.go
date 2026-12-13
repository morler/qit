package orchestration

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestPairedFixtureSources(t *testing.T) {
	t.Parallel()
	fixtures, err := pairedFixtures()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		for _, group := range []string{"A", "B", "C"} {
			t.Run(f.task.ID+"/"+group, func(t *testing.T) {
				id := f.task.ID + "-" + group
				reply := executeDry(t.Context(), frozenDryBudget, f, id, group, "normal")
				score := scorePaired(f.task, group, id, reply.Outcomes, reply.traceEvents(), reply.Marks)
				if reply.Failure != "" || !score.passed() {
					t.Fatalf("failure=%s score=%+v outcomes=%+v trace=%+v marks=%+v", reply.Failure, score, reply.Outcomes, reply.Trace, reply.Marks)
				}
			})
		}
	}
}

func TestPairedFixtureWorkerRejectsUntrustedSource(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := PairedFixtureWorker(strings.NewReader("\"return 1;\"\n"), &out, "paired-v1-seq-echo-then-mark-r0-A", "A", 0)
	if err == nil || out.String() != "\"ready\"\n" {
		t.Fatalf("matrix worker accepted non-fixture source: %v, %q", err, out.String())
	}
	out.Reset()
	if err := PairedFixtureWorker(strings.NewReader(""), &out, basaltSamplePrefix+"probe", "A", 0); err == nil || out.Len() != 0 {
		t.Fatalf("matrix worker accepted a trial sample ID: %v, %q", err, out.String())
	}
}

func TestPairedMatrixFixture(t *testing.T) {
	t.Parallel()
	exe := pilotTestBinary(t)
	cmd := exec.CommandContext(t.Context(), exe, "--matrix-fixture")
	data, err := cmd.Output()
	if err != nil {
		for line := range bytes.SplitSeq(data, []byte{'\n'}) {
			if bytes.Contains(line, []byte("\"kind\":\"end\"")) && !bytes.Contains(line, []byte("\"status\":\"success\"")) {
				t.Logf("%s", line)
			}
		}
		t.Fatal(err)
	}
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	want, err := pairedMatrixHeader(plan, pairedFixtureMode)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var header pairedMatrixRecord
	if err := dec.Decode(&header); err != nil || header != want {
		t.Fatalf("header: %+v, %v", header, err)
	}
	requests, cancelled := 0, 0
	for _, sample := range plan.Samples {
		for _, kind := range []string{"start", "end"} {
			var rec struct {
				pairedPlanSample
				Kind, Status string
				Stats        pilotStats
			}
			if err := dec.Decode(&rec); err != nil || rec.Kind != kind || rec.pairedPlanSample != sample {
				t.Fatalf("%s %s: %+v, %v", kind, sample.ID, rec, err)
			}
			if kind == "start" {
				continue
			}
			if rec.Status != "success" || rec.Stats.FirstFailure != "" || len(rec.Stats.Requests) != sample.MaxRequests-1 {
				t.Fatalf("unexpected sample result: %s %+v", rec.Status, rec.Stats)
			}
			for _, req := range rec.Stats.Requests {
				requests++
				if req.WorkerMS == nil || req.Usage.Input == nil || *req.Usage.Input != 3 || req.Usage.Output == nil || *req.Usage.Output != 2 {
					t.Fatalf("missing worker or usage for %s: %+v", sample.ID, req)
				}
				if req.Status == "cancelled" {
					cancelled++
				}
			}
		}
	}
	var complete struct {
		Kind                string
		Samples, Unexpected int
	}
	if err := dec.Decode(&complete); err != nil || complete.Kind != "complete" || complete.Samples != 216 || complete.Unexpected != 0 || requests != 360 || cancelled != 36 {
		t.Fatalf("complete: %+v, requests=%d cancelled=%d err=%v", complete, requests, cancelled, err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("data after complete: %v", err)
	}
	if CheckPairedMatrixDry(bytes.NewReader(data), ".") == nil {
		t.Fatal("fixture results were accepted as scheduling-only dry records")
	}
}
