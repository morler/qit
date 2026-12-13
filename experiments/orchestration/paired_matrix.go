package orchestration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
)

type pairedMatrixRecord struct {
	Kind       string `json:"kind"`
	Mode       string `json:"mode,omitempty"`
	PlanSHA256 string `json:"planSHA256,omitempty"`
	*pairedPlanSample
	Status  string `json:"status,omitempty"`
	Samples int    `json:"samples,omitempty"`
}

func WritePairedMatrixDry(ctx context.Context, out io.Writer, dir string) error {
	log := json.NewEncoder(out)
	return pairedMatrixDry(dir, func(record pairedMatrixRecord) error {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		return log.Encode(record)
	})
}

func CheckPairedMatrixDry(in io.Reader, dir string) error {
	scan := bufio.NewScanner(in)
	scan.Split(dryLogLine)
	line := 0
	err := pairedMatrixDry(dir, func(want pairedMatrixRecord) error {
		line++
		if !scan.Scan() {
			if err := scan.Err(); err != nil {
				return fmt.Errorf("line %d: %w", line, err)
			}
			return fmt.Errorf("line %d: incomplete matrix dry log", line)
		}
		data, err := json.Marshal(want)
		if err != nil {
			return err
		}
		if !bytes.Equal(scan.Bytes(), data) {
			return fmt.Errorf("line %d: unexpected matrix dry record; expected %s", line, want.Kind)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if scan.Scan() {
		return fmt.Errorf("line %d: unexpected record after completion", line+1)
	}
	return scan.Err()
}

func pairedMatrixDry(dir string, record func(pairedMatrixRecord) error) error {
	plan, err := loadPairedPlan(dir)
	if err != nil {
		return err
	}
	header, err := pairedMatrixHeader(plan, "paired-matrix-dry")
	if err != nil {
		return err
	}
	if err := record(header); err != nil {
		return err
	}
	for _, s := range plan.Samples {
		if err := record(pairedMatrixRecord{Kind: "start", pairedPlanSample: &s}); err != nil {
			return err
		}
		if err := record(pairedMatrixRecord{Kind: "end", pairedPlanSample: &s, Status: "simulated"}); err != nil {
			return err
		}
	}
	return record(pairedMatrixRecord{Kind: "complete", Samples: len(plan.Samples)})
}

func pairedMatrixHeader(plan pairedPlan, mode string) (pairedMatrixRecord, error) {
	digest := sha256.New()
	if err := json.NewEncoder(digest).Encode(plan); err != nil {
		return pairedMatrixRecord{}, err
	}
	return pairedMatrixRecord{Kind: "header", Mode: mode, PlanSHA256: fmt.Sprintf("%x", digest.Sum(nil))}, nil
}
