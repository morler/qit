package orchestration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"
)

const dryBwrap = "/usr/bin/bwrap"

func pilotCommand(ctx context.Context, sample drySample) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	mode := "pilot"
	if sample.Formal {
		mode = "matrix-formal"
	} else if sample.Matrix {
		mode = "matrix-fixture"
	}
	cmd := exec.CommandContext(ctx, self, "--launch", mode, sample.ID, sample.Group, fmt.Sprint(sample.Index))
	cmd.Env = []string{}
	return cmd, nil
}

func runDrySandbox(parent context.Context, args ...string) ([]byte, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, dryWorkerTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, append([]string{"--launch"}, args...)...)
	cmd.Env = []string{}
	cmd.WaitDelay = time.Second
	var out dryWire
	cmd.Stdout = &out
	if len(args) == 1 && args[0] == "check" {
		f, err := os.Open(os.DevNull)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		cmd.ExtraFiles = []*os.File{f}
		cmd.Env = []string{"PAIRED_DRY_CANARY=synthetic"}
	}
	err = cmd.Run()
	if cause := context.Cause(ctx); cause != nil {
		if len(args) == 5 && args[3] == "worker-timeout" && out.buf.String() != "ready\n" {
			return nil, errors.New("worker timeout probe did not start")
		}
		return nil, cause
	}
	if err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

type dryWire struct{ buf bytes.Buffer }

func (w *dryWire) Write(b []byte) (int, error) {
	if len(b) > dryWireLimit-w.buf.Len() {
		return 0, errors.New("worker output exceeds wire limit")
	}
	return w.buf.Write(b)
}

func DryLaunch(workerArgs []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if len(workerArgs) == 0 {
		return errors.New("missing worker arguments")
	}
	if workerArgs[0] == "check" {
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 3, syscall.F_GETFD, 0); errno != 0 || os.Getenv("PAIRED_DRY_CANARY") != "synthetic" {
			return errors.New("missing sandbox probe canaries")
		}
	}
	if _, _, errno := syscall.RawSyscall(436, 3, ^uintptr(0), 4); errno != 0 {
		return errno
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: dryAddressLimit, Max: dryAddressLimit}); err != nil {
		return err
	}
	args := []string{dryBwrap, "--unshare-all", "--unshare-user", "--die-with-parent", "--new-session", "--disable-userns", "--cap-drop", "ALL", "--clearenv", "--chdir", "/", "--ro-bind", self, "/worker", "--", "/worker", "--worker"}
	return syscall.Exec(dryBwrap, append(args, workerArgs...), nil)
}

func DryCheckWorker(probe bool) error {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_AS, &limit); err != nil || limit.Cur != dryAddressLimit || limit.Max != dryAddressLimit {
		return errors.New("worker address-space limit mismatch")
	}
	if env := os.Environ(); len(env) != 0 && !slices.Equal(env, []string{"PWD=/"}) {
		return errors.New("unexpected worker environment")
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 3, syscall.F_GETFD, 0); errno != syscall.EBADF {
		return fmt.Errorf("unexpected worker descriptor 3: %v", errno)
	}
	ifs, err := net.Interfaces()
	if err != nil || len(ifs) != 1 || ifs[0].Flags&net.FlagLoopback == 0 {
		return errors.New("worker network is not isolated")
	}
	files, err := os.ReadDir("/")
	if err != nil || len(files) != 1 || files[0].Name() != "worker" {
		return errors.New("unexpected worker filesystem")
	}
	if probe {
		mapping, err := syscall.Mmap(-1, 0, 1<<20, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
		if err != nil || syscall.Munmap(mapping) != nil {
			return errors.New("worker control mapping failed")
		}
		if _, err := syscall.Mmap(-1, 0, dryAddressLimit, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON); !errors.Is(err, syscall.ENOMEM) {
			return errors.New("worker address-space limit probe did not return ENOMEM")
		}
	}
	return nil
}
