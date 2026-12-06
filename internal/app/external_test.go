package app

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/proc"
)

func TestChooseRunsPickerDetached(t *testing.T) {
	var cmd *exec.Cmd
	lines, ok := choose(func(c *exec.Cmd) error {
		cmd = c
		if c.SysProcAttr == nil || !c.SysProcAttr.Setpgid {
			t.Error("picker was not detached into its own process group")
		}
		return exec.ErrNotFound
	}, "cat", "cat", "@ ", strings.NewReader("x\n"))
	if ok || len(lines) != 0 || cmd == nil {
		t.Fatalf("choose = %q, %v; cmd = %v", lines, ok, cmd)
	}
}

func TestInterruptCommandStopsProcessGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30")
	proc.Detach(cmd, proc.Group)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Terminate(cmd.Process.Pid, 0) })
	stop := interruptCommand(cmd)
	defer stop()
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid == syscall.Getpgrp() {
		t.Fatalf("picker shares qit process group %d", pgid)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("picker survived SIGINT")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SIGINT did not stop the picker")
	}
}
