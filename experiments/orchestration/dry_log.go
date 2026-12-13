package orchestration

import (
	"bufio"
	"bytes"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"runtime"
)

type dryHeader struct {
	Kind                     string    `json:"kind"`
	Version                  string    `json:"version"`
	Mode                     string    `json:"mode"`
	Model                    string    `json:"model,omitempty"`
	ConfigSHA256             string    `json:"configSHA256"`
	Scorer                   string    `json:"scorer"`
	GroupOrders              [6]string `json:"groupOrders"`
	Tools                    [3]string `json:"tools"`
	ParallelPerSession       int       `json:"parallelPerSession"`
	CallsPerCell             int       `json:"callsPerCell"`
	CellTimeoutMS            int64     `json:"cellTimeoutMs"`
	ELPSMaxStepsPerCell      int64     `json:"elpsMaxStepsPerCell"`
	MaxSourceBytes           int       `json:"maxSourceBytes"`
	MaxResultBytes           int       `json:"maxResultBytes"`
	AddressSpaceBytes        int       `json:"addressSpaceBytes"`
	WorkerOperationTimeoutMS int64     `json:"workerOperationTimeoutMs"`
	GoVersion                string    `json:"goVersion"`
}

type dryComplete struct {
	Kind       string `json:"kind"`
	Samples    *int   `json:"samples"`
	Unexpected *int   `json:"unexpected"`
}

func CheckDryLog(r io.Reader, dir string, faults bool) error {
	return checkPairedLog(r, dir, faults, false)
}

func CheckPilotLog(r io.Reader, dir string) error {
	return checkPairedLog(r, dir, false, true)
}

func checkPairedLog(r io.Reader, dir string, faults, pilot bool) error {
	cfg, err := loadDryConfig(dir)
	if err != nil {
		return err
	}
	scan := bufio.NewScanner(r)
	scan.Split(dryLogLine)
	line := 0
	next := func(v any) error {
		line++
		if !scan.Scan() {
			if err := scan.Err(); err != nil {
				return fmt.Errorf("line %d: %w", line, err)
			}
			return fmt.Errorf("line %d: incomplete dry log", line)
		}
		if err := jsonv2.Unmarshal(scan.Bytes(), v, jsonv2.RejectUnknownMembers(true)); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		return nil
	}
	var h dryHeader
	if err := next(&h); err != nil {
		return err
	}
	want := makeDryHeader(cfg)
	want.GoVersion = h.GoVersion
	if pilot {
		want.Mode = pilotMode
	}
	if h.GoVersion == "" || h != want {
		return fmt.Errorf("line %d: unexpected dry log header", line)
	}
	samples := dryPlan(cfg, dryFixtures(), faults)
	for _, s := range samples {
		if pilot {
			s.ID = "pilot-" + s.ID
		}
		for _, kind := range []string{"start", "end"} {
			var record dryRecord
			if err := next(&record); err != nil {
				return err
			}
			status := ""
			if kind == "end" {
				status = expectedDryStatus(s.Scenario)
			}
			want := dryRecord{Kind: kind, drySample: drySample{Group: s.Group, ID: s.ID, Task: s.Task, Position: s.Position}, Status: status}
			if record != want {
				return fmt.Errorf("line %d: expected %s for %s with status %q", line, kind, s.ID, status)
			}
		}
	}
	var done dryComplete
	if err := next(&done); err != nil {
		return err
	}
	if done.Kind != "complete" || done.Samples == nil || *done.Samples != len(samples) || done.Unexpected == nil || *done.Unexpected != 0 {
		return fmt.Errorf("line %d: invalid dry log completion", line)
	}
	if scan.Scan() {
		return fmt.Errorf("line %d: unexpected record after completion", line+1)
	}
	return scan.Err()
}

func dryLogLine(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) != 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func makeDryHeader(c dryConfig) dryHeader {
	b := frozenDryBudget
	return dryHeader{
		Kind: "header", Version: c.Version, Mode: "offline-dry-run", ConfigSHA256: c.Digest,
		GoVersion: runtime.Version(), Tools: [3]string{"echo", "fail", "mark"}, Scorer: "paired-v1", GroupOrders: [6]string(c.GroupOrders),
		ParallelPerSession: b.limits.Parallel, CallsPerCell: b.limits.Calls, CellTimeoutMS: b.timeout.Milliseconds(),
		ELPSMaxStepsPerCell: b.steps, MaxSourceBytes: b.sourceBytes, MaxResultBytes: b.resultBytes,
		AddressSpaceBytes: dryAddressLimit, WorkerOperationTimeoutMS: dryWorkerTimeout.Milliseconds(),
	}
}
