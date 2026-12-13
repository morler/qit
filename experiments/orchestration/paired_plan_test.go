package orchestration

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func planFixtureFiles() []string {
	return []string{
		"testdata/paired-config-v1.json",
		"testdata/paired-tasks-v1.json",
		"PAIRED.md",
		"guides/a.md",
		"guides/b.md",
		"guides/c.md",
		"paired_score.go",
	}
}

func copyFrozenPlanFiles(t *testing.T, dir string) {
	t.Helper()
	for _, rel := range planFixtureFiles() {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func planOutput(t *testing.T) pairedPlan {
	t.Helper()
	var out bytes.Buffer
	if err := WritePairedPlan(&out, "."); err != nil {
		t.Fatal(err)
	}
	var plan pairedPlan
	if err := jsonv2.Unmarshal(out.Bytes(), &plan, jsonv2.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestWritePairedPlanMatrix(t *testing.T) {
	t.Parallel()
	plan := planOutput(t)
	if plan.Version != "paired-v1" || plan.Pairs != 72 || len(plan.Samples) != 216 || plan.MaxRequests != 576 {
		t.Fatalf("got version %q pairs %d samples %d maxRequests %d", plan.Version, plan.Pairs, len(plan.Samples), plan.MaxRequests)
	}
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadPairedTasks(planTaskData(t))
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	ids := make(map[string]bool, len(plan.Samples))
	for n, s := range plan.Samples {
		r, i := n/(len(tasks)*3), (n/3)%len(tasks)
		if s.Task != tasks[i].ID || s.Repeat != r || s.MaxRequests != len(tasks[i].Cells)+cfg.LanguageRetriesPerTask {
			t.Errorf("sample %d: %+v", n, s)
		}
		if s.Position < 1 || s.Position > 3 {
			t.Errorf("sample %d: position %d", n, s.Position)
		}
		ids[s.ID] = true
		sum += s.MaxRequests
	}
	if len(ids) != 216 || sum != 576 || plan.MaxRequests != sum {
		t.Fatalf("unique ids %d, sum %d, plan maxRequests %d", len(ids), sum, plan.MaxRequests)
	}
	dryIDs := make(map[string]bool)
	for _, s := range dryPlan(cfg, dryFixtures(), false) {
		dryIDs[s.ID] = true
	}
	for _, s := range plan.Samples {
		if dryIDs[s.ID] || strings.HasPrefix(s.ID, "dry-") {
			t.Errorf("plan sample %q collides with dry-run id", s.ID)
		}
	}
}

func TestWritePairedPlanGroupOrders(t *testing.T) {
	t.Parallel()
	plan := planOutput(t)
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadPairedTasks(planTaskData(t))
	if err != nil {
		t.Fatal(err)
	}
	n := len(tasks)
	for r := range cfg.RepeatsPerTask {
		for i := range tasks {
			block := plan.Samples[r*n*3+i*3 : r*n*3+i*3+3]
			got := block[0].Group + block[1].Group + block[2].Group
			want := cfg.GroupOrders[(i+r)%len(cfg.GroupOrders)]
			if got != want {
				t.Errorf("task %s repeat %d: got order %s, want %s", tasks[i].ID, r, got, want)
			}
			for pos, s := range block {
				if s.Position != pos+1 || s.Group != string(want[pos]) || s.Task != tasks[i].ID || s.Repeat != r {
					t.Errorf("sample %d: %+v", r*n*3+i*3+pos, s)
				}
			}
		}
	}
}

func TestWritePairedPlanGroupBalance(t *testing.T) {
	t.Parallel()
	plan := planOutput(t)
	buckets := make(map[string]map[string]int)
	for _, s := range plan.Samples {
		key := s.Task + "/" + s.Group
		if buckets[key] == nil {
			buckets[key] = map[string]int{}
		}
		buckets[key][strings.Repeat("_", s.Position)]++
	}
	if len(buckets) != 36 {
		t.Fatalf("task/group buckets: %d", len(buckets))
	}
	for key, positions := range buckets {
		if len(positions) != 3 {
			t.Fatalf("%s: positions %v", key, positions)
		}
		for _, n := range positions {
			if n != 2 {
				t.Fatalf("%s: unbalanced positions %v", key, positions)
			}
		}
	}
}

func TestWritePairedPlanRejectsFrozenProblems(t *testing.T) {
	t.Parallel()
	t.Run("empty dir", func(t *testing.T) {
		var out bytes.Buffer
		if err := WritePairedPlan(&out, t.TempDir()); err == nil || out.Len() != 0 {
			t.Fatalf("got %v and output %q", err, out.String())
		}
	})
	t.Run("corrupt scorer", func(t *testing.T) {
		dir := t.TempDir()
		copyFrozenPlanFiles(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "paired_score.go"), []byte("package orchestration"), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := WritePairedPlan(&out, dir)
		if err == nil || out.Len() != 0 || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("got %v and output %q", err, out.String())
		}
	})
	t.Run("missing tasks", func(t *testing.T) {
		dir := t.TempDir()
		copyFrozenPlanFiles(t, dir)
		if err := os.Remove(filepath.Join(dir, "testdata", "paired-tasks-v1.json")); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := WritePairedPlan(&out, dir); err == nil || out.Len() != 0 {
			t.Fatalf("got %v and output %q", err, out.String())
		}
	})
}

func planTaskData(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/paired-tasks-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}
