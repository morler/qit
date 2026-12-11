package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

type subagentArgs struct {
	Prompt     string        `json:"prompt"`
	Profile    string        `json:"profile"`
	Effort     string        `json:"effort"`
	Inspect    bool          `json:"inspect"`
	Kind       SubagentKind  `json:"kind"`
	Refs       []subagentRef `json:"refs"`
	Background bool          `json:"background"`
	Wait       int           `json:"wait"`
}

type SubagentKind string

const (
	SubagentExplore   SubagentKind = "explore"
	SubagentReview    SubagentKind = "review"
	SubagentImplement SubagentKind = "implement"
)

func (k SubagentKind) valid() bool {
	switch k {
	case "", SubagentExplore, SubagentReview, SubagentImplement:
		return true
	default:
		return false
	}
}

var ErrSubagentNoReport = errors.New("subagent returned no final report")

const subagentIntro = "delegate independent work to a fresh agent. Give it a goal, scope and exclusions, relevant paths and acceptance checks, not the parent transcript. Ask for a short report: explore = findings, evidence, unknowns; review = issues, locations, impact; implement = changes, checks run, blockers. Ask it to flag ambiguities before changing the plan or scope. Run independent calls with Promise.allSettled."

const selfUseFor = "runs the current profile at its default effort"

func subagentMenu(choices []config.SubagentChoice) string {
	var b strings.Builder
	for _, c := range choices {
		useFor := c.UseFor
		if useFor == "" && c.Self {
			useFor = selfUseFor
		}
		fmt.Fprintf(&b, "  - %s", c)
		if useFor != "" {
			fmt.Fprintf(&b, ": %s", useFor)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "  Efforts: %s. Higher effort thinks longer and costs more; not every model supports none, minimal, xhigh or max.", strings.Join(config.Efforts, ", "))
	return b.String()
}

func subagentDoc(choices []config.SubagentChoice) string {
	return "subagent(prompt, {profile, effort, inspect, kind, refs, background, wait}) → {id, status, report?, error?} — " + subagentIntro + " Inherits the current mode unless inspect (read-only). At most " + strconv.Itoa(maxSessionSubagents) + " attempts per session; no time limit, cancelable by the parent. By default it waits (id is the inner call ID; the run timeout pauses). background: true returns {id, status: \"queued\"} at once, without a slot. wait: N (seconds from dispatch, queueing included; 0 = no limit) returns {id, status} after N with the task still running; a report that arrives sooner is returned as usual; rejects background: true. subagent_status and subagent_cancel take these IDs across turns. An outliving task sends one notice with id and status. kind is a label only. profile defaults to the first, effort to its own. Completed means a final report, not acceptance. Bad arguments and quota exhaustion reject. refs lists evidence paths and ranges: [{path, offset?, limit?}]. Pass workdir-relative paths, not file content; the child reads them.\n  Profiles:\n" + subagentMenu(choices)
}

func Subagent(choices []config.SubagentChoice) *Function {
	names := make([]string, len(choices))
	for i, c := range choices {
		names[i] = c.Name
	}
	return &Function{
		Name:      "subagent",
		HookNames: []string{"Agent", "Task"},
		Code: CodeSpec{
			Name:     "subagent",
			Params:   []string{"prompt"},
			Required: 1,
			Options:  []string{"profile", "effort", "inspect", "kind", "refs", "background", "wait"},
			Doc:      subagentDoc(choices),
		},
		Label: func(env *Env, in json.RawMessage) string {
			a, _ := decode[subagentArgs](in)
			return fmt.Sprintf("subagent %s/%s %s", cmp.Or(a.Profile, names[0]), cmp.Or(a.Effort, "default"), OneLine(a.Prompt, 50))
		},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, progress func(string)) Result {
			a, err := decode[subagentArgs](in)
			if err != nil {
				return errResult("%v", err)
			}
			if strings.TrimSpace(a.Prompt) == "" {
				return errResult("prompt is required")
			}
			if env.Subagent == nil {
				return errResult("subagents are not available in this process. A subagent cannot start another subagent, and -no-tools has no tools at all; continue the work here with run code.")
			}
			i := 0
			if a.Profile != "" {
				if i = slices.Index(names, a.Profile); i < 0 {
					return errResult("unknown profile %q: use one of %s", a.Profile, strings.Join(names, ", "))
				}
			}
			if a.Effort != "" && !slices.Contains(config.Efforts, a.Effort) {
				return errResult("unknown effort %q: use one of %s", a.Effort, strings.Join(config.Efforts, ", "))
			}
			if !a.Kind.valid() {
				return errResult("unknown kind %q: use one of %s, %s, %s", a.Kind, SubagentExplore, SubagentReview, SubagentImplement)
			}
			if a.Wait < 0 || a.Wait > maxSubagentWait {
				return errResult("wait must be between 0 and %d seconds", maxSubagentWait)
			}
			if a.Wait > 0 && a.Background {
				return errResult("wait applies only to synchronous dispatch; drop background: true")
			}
			refsNote, err := subagentRefsNote(env.Cwd, a.Refs)
			if err != nil {
				return errResult("%v", err)
			}
			if env.Subagents == nil {
				return errResult("subagent tasks are not available in this process")
			}
			if ctx.Err() != nil {
				return errResult("interrupted by user")
			}
			callID, _ := callFrom(ctx)
			task := subagentTask(choices[i], a)
			task.RefsNote = refsNote
			detached := a.Wait > 0
			parent, run := ctx, env.Subagent
			if a.Background || detached {
				parent = context.Background()
				if env.BackgroundSubagent != nil {
					run = env.BackgroundSubagent()
				}
			}
			taskCtx, info := env.Subagents.newTask(parent, callID, names[i], a.Background)
			if info == nil {
				return errResult("subagent tasks are shutting down or the call was interrupted")
			}
			if a.Background {
				go env.Subagents.run(taskCtx, run, info, task, choices[i].Concurrency, nil)
				res := subagentTaskResult(SubagentTaskInfo{ID: info.id, Status: string(subagentQueued)})
				res.subagentDispatch = true
				return res
			}
			if detached {
				report, pending, ok := env.Subagents.waitFor(ctx, taskCtx, run, info, task, choices[i].Concurrency, progress, time.Duration(a.Wait)*time.Second)
				if ok {
					res := subagentTaskResult(pending)
					res.subagentDispatch = true
					return res
				}
				return structuredResult(report, callID)
			}
			report := env.Subagents.run(taskCtx, run, info, task, choices[i].Concurrency, progress)
			return structuredResult(report, callID)
		},
	}
}

