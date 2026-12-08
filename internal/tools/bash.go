package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/paul-nameless/qit/internal/jsvm"
	"github.com/paul-nameless/qit/internal/proc"
)

type bashArgs struct {
	Command    string `json:"command"`
	Timeout    int    `json:"timeout"`
	Background bool   `json:"background"`
}

func Bash() *Function {
	return &Function{
		HookNames: []string{"Bash"},
		Name:      "bash",
		Evidence:  true,
		Label: func(env *Env, in json.RawMessage) string {
			a, _ := decode[bashArgs](in)
			return "bash " + OneLine(a.Command, 70)
		},
		Run: runBash,
		Code: CodeSpec{
			Name:     "bash",
			Params:   []string{"command"},
			Required: 1,
			Options:  []string{"timeout", "background"},
			Doc:      fmt.Sprintf("bash(command, {timeout, background}) → {output, exit_code, timed_out, truncated} — stdin is empty, output is stdout+stderr combined; never throws on a non-zero exit. output keeps the first and last %d KB; truncated means the middle was dropped. middle may name an archive of up to %d MiB of those bytes; middle_partial marks an incomplete archive. timeout in seconds: max %d, default the user's bash_timeout (%d unless changed). {background: true} starts a job (long builds and test runs, servers, watchers) and returns at once with a string naming the job id and its output file; its timeout defaults to %d (max %d), so give servers a timeout long enough for the work. When it exits or times out you get a message with its status and output tail (an exit after you answered starts a new turn), so don't poll or sleep for it. Stop a job you no longer need with jobs({kill: N}); a headless run (qit -q, subagents) waits for running jobs before it ends.", keepBytes>>10, maxMiddleBytes>>20, maxBashTimeout, defaultBashTimeout, defaultJobTimeout, maxJobTimeout),
		},
	}
}

const (
	keepBytes          = 512 << 10
	maxMiddleBytes     = 4 << 20
	defaultBashTimeout = 120
	maxBashTimeout     = 600
)

type progressWriter struct {
	env      *Env
	mu       sync.Mutex
	head     []byte
	tail     []byte
	dropped  int
	progress func(string)
	last     time.Time
	middle   *os.File
	midPath  string
	midBytes int
	midTried bool
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if room := keepBytes - len(w.head); room > 0 {
		k := min(room, len(p))
		w.head = append(w.head, p[:k]...)
		p = p[k:]
	}
	if len(p) > 0 {
		w.tail = append(w.tail, p...)
		if len(w.tail) >= 2*keepBytes {
			w.trim()
		}
	}
	if w.progress != nil && time.Since(w.last) > 150*time.Millisecond {
		w.last = time.Now()
		recent := w.tail
		if len(recent) == 0 {
			recent = w.head
		}
		w.progress(string(recent[max(0, len(recent)-512):]))
	}
	return n, nil
}

func (w *progressWriter) trim() {
	if over := len(w.tail) - keepBytes; over > 0 {
		w.archive(w.tail[:over])
		w.dropped += over
		w.tail = append(w.tail[:0], w.tail[over:]...)
	}
}

func (w *progressWriter) archive(p []byte) {
	if w.midBytes == maxMiddleBytes {
		return
	}
	if !w.midTried {
		w.midTried = true
		if w.env != nil {
			if dir, err := w.env.outDir(); err == nil {
				name := filepath.Join(dir, fmt.Sprintf("%d-%d.mid.txt", os.Getpid(), time.Now().UnixNano()))
				if f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600); err == nil {
					w.middle, w.midPath = f, name
				}
			}
		}
	}
	if w.middle != nil {
		n, err := w.middle.Write(p[:min(len(p), maxMiddleBytes-w.midBytes)])
		w.midBytes += n
		if err != nil {
			w.middle.Close()
			w.middle, w.midPath = nil, ""
		}
	}
}

func (w *progressWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.middle != nil {
		w.middle.Close()
		w.middle = nil
	}
}

func (w *progressWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	if w.dropped == 0 {
		return string(w.head) + string(w.tail)
	}
	if w.midPath != "" {
		if w.midBytes < w.dropped {
			return string(w.head) + fmt.Sprintf("\n… [%d bytes dropped. Only the first %d dropped bytes are saved in %s; shown are the first and last %d KB] …\n", w.dropped, w.midBytes, w.midPath, keepBytes>>10) + string(w.tail)
		}
		return string(w.head) + fmt.Sprintf("\n… [%d bytes dropped. The middle is in %s; shown are the first and last %d KB] …\n", w.dropped, w.midPath, keepBytes>>10) + string(w.tail)
	}
	return string(w.head) + fmt.Sprintf("\n… [%d bytes dropped] …\n", w.dropped) + string(w.tail)
}

func (w *progressWriter) truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	return w.dropped > 0
}

func (w *progressWriter) middleArchive() (path string, partial bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	return w.midPath, w.midPath != "" && w.midBytes < w.dropped
}

