package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/paul-nameless/qit/experiments/orchestration"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) > 1 && args[0] == "--launch":
		return orchestration.DryLaunch(args[1:])
	case len(args) > 1 && args[0] == "--worker":
		return worker(args[1:])
	case len(args) == 2 && (args[0] == "--check-log" || args[0] == "--check-fault-log" || args[0] == "--check-pilot-log"):
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		if args[0] == "--check-pilot-log" {
			return orchestration.CheckPilotLog(f, ".")
		}
		return orchestration.CheckDryLog(f, ".", args[0] == "--check-fault-log")
	case slices.Equal(args, []string{"--basalt-pilot"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.BasaltPilot(ctx, os.Stdout, ".")
	case slices.Equal(args, []string{"--strata-pilot"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.StrataPilot(ctx, os.Stdout, ".")
	case len(args) == 2 && args[0] == "--local-pilot":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.LocalPilot(ctx, os.Stdout, ".", args[1])
	case len(args) == 0 || slices.Equal(args, []string{"--faults"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.DryRun(ctx, os.Stdout, ".", len(args) == 1)
	default:
		return errors.New("usage: paired-dry [--faults | --basalt-pilot | --strata-pilot | --local-pilot URL | --check-log FILE | --check-fault-log FILE | --check-pilot-log FILE] (run in experiments/orchestration)")
	}
}

func worker(args []string) error {
	probe := slices.Equal(args, []string{"check"})
	if err := orchestration.DryCheckWorker(probe); err != nil {
		return err
	}
	if probe {
		_, err := fmt.Fprintln(os.Stdout, "ok")
		return err
	}
	if len(args) == 4 && args[0] == "pilot" {
		index, err := strconv.Atoi(args[3])
		if err != nil {
			return err
		}
		return orchestration.PilotWorker(os.Stdin, os.Stdout, args[1], args[2], index)
	}
	if len(args) != 5 || args[0] != "sample" {
		return errors.New("invalid fixed worker arguments")
	}
	index, err := strconv.Atoi(args[4])
	if err != nil {
		return err
	}
	if args[3] == "worker-timeout" {
		if _, err := fmt.Fprintln(os.Stdout, "ready"); err != nil {
			return err
		}
		<-time.After(time.Minute)
		return errors.New("timeout probe was not terminated")
	}
	data, err := orchestration.DryWorker(args[1], args[2], args[3], index)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}
