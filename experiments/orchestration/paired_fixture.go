package orchestration

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
)

//go:embed testdata/paired-tasks-v1.json
var pairedFixtureTaskData []byte

const pairedFixtureMode = "paired-matrix-fixture"

func pairedFixtures() ([]dryFixture, error) {
	if fmt.Sprintf("%x", sha256.Sum256(pairedFixtureTaskData)) != taskSHA {
		return nil, errors.New("embedded paired tasks differ from frozen tasks")
	}
	tasks, err := loadPairedTasks(pairedFixtureTaskData)
	if err != nil {
		return nil, err
	}
	fixtures := make([]dryFixture, 0, len(tasks))
	for _, task := range tasks {
		sources := pairedFixtureSources[task.ID]
		for _, group := range []string{"A", "B", "C"} {
			if len(sources[group]) != len(task.Cells) {
				return nil, fmt.Errorf("missing fixed sources for %s/%s", task.ID, group)
			}
		}
		fixtures = append(fixtures, dryFixture{task: task, sources: sources})
	}
	return fixtures, nil
}

func PairedFixtureWorker(in io.Reader, out io.Writer, sample, group string, index int) error {
	fixtures, err := pairedFixtures()
	if err != nil {
		return err
	}
	if index < 0 || index >= len(fixtures) || !strings.HasPrefix(sample, "paired-v1-"+fixtures[index].task.ID+"-r") || !strings.HasSuffix(sample, "-"+group) {
		return errors.New("unknown paired fixture sample")
	}
	return runFixtureWorker(in, out, sample, group, fixtures[index], false)
}

func RunPairedMatrixFixture(ctx context.Context, out io.Writer, dir string) error {
	plan, err := loadPairedPlan(dir)
	if err != nil {
		return err
	}
	fixtures, err := pairedFixtures()
	if err != nil {
		return err
	}
	indices := make(map[string]int, len(fixtures))
	for i, f := range fixtures {
		indices[f.task.ID] = i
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
	if err := verifyDrySandbox(ctx); err != nil {
		return err
	}
	log := json.NewEncoder(out)
	header, err := pairedMatrixHeader(plan, pairedFixtureMode)
	if err != nil {
		return err
	}
	if err := log.Encode(header); err != nil {
		return err
	}
	failed := 0
	for _, s := range plan.Samples {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := log.Encode(pairedMatrixRecord{Kind: "start", pairedPlanSample: &s}); err != nil {
			return err
		}
		idx, ok := indices[s.Task]
		if !ok {
			return fmt.Errorf("unknown matrix task %s", s.Task)
		}
		sample := drySample{ID: s.ID, Task: s.Task, Group: s.Group, Index: idx, Matrix: true}
		stats := pilotStats{Requests: []pilotRequestStats{}}
		status, err := runPairedFixtureSample(ctx, sample, fixtures[idx], guides[s.Group], &stats)
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		if logErr := log.Encode(struct {
			pairedMatrixRecord
			Stats pilotStats `json:"stats"`
		}{pairedMatrixRecord{Kind: "end", pairedPlanSample: &s, Status: status}, stats}); logErr != nil {
			return logErr
		}
		if err != nil {
			return err
		}
		if len(stats.Requests) >= s.MaxRequests {
			return fmt.Errorf("fixed sample %s exceeded its non-repair request budget", s.ID)
		}
		if status != "success" {
			failed++
		}
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := log.Encode(map[string]any{"kind": "complete", "samples": len(plan.Samples), "unexpected": failed}); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d matrix fixture samples failed", failed)
	}
	return nil
}

func runPairedFixtureSample(ctx context.Context, sample drySample, f dryFixture, guide string, stats *pilotStats) (string, error) {
	var count atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(count.Add(1)) - 1
		if i >= len(f.task.Cells) || r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic-pilot" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req struct {
			Model, Instructions string
			MaxOutputTokens     int `json:"max_output_tokens"`
			Store               *bool
			Stream              bool
			Tools               json.RawMessage
			Include             []string
			Reasoning           struct{ Effort, Summary string }
			Input               []struct {
				Type      string
				Role      string
				Content   json.RawMessage
				Encrypted string `json:"encrypted_content"`
			}
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, dryWireLimit))
		if err := dec.Decode(&req); err != nil || req.Model != pilotSnapshot || req.Instructions != guide || len(req.Input) != 3*i+1 ||
			req.MaxOutputTokens != 4096 || req.Store == nil || *req.Store || !req.Stream || len(req.Tools) != 0 ||
			!slices.Equal(req.Include, []string{"reasoning.encrypted_content"}) || req.Reasoning.Effort != "low" || req.Reasoning.Summary != "auto" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		msg := req.Input[len(req.Input)-1]
		var content string
		if json.Unmarshal(msg.Content, &content) != nil || msg.Role != "user" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if i > 0 {
			var feedback struct{ Status string }
			prefix, prompt, ok := strings.Cut(content, "\n\n")
			if !ok || json.Unmarshal([]byte(prefix), &feedback) != nil || feedback.Status != f.task.Cells[i-1].Status || req.Input[len(req.Input)-2].Role != "assistant" || req.Input[len(req.Input)-3].Type != "reasoning" || req.Input[len(req.Input)-3].Encrypted != "synthetic-replay" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			content = prompt
		}
		if content != f.task.Cells[i].Prompt {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		event := map[string]any{"type": "response.completed", "response": map[string]any{
			"model": pilotSnapshot, "status": "completed", "usage": map[string]int{"input_tokens": 3, "output_tokens": 2}, "output": []any{
				map[string]string{"type": "reasoning", "encrypted_content": "synthetic-replay"},
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": f.sources[sample.Group][i]}}},
			},
		}}
		data, err := json.Marshal(event)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", data)
	}))
	server.Config.ReadTimeout = dryWorkerTimeout
	server.Config.WriteTimeout = dryWorkerTimeout
	server.Start()
	defer server.Close()
	model, err := newPilotModel(server.URL + "/v1/responses")
	if err != nil {
		return "infrastructure-failure", err
	}
	return runPilotSample(ctx, model, guide, sample, f, stats)
}
