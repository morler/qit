//go:build !linux || !amd64

package orchestration

import (
	"context"
	"errors"
	"os/exec"
)

func pilotCommand(context.Context, drySample) (*exec.Cmd, error) { return nil, dryUnsupported() }

func dryUnsupported() error                                    { return errors.New("dry sandbox requires Linux amd64") }
func runDrySandbox(context.Context, ...string) ([]byte, error) { return nil, dryUnsupported() }
func DryLaunch([]string) error                                 { return dryUnsupported() }
func DryCheckWorker(bool) error                                { return dryUnsupported() }
