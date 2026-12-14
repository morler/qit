package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
)

const pairedFormalMode = "paired-matrix-formal"
const pairedEndpoint = "https://api.openai.com/v1/responses"
const pairedIsolation = "bwrap-linux-amd64-v1"

type pairedResult struct {
	Status string     `json:"status"`
	Stats  pilotStats `json:"stats"`
}

type pairedFormalHeader struct {
	pairedMatrixRecord
	SourceRevision, GoVersion, ExecutableSHA256, Isolation, Snapshot string
	Modified                                                         bool
}

type pairedFormalEnd struct {
	pairedMatrixRecord
	Stats   pilotStats `json:"stats"`
	Aborted bool       `json:"aborted,omitempty"`
}

type pairedRun struct {
	Mode, Endpoint, Snapshot string
}

var pairedOpenAI = pairedRun{pairedFormalMode, pairedEndpoint, pilotSnapshot}
var pairedBasalt = pairedRun{"paired-matrix-basalt-v1", "http://127.0.0.1:8009/v1/responses", basaltModel}

func (r pairedRun) plan(dir string) (pairedPlan, error) {
	p, err := loadPairedPlan(dir)
	if err != nil || r != pairedBasalt {
		return p, err
	}
	const path = "testdata/paired-basalt-v1.json"
	const digest = "4c9e7fccb02271101b23331d29148de48e0e68dc915f0b3196986fe82b6aebbd"
	if _, err := readPairedFrozen(dir, path, digest); err != nil {
		return pairedPlan{}, err
	}
	base, err := pairedMatrixHeader(p, pairedFormalMode)
	if err != nil || base.PlanSHA256 != "6fab58ccfb7618895da2be37fd94b6c43303e880d69027450dfa430c80e28b56" {
		return pairedPlan{}, errors.New("Basalt matrix requires the frozen paired-v1 plan")
	}
	p.SHA256[path] = digest
	p.Version = "paired-basalt-v1"
	for i := range p.Samples {
		p.Samples[i].ID = p.Version + strings.TrimPrefix(p.Samples[i].ID, "paired-v1")
	}
	return p, nil
}

func WritePairedBasaltPlan(out io.Writer, dir string) error {
	plan, err := pairedBasalt.plan(dir)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(plan)
}

func RunPairedMatrixFormal(ctx context.Context, out io.Writer, dir string) error {
	return pairedOpenAI.run(ctx, out, dir)
}

func RunPairedMatrixBasalt(ctx context.Context, out io.Writer, dir string) error {
	return pairedBasalt.run(ctx, out, dir)
}

func (r pairedRun) run(ctx context.Context, out io.Writer, dir string) error {
	plan, err := r.plan(dir)
	if err != nil {
		return err
	}
	if plan.MaxRequests != 576 {
		return errors.New("formal matrix request budget differs from authorization")
	}
	header, err := makePairedFormalHeader(plan, r)
	if err != nil {
		return err
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		return err
	}
	guides := make(map[string]string, 3)
	for _, group := range []string{"A", "B", "C"} {
		path := "guides/" + strings.ToLower(group) + ".md"
		guide, err := readPairedFrozen(dir, path, plan.SHA256[path])
		if err != nil {
			return err
		}
		guides[group] = pilotInstruction + "\n\n" + string(guide)
	}
	if err := verifyPairedFormalWorkers(ctx, fixtures); err != nil {
		return err
	}
	model := pilotModel{endpoint: r.Endpoint, snapshot: r.Snapshot, client: newPilotClient()}
	if r == pairedOpenAI {
		key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		if key == "" || strings.ContainsAny(key, "\r\n") {
			return errors.New("set OPENAI_API_KEY for the frozen OpenAI endpoint")
		}
		model.headers = http.Header{"Authorization": {"Bearer " + key}}
	}
	indices := make(map[string]int, len(fixtures))
	for i, f := range fixtures {
		indices[f.task.ID] = i
	}
	return writePairedFormal(ctx, out, plan, header, func(s pairedPlanSample, stats *pilotStats) (string, error) {
		idx := indices[s.Task]
		sample := drySample{ID: s.ID, Task: s.Task, Group: s.Group, Index: idx, Matrix: true, Formal: true}
		return runPilotSample(ctx, model, guides[s.Group], sample, fixtures[idx], stats)
	})
}