func SubagentStatus() *Function {
	return subagentControl("subagent_status", "subagent_status(id) → {id, status, child_session_id?, last_activity?, progress?, stalled?, report?, error?} — look up a task. Status: queued, running, completed, no_report, canceled, failed. A running task gives last_activity (RFC3339 of its last workflow or tool activity), bounded progress and stalled (no activity for subagent_stall_after seconds; queued tasks never stall, new activity clears it, status and report never change). Unknown IDs reject.", func(s *Subagents, _ context.Context, id int) (SubagentTaskInfo, error) {
		return s.lookup(id)
	})
}

func SubagentCancel() *Function {
	return subagentControl("subagent_cancel", "subagent_cancel(id) → same shape as subagent_status — cancel a queued or running task and wait for it to stop; finished tasks keep their result. Unknown IDs reject.", (*Subagents).Cancel)
}

func subagentControl(name, doc string, control func(*Subagents, context.Context, int) (SubagentTaskInfo, error)) *Function {
	return &Function{
		Name: name,
		Code: CodeSpec{Name: name, Params: []string{"id"}, Required: 1, Doc: doc},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			a, err := decode[struct {
				ID int `json:"id"`
			}](in)
			if err != nil {
				return errResult("%v", err)
			}
			if env.Subagents == nil {
				return errResult("subagent tasks are not available in this process")
			}
			info, err := control(env.Subagents, ctx, a.ID)
			if err != nil {
				return errResult("%v", err)
			}
			return subagentTaskResult(info)
		},
	}
}

func subagentTaskResult(info SubagentTaskInfo) Result {
	data, err := json.Marshal(info)
	if err != nil {
		return errResult("encode subagent task: %v", err)
	}
	return Result{Text: string(data), Value: data, Summary: fmt.Sprintf("task %d · %s", info.ID, info.Status)}
}

func subagentTask(c config.SubagentChoice, a subagentArgs) SubagentTask {
	task := SubagentTask{Prompt: a.Prompt, Effort: a.Effort, Inspect: a.Inspect}
	if c.Self {
		task.Model = c.Model
	} else {
		task.Profile = c.Name
	}
	return task
}
