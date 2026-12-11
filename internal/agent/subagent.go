package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/proc"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/tools"
)

const (
	subagentGrace           = 5 * time.Second
	subagentFirstOutputWait = 10 * time.Minute
	subagentOutputActivity  = "model_output"
	ParentSessionEnv        = "QI_PARENT_SESSION"
	SubagentEnv             = "QI_SUBAGENT"
	SubagentRefsEnv         = "QI_SUBAGENT_REFS"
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
	firstOutputWait  time.Duration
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
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	cmd, err := r.command(ctx, task)
	if err != nil {
		return "", err
	}
	stdout, out := io.Pipe()
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		return "", err
	}
	wait := r.firstOutputWait
	if wait <= 0 {
		wait = subagentFirstOutputWait
	}
	firstOutput, stop := subagentTimers(wait, limit, cancel)
	read := make(chan entriesResult, 1)
	go func() { read <- r.readEntries(stdout, progress, firstOutput) }()
	waitErr := cmd.Wait()
	out.Close()
	res := <-read
	stop()
	switch {
	case parent.Err() != nil:
		return "", parent.Err()
	case context.Cause(ctx) == context.DeadlineExceeded:
		retry := min(2*limit, tools.SubagentTimeout)
		if task.Timeout == 0 && task.Kind != "" && retry > limit {
			return "", fmt.Errorf("%s task timed out after %s; narrow the task or retry once with timeout: %d (seconds): %w", task.Kind, limit, retry/time.Second, context.DeadlineExceeded)
		}
		return "", fmt.Errorf("timed out after %s: %w", limit, context.DeadlineExceeded)
	case ctx.Err() != nil:
		return "", context.Cause(ctx)
	case waitErr != nil:
		return "", waitErr
	case res.err != nil:
		return "", fmt.Errorf("read subagent output: %w", res.err)
	case !res.final || res.answer == "":
		return "", tools.ErrSubagentNoReport
	}
	return res.answer, nil
}

func subagentTimers(wait, limit time.Duration, cancel context.CancelCauseFunc) (firstOutput, stop func()) {
	waiting := time.AfterFunc(wait, func() {
		cancel(fmt.Errorf("timed out after %s waiting for first model output: %w", wait, context.DeadlineExceeded))
	})
	var execution *time.Timer
	firstOutput = func() {
		if waiting.Stop() {
			execution = time.AfterFunc(limit, func() { cancel(context.DeadlineExceeded) })
		}
	}
	stop = func() {
		waiting.Stop()
		if execution != nil {
			execution.Stop()
		}
	}
	return firstOutput, stop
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
	cmd.Env = append(env, SubagentRefsEnv+"="+task.RefsNote)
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

func (r *SubagentRunner) readEntries(rd io.Reader, progress func(string), firstOutput func()) entriesResult {
	sc := session.NewScanner(rd, 1<<20)
	answer, final, workflow := "", false, ""
	for sc.Scan() {
		var e session.Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Type == session.TypeActivity && e.Activity != nil {
			switch e.Activity.Kind {
			case subagentOutputActivity:
				firstOutput()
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
