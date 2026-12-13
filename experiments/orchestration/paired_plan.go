package orchestration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const taskSHA = "6796da41313bb2c9e502c696814aab14567d057e5315d8037c888436d12fe741"

type pairedPlan struct {
	Version     string             `json:"version"`
	Pairs       int                `json:"pairs"`
	MaxRequests int                `json:"maxRequests"`
	SHA256      map[string]string  `json:"sha256"`
	Samples     []pairedPlanSample `json:"samples"`
}

type pairedPlanSample struct {
	Repeat      int    `json:"repeat"`
	MaxRequests int    `json:"maxRequests"`
	ID          string `json:"sampleId"`
	Task        string `json:"taskId"`
	Group       string `json:"group"`
	Position    int    `json:"position"`
}

func WritePairedPlan(out io.Writer, dir string) error {
	plan, err := loadPairedPlan(dir)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(plan)
}

func loadPairedPlan(dir string) (pairedPlan, error) {
	cfg, err := loadDryConfig(dir)
	if err != nil {
		return pairedPlan{}, err
	}
	plan := pairedPlan{Version: cfg.Version, SHA256: map[string]string{"testdata/paired-config-v1.json": cfg.Digest}}
	for _, f := range []struct{ path, digest string }{
		{"PAIRED.md", "cad064b0b7186eb54214e73dd2d09a437acba5814ca9242bb89798a19d417aae"},
		{cfg.Guides["A"], "7eb4c0d0d4d6b162e23f535f33e16f83cb9e62b7b87615dc7d1076ec1f87efcc"},
		{cfg.Guides["B"], "c0755fd3e490659db8adee58b8793f26a3365d77d761e6af45bef78cb33e623c"},
		{cfg.Guides["C"], "5ac3730be0c1c6334b29e82adc5cf8ce38ef77db8431dc7cefde3649eea780a3"},
		{"paired_score.go", "dc526d9489639001fbf9aaeaea66af1139ff3fb5a7cde63fa41dbe86c5c01ed0"},
	} {
		if _, err := readPairedFrozen(dir, f.path, f.digest); err != nil {
			return pairedPlan{}, err
		}
		plan.SHA256[f.path] = f.digest
	}
	data, err := readPairedFrozen(dir, cfg.TaskFile, taskSHA)
	if err != nil {
		return pairedPlan{}, err
	}
	tasks, err := loadPairedTasks(data)
	if err != nil {
		return pairedPlan{}, err
	}
	if len(tasks) != cfg.Tasks {
		return pairedPlan{}, fmt.Errorf("frozen task count: got %d, want %d", len(tasks), cfg.Tasks)
	}
	plan.SHA256[cfg.TaskFile] = taskSHA
	plan.Pairs = len(tasks) * cfg.RepeatsPerTask
	for r := range cfg.RepeatsPerTask {
		for i, task := range tasks {
			order := cfg.GroupOrders[(i+r)%len(cfg.GroupOrders)]
			maxRequests := len(task.Cells) + cfg.LanguageRetriesPerTask
			for pos, group := range order {
				plan.Samples = append(plan.Samples, pairedPlanSample{
					Repeat: r, MaxRequests: maxRequests, ID: fmt.Sprintf("%s-%s-r%d-%c", cfg.Version, task.ID, r, group),
					Task: task.ID, Group: string(group), Position: pos + 1,
				})
				plan.MaxRequests += maxRequests
			}
		}
	}
	return plan, nil
}

func readPairedFrozen(dir, path, want string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		return nil, err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		return nil, fmt.Errorf("paired-v1 %s SHA-256 mismatch: %s", path, got)
	}
	return data, nil
}
