package orchestration

import (
	"crypto/sha256"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const dryConfigSHA = "5e15332e630835ce7130609aa89b9f33973844bb0ce306928b4d3d1d83bf2f09"

type pairedDesign struct {
	GroupOrders                                   []string
	Tasks, RepeatsPerTask, LanguageRetriesPerTask int
}

type dryConfig struct {
	pairedDesign
	Version  string
	TaskFile string
	Guides   map[string]string
	Digest   string
}

func loadDryConfig(dir string) (dryConfig, error) {
	data, err := os.ReadFile(filepath.Join(dir, "testdata", "paired-config-v1.json"))
	if err != nil {
		return dryConfig{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if digest != dryConfigSHA {
		return dryConfig{}, fmt.Errorf("paired-v1 config SHA-256 mismatch: %s", digest)
	}
	var cfg struct {
		Version  string
		TaskFile string
		Guides   map[string]string
		Design   pairedDesign
		Runtime  struct {
			MockTools                                                                                                                                         []string
			ParallelPerSession, CallsPerCell, CellTimeoutMs, ELPSMaxStepsPerCell, MaxSourceBytes, MaxResultBytes, AddressSpaceBytes, WorkerOperationTimeoutMs int
			AllowRealTools                                                                                                                                    bool
		}
	}
	if err := jsonv2.Unmarshal(data, &cfg, jsonv2.MatchCaseInsensitiveNames(true)); err != nil {
		return dryConfig{}, err
	}
	r := cfg.Runtime
	budget := dryBudget{MockLimits{Parallel: r.ParallelPerSession, Calls: r.CallsPerCell}, time.Duration(r.CellTimeoutMs) * time.Millisecond, int64(r.ELPSMaxStepsPerCell), r.MaxSourceBytes, r.MaxResultBytes}
	if budget != frozenDryBudget || r.AddressSpaceBytes != dryAddressLimit || time.Duration(r.WorkerOperationTimeoutMs)*time.Millisecond != dryWorkerTimeout || r.AllowRealTools || !slices.Equal(r.MockTools, []string{"echo", "fail", "mark"}) {
		return dryConfig{}, fmt.Errorf("frozen config and worker limits differ")
	}
	return dryConfig{pairedDesign: cfg.Design, Version: cfg.Version, TaskFile: cfg.TaskFile, Guides: cfg.Guides, Digest: digest}, nil
}
