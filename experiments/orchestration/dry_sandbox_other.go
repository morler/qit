//go:build !linux || !amd64

package orchestration

import (
	"context"
	"errors"
)

func dryUnsupported() error                                    { return errors.New("dry sandbox requires Linux amd64") }
func runDrySandbox(context.Context, ...string) ([]byte, error) { return nil, dryUnsupported() }
func DryLaunch([]string) error                                 { return dryUnsupported() }
func DryCheckWorker(bool) error                                { return dryUnsupported() }