func makePairedFormalHeader(plan pairedPlan, run pairedRun) (pairedFormalHeader, error) {
	base, err := pairedMatrixHeader(plan, run.Mode)
	if err != nil {
		return pairedFormalHeader{}, err
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return pairedFormalHeader{}, errors.New("missing formal binary build info")
	}
	if !version.IsValid(info.GoVersion) || version.Compare(info.GoVersion, "go1.27.4") < 0 {
		return pairedFormalHeader{}, errors.New("formal matrix requires Go 1.27.4 or newer")
	}
	header := pairedFormalHeader{pairedMatrixRecord: base, GoVersion: info.GoVersion, Snapshot: run.Snapshot, Isolation: pairedIsolation}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			header.SourceRevision = s.Value
		case "vcs.modified":
			header.Modified = s.Value == "true"
		}
	}
	if !formalHex(header.SourceRevision, 40) || header.Modified {
		return pairedFormalHeader{}, errors.New("formal matrix requires a binary built from a clean Git revision with VCS metadata")
	}
	path, err := os.Executable()
	if err != nil {
		return pairedFormalHeader{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return pairedFormalHeader{}, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return pairedFormalHeader{}, err
	}
	header.ExecutableSHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	return header, nil
}

func writePairedFormal(ctx context.Context, out io.Writer, plan pairedPlan, header pairedFormalHeader, run func(pairedPlanSample, *pilotStats) (string, error)) error {
	log := json.NewEncoder(out)
	if err := log.Encode(header); err != nil {
		return err
	}
	for _, s := range plan.Samples {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := log.Encode(pairedMatrixRecord{Kind: "start", pairedPlanSample: &s}); err != nil {
			return err
		}
		stats := pilotStats{Requests: []pilotRequestStats{}}
		status, runErr := run(s, &stats)
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if len(stats.Requests) > s.MaxRequests {
			return fmt.Errorf("sample %s exceeded the frozen request budget", s.ID)
		}
		if err := log.Encode(pairedFormalEnd{pairedMatrixRecord: pairedMatrixRecord{Kind: "end", pairedPlanSample: &s, Status: status}, Stats: stats, Aborted: runErr != nil}); err != nil {
			return err
		}
		if runErr != nil {
			return runErr
		}
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return log.Encode(pairedMatrixRecord{Kind: "complete", Samples: len(plan.Samples)})
}

func pairedWorkerTask(sample, group string, index int) (dryFixture, error) {
	tasks, err := loadPairedTasks(pairedFixtureTaskData)
	if err != nil {
		return dryFixture{}, err
	}
	if index >= 0 && index < len(tasks) && (group == "A" || group == "B" || group == "C") {
		for repeat := range 6 {
			suffix := fmt.Sprintf("-%s-r%d-%s", tasks[index].ID, repeat, group)
			if sample == "paired-v1"+suffix || sample == "paired-basalt-v1"+suffix {
				return dryFixture{task: tasks[index]}, nil
			}
		}
	}
	return dryFixture{}, errors.New("unknown formal sample")
}

func PairedFormalWorker(in io.Reader, out io.Writer, sample, group string, index int) error {
	f, err := pairedWorkerTask(sample, group, index)
	if err != nil {
		return err
	}
	return runFixtureWorker(in, out, sample, group, f, true)
}

func CheckPairedFormalSandbox(ctx context.Context, dir string) error {
	if _, err := loadPairedPlan(dir); err != nil {
		return err
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		return err
	}
	return verifyPairedFormalWorkers(ctx, fixtures)
}

func verifyPairedFormalWorkers(ctx context.Context, fixtures []dryFixture) error {
	if err := verifyDrySandbox(ctx); err != nil {
		return err
	}
	for i, f := range fixtures {
		for _, cell := range f.task.Cells {
			if !cell.CancelOnStart {
				continue
			}
			for _, group := range []string{"A", "B", "C"} {
				sample := drySample{ID: fmt.Sprintf("paired-v1-%s-r0-%s", f.task.ID, group), Group: group, Index: i, Formal: true}
				if err := verifyPairedWorker(ctx, sample, f); err != nil {
					return fmt.Errorf("formal worker %s: %w", group, err)
				}
			}
			return nil
		}
	}
	return errors.New("frozen tasks lack a cancellation preflight fixture")
}

func verifyPairedWorker(ctx context.Context, sample drySample, f dryFixture) error {
	pipe, err := openPilotPipe(ctx, sample)
	if err != nil {
		return err
	}
	defer pipe.close()
	var reply dryReply
	var outcomes []pairedOutcome
	for _, source := range f.sources[sample.Group] {
		reply = dryReply{}
		if err := pipe.exchange(&source, &reply); err != nil {
			return err
		}
		if reply.Failure != "" || len(reply.Outcomes) != 1 {
			return errors.New("fixed formal worker preflight failed")
		}
		outcomes = append(outcomes, reply.Outcomes...)
	}
	if !scorePaired(f.task, sample.Group, sample.ID, outcomes, reply.traceEvents(), reply.Marks).passed() {
		return errors.New("fixed formal worker preflight score mismatch")
	}
	return pipe.finish()
}
