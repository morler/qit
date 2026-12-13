package orchestration

import (
	"context"
	"fmt"
)

const dryAddressLimit = 1 << 30

func verifyDrySandbox(ctx context.Context) error {
	data, err := runDrySandbox(ctx, "check")
	if err != nil {
		return fmt.Errorf("dry sandbox check: %w", err)
	}
	if string(data) != "ok\n" {
		return fmt.Errorf("unexpected dry sandbox check response")
	}
	return nil
}

func invokeDryWorker(ctx context.Context, sample drySample) ([]byte, error) {
	if sample.Scenario == "request-failure" {
		return nil, fmt.Errorf("fixed fake request failed")
	}
	return runDrySandbox(ctx, "sample", sample.ID, sample.Group, sample.Scenario, fmt.Sprint(sample.Index))
}
