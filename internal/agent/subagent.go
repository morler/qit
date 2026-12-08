package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/strutil"
	"github.com/paul-nameless/qit/internal/tools"
)

const (
	subagentGrace    = 5 * time.Second
	ParentSessionEnv = "QI_PARENT_SESSION"
	SubagentEnv      = "QI_SUBAGENT"
	fatalPrefix      = "qit: "
	maxCause         = 500
	maxFatalBytes    = 4 << 10
)

type SubagentRunner struct {
	ConfigPath       string
	Profile          string
	Provider         string
	SystemPromptFile string
	Mode             func() config.Mode
	SessionID        func() string
	Cwd              string
	MCP              map[string]config.MCPServer
	Access           config.Access
	Label            func(llm.Block) string
	Exe              string
	ExeArgs          []string
	Grace            time.Duration
	Timeout          time.Duration
}

func (r *SubagentRunner) Env() ([]string, error) {
	servers, err := config.EncodeMCP(r.MCP)
	if err != nil {
		return nil, err
	}
	access, err := config.EncodeAccess(r.Access)
	if err != nil {
		return nil, err
	}
	env := append(os.Environ(), SubagentEnv+"=1", config.MCPEnv+"="+servers, config.AccessEnv+"="+access)
	if r.SessionID != nil {
		env = append(env, ParentSessionEnv+"="+r.SessionID())
	}
	return env, nil
}

func (r *SubagentRunner) Args(task tools.SubagentTask) []string {
	args := []string{"-q", task.Prompt, "-json"}
	if task.Profile != "" {
		args = append(args, "-p", task.Profile)
	} else {
		args = append(args, "-model", task.Model)
		if r.Provider != "" {
			args = append(args, "-provider", r.Provider)
		}
		if r.Profile != "" {
			args = append(args, "-p", r.Profile)
		}
	}
	if task.Effort != "" {
		args = append(args, "-effort", task.Effort)
	}
	if r.ConfigPath != "" {
		args = append(args, "-config", r.ConfigPath)
	}
	if r.SystemPromptFile != "" {
		args = append(args, "-system-prompt-file", r.SystemPromptFile)
	}
	if task.Inspect {
		return append(args, "-read-only")
	}
	switch r.Mode() {
	case config.ModeReadOnly:
		args = append(args, "-read-only")
	case config.ModeProject:
		args = append(args, "-project")
	default:
		args = append(args, "-yolo")
	}
	return args
}

func (r *SubagentRunner) Run(parent context.Context, task tools.SubagentTask, progress func(string)) (string, error) {
	limit := r.timeout(task)
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	cmd, err := r.command(ctx, task)
	if err != nil {
		return "", err
	}
	stdout, out := io.Pipe()
	stderr := &lineTail{}
	cmd.Stdout, cmd.Stderr = out, stderr
	if err := cmd.Start(); err != nil {
		return "", err
	}
	read := make(chan entriesResult, 1)
	go func() { read <- r.readEntries(stdout, progress) }()
	waitErr := cmd.Wait()
	out.Close()
	res := <-read
	switch {
	case parent.Err() != nil:
		return "", parent.Err()
	case ctx.Err() != nil && task.Timeout == 0 && task.Kind == "" && res.final && res.answer != "":
		return res.answer + "\n(the subagent hit its time limit after this answer and was stopped)", nil
	case ctx.Err() != nil:
		retry := min(2*limit, tools.SubagentTimeout)
		if task.Timeout == 0 && task.Kind != "" && retry > limit {
			return "", fmt.Errorf("%s task timed out after %s; narrow the task or retry once with timeout: %d (seconds): %w", task.Kind, limit, retry/time.Second, ctx.Err())
		}
		return "", fmt.Errorf("timed out after %s: %w", limit, ctx.Err())
	case waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay):
		return "", childError(waitErr, stderr.cause())
	case res.err != nil:
		return "", fmt.Errorf("read subagent output: %w", res.err)
	case res.answer == "":
		return "(the subagent returned no answer)", nil
	}
	return res.answer, nil
}

