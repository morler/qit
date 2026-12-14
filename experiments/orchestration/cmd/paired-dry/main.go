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
	case len(args) == 2 && args[0] == "--check-matrix-dry-log":
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		return orchestration.CheckPairedMatrixDry(f, ".")
	case len(args) == 2 && (args[0] == "--report-matrix" || args[0] == "--report-basalt"):
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		if args[0] == "--report-basalt" {
			return orchestration.ReportPairedBasalt(f, os.Stdout, ".")
		}
		return orchestration.ReportPairedFormal(f, os.Stdout, ".")
	case slices.Equal(args, []string{"--check-formal-sandbox"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.CheckPairedFormalSandbox(ctx, ".")
	case slices.Equal(args, []string{"--matrix-formal", "--allow-model-requests=576"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.RunPairedMatrixFormal(ctx, os.Stdout, ".")
	case slices.Equal(args, []string{"--matrix-basalt", "--allow-model-requests=576"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.RunPairedMatrixBasalt(ctx, os.Stdout, ".")
	case slices.Equal(args, []string{"--matrix-fixture"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.RunPairedMatrixFixture(ctx, os.Stdout, ".")
	case slices.Equal(args, []string{"--matrix-dry"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.WritePairedMatrixDry(ctx, os.Stdout, ".")
	case slices.Equal(args, []string{"--plan-basalt"}):
		return orchestration.WritePairedBasaltPlan(os.Stdout, ".")
	case slices.Equal(args, []string{"--plan"}):
		return orchestration.WritePairedPlan(os.Stdout, ".")
	case slices.Equal(args, []string{"--basalt-pilot"}):
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.BasaltPilot(ctx, os.Stdout, ".")
	case len(args) == 3 && args[0] == "--profile-pilot" && args[2] == "--allow-model-requests":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return orchestration.ProfilePilot(ctx, os.Stdout, ".", args[1])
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
		return errors.New("usage: paired-dry [--plan | --plan-basalt | --matrix-dry | --matrix-fixture | --check-formal-sandbox | --matrix-formal --allow-model-requests=576 | --matrix-basalt --allow-model-requests=576 | --report-matrix FILE | --report-basalt FILE | --check-matrix-dry-log FILE | --faults | --basalt-pilot | --strata-pilot | --profile-pilot {fast|reviewer} --allow-model-requests | --local-pilot URL | --check-log FILE | --check-fault-log FILE | --check-pilot-log FILE] (run in experiments/orchestration)")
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
	if len(args) == 4 && (args[0] == "pilot" || args[0] == "matrix-fixture" || args[0] == "matrix-formal") {
		index, err := strconv.Atoi(args[3])
		if err != nil {
			return err
		}
		if args[0] == "matrix-formal" {
			return orchestration.PairedFormalWorker(os.Stdin, os.Stdout, args[1], args[2], index)
		}
		if args[0] == "matrix-fixture" {
			return orchestration.PairedFixtureWorker(os.Stdin, os.Stdout, args[1], args[2], index)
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
