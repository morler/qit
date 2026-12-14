package orchestration

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestFormalReportRoundTrip(t *testing.T) {
	t.Parallel()
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		t.Fatal(err)
	}
	tasks := map[string]pairedTask{}
	for _, f := range fixtures {
		tasks[f.task.ID] = f.task
	}
	header, err := pairedMatrixHeader(plan, pairedFormalMode)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	err = writePairedFormal(t.Context(), &log, plan, pairedFormalHeader{pairedMatrixRecord: header, SourceRevision: strings.Repeat("a", 40), ExecutableSHA256: strings.Repeat("b", 64), GoVersion: "go1.27.5", Isolation: pairedIsolation, Snapshot: pilotSnapshot}, func(s pairedPlanSample, st *pilotStats) (string, error) {
		for _, c := range tasks[s.Task].Cells {
			st.Requests = append(st.Requests, pilotRequestStats{Attempt: c.ID, Status: c.Status, Model: pilotSnapshot, WorkerMS: new(int64(1))})
		}
		st.TracePassed = true
		return "success", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(log.String(), "\n")
	for _, tc := range []struct {
		name, data        string
		wantErr, accepted bool
		started           int
	}{
		{"full", log.String(), false, true, 216},
		{"missing complete", strings.Join(lines[:433], ""), false, false, 216},
		{"partial end", lines[0] + lines[1] + lines[2][:len(lines[2])-3], false, false, 1},
		{"fixture", strings.Replace(log.String(), pairedFormalMode, pairedFixtureMode, 1), true, false, 0},
		{"extra fragment", log.String() + "x", true, false, 0},
		{"duplicate start", lines[0] + lines[1] + lines[1], true, false, 0},
		{"wrong snapshot then continue", strings.Replace(log.String(), `"model":"`+pilotSnapshot, `"model":"other`, 1), true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var report bytes.Buffer
			err := ReportPairedFormal(strings.NewReader(tc.data), &report, ".")
			if tc.wantErr {
				if err == nil {
					t.Fatal("accepted invalid log")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Accepted bool
				Analysis pairedAnalysis
			}
			if err := json.Unmarshal(report.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, g := range got.Analysis.Groups {
				n += g.Started
			}
			if got.Accepted != tc.accepted || n != tc.started {
				t.Fatalf("accepted=%v started=%d", got.Accepted, n)
			}
		})
	}
}

func TestBasaltMatrixVersionAndLogSeparation(t *testing.T) {
	t.Parallel()
	plan, err := pairedBasalt.plan(".")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Version != "paired-basalt-v1" || plan.MaxRequests != 576 || len(plan.Samples) != 216 {
		t.Fatal("unexpected Basalt plan")
	}
	sample := plan.Samples[0]
	f, err := pairedWorkerTask(sample.ID, sample.Group, 0)
	if err != nil || f.task.ID != sample.Task {
		t.Fatalf("worker rejected Basalt sample: %v", err)
	}
	h, err := pairedMatrixHeader(plan, pairedBasalt.Mode)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	stop := errors.New("synthetic stop")
	err = writePairedFormal(t.Context(), &log, plan, pairedFormalHeader{pairedMatrixRecord: h, SourceRevision: strings.Repeat("a", 40), ExecutableSHA256: strings.Repeat("b", 64), GoVersion: "go1.27.5", Isolation: pairedIsolation, Snapshot: basaltModel}, func(s pairedPlanSample, st *pilotStats) (string, error) {
		st.FirstFailure = "infrastructure-failure"
		st.Requests = append(st.Requests, pilotRequestStats{Attempt: f.task.Cells[0].ID, Model: basaltModel, Status: st.FirstFailure})
		return st.FirstFailure, stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if err := ReportPairedBasalt(bytes.NewReader(log.Bytes()), &bytes.Buffer{}, "."); err != nil {
		t.Fatal(err)
	}
	if err := ReportPairedFormal(bytes.NewReader(log.Bytes()), &bytes.Buffer{}, "."); err == nil {
		t.Fatal("OpenAI report accepted Basalt evidence")
	}
}

func TestFormalValidateRepairAndInfra(t *testing.T) {
	t.Parallel()
	task := pairedTask{Cells: []pairedCell{{ID: "step", Status: "ok"}}}
	sample := pairedPlanSample{MaxRequests: 2}
	st := pilotStats{Requests: []pilotRequestStats{
		{Attempt: "step", Status: "language-error", Model: pilotSnapshot, WorkerMS: new(int64(2))},
		{Attempt: "step-repair", Status: "infrastructure-failure"},
	}, FirstFailure: "language-error"}
	if err := validateFormalResult(task, sample, "infrastructure-failure", st, pilotSnapshot); err != nil {
		t.Fatal(err)
	}
	st.Requests[1].Attempt = "step"
	if err := validateFormalResult(task, sample, "infrastructure-failure", st, pilotSnapshot); err == nil {
		t.Fatal("accepted repeated initial attempt")
	}
}

func TestFormalReportStopsAtSnapshotMismatch(t *testing.T) {
	t.Parallel()
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		t.Fatal(err)
	}
	h, err := pairedMatrixHeader(plan, pairedFormalMode)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	stop := errors.New("snapshot mismatch")
	err = writePairedFormal(t.Context(), &log, plan, pairedFormalHeader{pairedMatrixRecord: h, SourceRevision: strings.Repeat("a", 40), ExecutableSHA256: strings.Repeat("b", 64), GoVersion: "go1.27.5", Isolation: pairedIsolation, Snapshot: pilotSnapshot}, func(s pairedPlanSample, st *pilotStats) (string, error) {
		st.FirstFailure = "infrastructure-failure"
		st.Requests = append(st.Requests, pilotRequestStats{Attempt: fixtures[0].task.Cells[0].ID, Model: "other", Status: st.FirstFailure})
		return st.FirstFailure, stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err = ReportPairedFormal(bytes.NewReader(log.Bytes()), &report, "."); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(report.Bytes(), []byte(`"Accepted":false`)) || !bytes.Contains(report.Bytes(), []byte(`"Missing":`)) {
		t.Fatal("missing stopped-run evidence")
	}
}