type entriesResult struct {
	answer string
	final  bool
	err    error
}

func (r *SubagentRunner) command(ctx context.Context, task tools.SubagentTask) (*exec.Cmd, error) {
	exe := r.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	env, err := r.Env()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, append(slices.Clone(r.ExeArgs), r.Args(task)...)...)
	cmd.Dir = r.Cwd
	cmd.Env = env
	proc.Setup(cmd, proc.Session, r.grace())
	return cmd, nil
}

func (r *SubagentRunner) timeout(task tools.SubagentTask) time.Duration {
	limit := task.Timeout
	if limit <= 0 {
		limit = task.Kind.DefaultTimeout()
	}
	if limit <= 0 {
		limit = tools.SubagentTimeout
	}
	if r.Timeout > 0 {
		limit = min(limit, r.Timeout)
	}
	return min(limit, tools.SubagentTimeout)
}

func (r *SubagentRunner) grace() time.Duration {
	if r.Grace > 0 {
		return r.Grace
	}
	return subagentGrace
}

func (r *SubagentRunner) readEntries(rd io.Reader, progress func(string)) entriesResult {
	sc := session.NewScanner(rd, 1<<20)
	answer, final, workflow := "", false, ""
	for sc.Scan() {
		var e session.Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Type == session.TypeActivity && e.Activity != nil {
			switch e.Activity.Kind {
			case tools.ActivityWorkflow:
				workflow = tools.OneLine(e.Activity.Text, 160)
				if workflow == "" {
					progress("workflow cleared")
				} else {
					progress(workflow)
				}
			case tools.ActivityTool:
				label := tools.OneLine(e.Activity.Text, 80)
				if label == "" {
					continue
				}
				if workflow != "" {
					label = workflow + " › " + label
				}
				progress(label)
			}
		}
		if e.Type != session.TypeMessage || e.Message == nil {
			continue
		}
		if e.Message.Role != llm.RoleAssistant {
			final = false
			continue
		}
		calls := e.Message.ToolUses()
		for _, call := range calls {
			if workflow != "" && call.Name == tools.RunName {
				progress(workflow)
			} else {
				progress(r.Label(call))
			}
		}
		answer = strings.TrimSpace(e.Message.Text())
		final = len(calls) == 0
	}
	err := sc.Err()
	if err != nil {
		_, _ = io.Copy(io.Discard, rd)
	}
	return entriesResult{answer, final, err}
}

func childError(waitErr error, cause string) error {
	if cause == "" {
		return waitErr
	}
	return fmt.Errorf("%w: %s", waitErr, cause)
}

type lineTail struct {
	mu      sync.Mutex
	last    string
	fatal   []string
	size    int
	partial []byte
}

func (t *lineTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.partial = append(t.partial, p...)
	for {
		i := bytes.IndexByte(t.partial, '\n')
		if i < 0 {
			break
		}
		t.add(string(t.partial[:i]))
		t.partial = t.partial[i+1:]
	}
	if len(t.partial) > 64<<10 {
		t.partial = t.partial[len(t.partial)-64<<10:]
	}
	return len(p), nil
}

func (t *lineTail) add(line string) {
	if line = strings.TrimSpace(line); line == "" {
		return
	}
	t.last = line
	switch {
	case strings.HasPrefix(line, fatalPrefix):
		t.fatal, t.size = []string{line}, len(line)
	case t.fatal != nil && t.size < maxFatalBytes:
		t.fatal = append(t.fatal, line)
		t.size += len(line) + 1
	}
}

func (t *lineTail) cause() string {
	t.mu.Lock()
	end := &lineTail{last: t.last, fatal: slices.Clone(t.fatal), size: t.size}
	end.add(string(t.partial))
	t.mu.Unlock()
	text := end.last
	if end.fatal != nil {
		text = strings.Join(strings.Fields(strings.Join(end.fatal, " ")), " ")
	}
	if cut := strutil.CutStart(text, maxCause); cut != text {
		return cut + "…"
	}
	return text
}