func bashTimeout(requested, configured int) int {
	switch {
	case requested >= 10000:
		requested = (requested + 999) / 1000
	case requested <= 0:
		requested = configured
	}
	if requested <= 0 {
		requested = defaultBashTimeout
	}
	return min(requested, maxBashTimeout)
}

const sandboxProfile = `(version 1)(allow default)(deny file-write*)(allow file-write* (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty") (literal "/dev/dtracehelper") (regex #"^/dev/fd/") (subpath (param "TMP")))(deny network*)(deny process-exec (literal "/usr/bin/osascript") (literal "/usr/bin/open") (literal "/bin/launchctl") (literal "/usr/bin/defaults") (literal "/usr/bin/security") (literal "/usr/bin/sudo") (literal "/usr/bin/shortcuts") (subpath (param "TMP")))`

func readOnlySandbox(ctx context.Context, command string) *exec.Cmd {
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	return sandboxCmd(ctx, command, tmp)
}

type sandboxSpec struct {
	path       string
	isolateNet bool
}

var sandbox = sync.OnceValue(findSandbox)

func findSandbox() sandboxSpec {
	if runtime.GOOS == "darwin" {
		path, _ := exec.LookPath("sandbox-exec")
		if path == "" || probe(path, "-p", `(version 1)(allow default)(deny file-write* (subpath "/qit-sandbox-probe"))`, "true") != nil {
			return sandboxSpec{}
		}
		return sandboxSpec{path, true}
	}
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return sandboxSpec{}
	}
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	for _, isolate := range []bool{true, false} {
		if probe(path, bwrapArgs("true", []string{tmp}, execDenied(), isolate)...) == nil {
			return sandboxSpec{path, isolate}
		}
	}
	return sandboxSpec{}
}

func probe(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Run()
}

func sandboxCmd(ctx context.Context, command, tmp string) *exec.Cmd {
	sb := sandbox()
	switch {
	case sb.path == "":
		return exec.CommandContext(ctx, "bash", "-c", command)
	case runtime.GOOS == "darwin":
		return exec.CommandContext(ctx, sb.path, "-D", "TMP="+tmp, "-p", sandboxProfile, "bash", "-c", command)
	}
	return exec.CommandContext(ctx, sb.path, bwrapArgs(command, []string{tmp}, execDenied(), sb.isolateNet)...)
}

var deniedExecs = []string{
	"sudo", "su", "doas", "pkexec", "run0",
	"xdg-open", "gio", "gnome-open", "kde-open", "kde-open5", "exo-open",
	"systemctl", "loginctl", "systemd-run", "crontab", "at",
	"gsettings", "dconf", "secret-tool", "dbus-send", "gdbus", "busctl", "qdbus",
}

var execDirs = []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin", "/run/wrappers/bin", "/run/current-system/sw/bin"}

var multiCall = map[string]bool{"busybox": true, "toybox": true}

var execDenied = sync.OnceValue(func() []string { return deniedPaths(execDirs, deniedExecs) })

