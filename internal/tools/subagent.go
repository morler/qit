package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

type subagentArgs struct {
	Prompt  string          `json:"prompt"`
	Profile string          `json:"profile"`
	Effort  string          `json:"effort"`
	Inspect bool            `json:"inspect"`
	Kind    SubagentKind    `json:"kind"`
	Timeout json.RawMessage `json:"timeout"`
}

const (
	SubagentTimeout     = 30 * time.Minute
	maxSubagentSeconds  = int(SubagentTimeout / time.Second)
	maxSessionSubagents = 20
)

type SubagentKind string

const (
	SubagentExplore   SubagentKind = "explore"
	SubagentReview    SubagentKind = "review"
	SubagentImplement SubagentKind = "implement"
)

func (k SubagentKind) DefaultTimeout() time.Duration {
	switch k {
	case SubagentExplore:
		return 90 * time.Second
	case SubagentReview:
		return 5 * time.Minute
	case SubagentImplement:
		return 15 * time.Minute
	default:
		return 0
	}
}

func (e *Env) ResetSubagentQuota(used int) {
	e.subagentUsed.Store(int32(min(used, maxSessionSubagents)))
}

func (e *Env) admitSubagent() bool {
	for used := e.subagentUsed.Load(); used < maxSessionSubagents; used = e.subagentUsed.Load() {
		if e.subagentUsed.CompareAndSwap(used, used+1) {
			return true
		}
	}
	return false
}

const subagentIntro = "run a task in a separate agent with a fresh context and get back only its final answer. Use it for self-contained side work (searching a codebase, reviewing, summarizing logs) to keep this conversation small, and run several at once for independent tasks. The subagent sees none of this conversation, so put every detail it needs in the prompt."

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
	return "subagent(prompt, {profile, effort, inspect, kind, timeout}) → string — " + subagentIntro + " It inherits the current mode unless inspect is true (read-only). At most " + strconv.Itoa(maxSessionSubagents) + " attempts per session. The run timeout pauses while subagents run. kind sets the default timeout: explore (quick exploration) 90s, review 5m, implement 15m; omitted: 30m. Set timeout to 1–" + strconv.Itoa(maxSubagentSeconds) + " whole seconds to override it. A kind-based timeout suggests a longer limit; decide whether to retry once as a fresh call, and check for leftover changes first if the task may have written files. profile defaults to the first one below, effort to the profile's own.\n  Profiles:\n" + subagentMenu(choices)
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
			Options:  []string{"profile", "effort", "inspect", "kind", "timeout"},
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
			if a.Kind != "" && a.Kind.DefaultTimeout() == 0 {
				return errResult("unknown kind %q: use one of %s, %s, %s", a.Kind, SubagentExplore, SubagentReview, SubagentImplement)
			}
			var seconds int
			if a.Timeout != nil && (json.Unmarshal(a.Timeout, &seconds) != nil || seconds < 1 || seconds > maxSubagentSeconds) {
				return errResult("timeout must be an integer from 1 to %d seconds", maxSubagentSeconds)
			}
			task := subagentTask(choices[i], a)
			task.Timeout = time.Duration(seconds) * time.Second
			answer, err := env.Subagent(ctx, task, progress)
			if err != nil {
				return errResult("subagent failed: %v", err)
			}
			summary := fmt.Sprintf("%d chars", len(answer))
			return Result{Text: answer, Summary: summary}
		},
	}
}

func subagentTask(c config.SubagentChoice, a subagentArgs) SubagentTask {
	task := SubagentTask{Prompt: a.Prompt, Effort: a.Effort, Inspect: a.Inspect, Kind: a.Kind}
	if c.Self {
		task.Model = c.Model
	} else {
		task.Profile = c.Name
	}
	return task
}
