package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"syscall"
	"time"
)

const addressLimit = 1 << 30

func main() {
	if len(os.Args) == 4 && os.Args[1] == "launch" {
		launch(os.Args[2], os.Args[3])
		return
	}
	if len(os.Args) != 2 {
		panic("expected one fixed probe mode")
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_AS, &limit); err != nil || limit.Cur != addressLimit || limit.Max != addressLimit {
		panic("expected a 1 GiB hard and soft RLIMIT_AS")
	}
	switch os.Args[1] {
	case "check":
		if env := os.Environ(); len(env) != 0 && !slices.Equal(env, []string{"PWD=/"}) {
			panic("unexpected environment in sandbox")
		}
		if _, err := os.Stat("/etc/passwd"); !errors.Is(err, os.ErrNotExist) {

			panic("unexpected host filesystem path")
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 9, syscall.F_GETFD, 0); errno != syscall.EBADF {
			panic("sentinel file descriptor leaked")
		}
		ifs, err := net.Interfaces()
		if err != nil || len(ifs) != 1 || ifs[0].Flags&net.FlagLoopback == 0 {
			panic("expected only a loopback interface")
		}
		fmt.Println("filesystem, environment, descriptor and network checks passed")
	case "timeout":
		fmt.Println("timeout probe started")
		for {
			time.Sleep(time.Hour)
		}
	case "memory":
		mapping, err := syscall.Mmap(-1, 0, 1<<20, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
		if err != nil || syscall.Munmap(mapping) != nil {
			panic("control mapping failed")
		}
		if _, err := syscall.Mmap(-1, 0, addressLimit, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON); !errors.Is(err, syscall.ENOMEM) {
			panic("expected ENOMEM above address-space limit")
		}
		fmt.Println("over-limit allocation rejected; exiting with status 42")
		os.Exit(42)
	default:
		panic("unknown probe mode")
	}
}

func launch(probe, mode string) {
	if mode == "check" {
		if os.Getenv("QIT_SANDBOX_CANARY") != "synthetic-not-a-credential" {
			panic("environment sentinel missing before isolation")
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, 9, syscall.F_GETFD, 0); errno != 0 {
			panic("descriptor sentinel missing before isolation")
		}
	}
	const closeRange, cloexec = 436, 4
	if _, _, errno := syscall.RawSyscall(closeRange, 3, ^uintptr(0), cloexec); errno != 0 {
		panic(errno)
	}
	limit := syscall.Rlimit{Cur: addressLimit, Max: addressLimit}
	if err := syscall.Setrlimit(syscall.RLIMIT_AS, &limit); err != nil {
		panic(err)
	}
	const bwrap = "/usr/bin/bwrap"
	args := []string{bwrap, "--unshare-all", "--unshare-user", "--die-with-parent", "--new-session",
		"--disable-userns", "--cap-drop", "ALL", "--clearenv", "--chdir", "/",
		"--ro-bind", probe, "/probe", "--", "/probe"}
	if mode == "elps" {
		args = append(args, "-test.v", "-test.run", "^(TestELPSLoadSurface|TestELPSRetainedCellValues|TestStepLimitExhaustionThenNewCell|TestCancellationThenNewCell)$", "-elps-load-probe")
	} else {
		args = append(args, mode)
	}
	if err := syscall.Exec(bwrap, args, nil); err != nil {
		panic(err)
	}
}