func deniedPaths(dirs, names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		for _, n := range names {
			p, err := filepath.EvalSymlinks(filepath.Join(d, n))
			if err != nil || seen[p] || multiCall[filepath.Base(p)] {
				continue
			}
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func bwrapArgs(command string, writable, denied []string, isolateNet bool) []string {
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc"}
	for _, w := range writable {
		args = append(args, "--bind", w, w)
	}
	if isolateNet {
		args = append(args, "--unshare-net")
	}
	for _, p := range denied {
		args = append(args, "--ro-bind", "/dev/null", p)
	}
	return append(args, "--die-with-parent", "bash", "-c", command)
}

func HasSandbox() bool {
	return sandbox().path != ""
}

func SandboxIsolatesNetwork() bool {
	return sandbox().isolateNet
}

func readOnlyEnv() []string {
	return []string{
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=",
		"GOCACHE=" + filepath.Join(os.TempDir(), "qit-readonly-gocache"), "GOFLAGS=-mod=readonly", "GOPROXY=off",
	}
}

func bashCmd(ctx context.Context, env *Env, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	switch {
	case env.readOnly():
		cmd = readOnlySandbox(ctx, command)
	case env.project():
		cmd = projectSandbox(ctx, command, env.projectSpec())
	}
	cmd.Dir = env.Cwd
	cmd.Env = append(os.Environ(), "PAGER=cat", "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0", "TERM=dumb", "NO_COLOR=1", "CLICOLOR=0")
	switch {
	case env.readOnly():
		cmd.Env = append(cmd.Env, readOnlyEnv()...)
	case env.project():
		cmd.Env = append(cmd.Env, env.projectEnv()...)
	}
	proc.Setup(cmd, proc.Session, proc.Grace)
	return cmd
}

func runBash(ctx context.Context, env *Env, in json.RawMessage, progress func(string)) Result {
	a, err := decode[bashArgs](in)
	if err != nil {
		return errResult("%v", err)
	}
	if strings.TrimSpace(a.Command) == "" {
		return errResult("command is required")
	}
	if env.readOnly() {
		if err := CheckReadOnly(a.Command, env.Cwd, env.Allow); err != nil {
			return deniedResult("read-only mode: %v", err)
		}
	}
	if env.project() && !HasSandbox() {
		return deniedResult("project mode: bash needs an OS sandbox and none is usable here (on Linux install bubblewrap); write and edit still work, or switch the mode with shift+tab")
	}
	if a.Background {
		return startJob(env, a)
	}
	run, err := execBash(ctx, env, a, progress)
	if err != nil {
		return errResult("%v", err)
	}
	if env.project() && run.code > 0 && !run.interrupted {
		if run.output != "" {
			run.output += "\n"
		}
		run.output += projectFailureHint
	}
	res := run.value()
	if !res.IsError && !run.timedOut && !run.truncated && utf8.ValidString(run.output) && isGoTestOrBuild(a.Command) {
		res.logOutput = run.output
	}
	return res
}

func isGoTestOrBuild(command string) bool {
	for _, c := range command {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ./_-+=,", c) {
			return false
		}
	}
	fields := strings.Fields(command)
	if len(fields) < 2 || fields[0] != "go" || (fields[1] != "test" && fields[1] != "build") {
		return false
	}
	for _, field := range fields[2:] {
		flag, _, _ := strings.Cut(field, "=")
		if flag == "-exec" || flag == "--exec" || flag == "-toolexec" || flag == "--toolexec" {
			return false
		}
	}
	return true
}

type bashRun struct {
	output        string
	code          int
	timeout       int
	timedOut      bool
	interrupted   bool
	truncated     bool
	middle        string
	middlePartial bool
}

func execBash(ctx context.Context, env *Env, a bashArgs, progress func(string)) (bashRun, error) {
	timeout := bashTimeout(a.Timeout, env.BashTimeout)
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	cmd := bashCmd(tctx, env, a.Command)
	out := &progressWriter{env: env, progress: progress}
	defer out.close()
	cmd.Stdout = out
	cmd.Stderr = out
	runErr := cmd.Run()
	run := bashRun{output: strings.TrimRight(out.String(), "\n"), timeout: timeout, truncated: out.truncated()}
	run.middle, run.middlePartial = out.middleArchive()
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		run.code = exitErr.ExitCode()
	case errors.Is(runErr, exec.ErrWaitDelay):
	default:
		if ctx.Err() == nil && tctx.Err() == nil {
			return run, runErr
		}
	}
	switch {
	case ctx.Err() != nil:
		run.interrupted = true
	case tctx.Err() != nil:
		run.timedOut, run.code = true, -1
	}
	return run, nil
}

func (r bashRun) lines() int {
	if r.output == "" {
		return 0
	}
	return strings.Count(r.output, "\n") + 1
}

func (r bashRun) summary() string {
	switch {
	case r.interrupted:
		return "interrupted"
	case r.timedOut:
		return fmt.Sprintf("timed out after %ds", r.timeout)
	case r.code != 0:
		return fmt.Sprintf("exit %d · %d lines", r.code, r.lines())
	}
	return fmt.Sprintf("%d lines", r.lines())
}

func (r bashRun) suffix() string {
	switch {
	case r.interrupted:
		return "\n[interrupted by user]"
	case r.timedOut:
		return fmt.Sprintf("\n[timed out after %ds; the process group was killed]", r.timeout)
	case r.code != 0:
		return fmt.Sprintf("\n[exit code %d]", r.code)
	}
	return ""
}

func (r bashRun) value() Result {
	text := r.output + r.suffix()
	if text == "" {
		text = "(no output)"
	}
	if r.interrupted {
		return Result{Text: text, IsError: true, Summary: r.summary()}
	}
	return Result{Text: text, JS: r.jsObject, IsError: r.code != 0, Summary: r.summary(), raw: r.output}
}

func (r bashRun) jsObject(vm *jsvm.VM) jsvm.Value {
	fields := []struct {
		key string
		v   jsvm.Value
	}{
		{"output", jsvm.Str(r.output)},
		{"exit_code", jsvm.Number(float64(r.code))},
		{"timed_out", jsvm.Bool(r.timedOut)},
		{"truncated", jsvm.Bool(r.truncated)},
	}
	if r.middlePartial {
		fields = append(fields, struct {
			key string
			v   jsvm.Value
		}{"middle_partial", jsvm.Bool(true)})
	}
	if r.middle != "" {
		fields = append(fields, struct {
			key string
			v   jsvm.Value
		}{"middle", jsvm.Str(r.middle)})
	}
	obj := vm.NewObject()
	for _, p := range fields {
		_ = vm.SetProp(obj, p.key, p.v)
	}
	return obj
}
