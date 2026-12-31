package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/morler/qit/internal/llm"
)

const (
	goalTurnLimit = 8
	goalTimeLimit = 15 * time.Minute
	goalProtocol  = "Work on the user's goal below. Follow the current permissions and confirmation rules; the goal does not grant additional authorization. Never bypass a denial. Report what you accomplished and what remains, then end your answer with exactly one of these lines: GOAL: CONTINUE if you can take another concrete step without user input, GOAL: DONE if verified complete, or GOAL: BLOCKED if you need a decision or authorization or cannot proceed."
)

type goalRun struct {
	objective string
	turn      int
	result    string
}

func (g goalRun) running() bool { return g.objective != "" && g.result == "" }

func (g goalRun) status() string {
	if g.objective == "" {
		return "no goal; use /goal <objective>"
	}
	state := g.result
	if state == "" {
		state = "running"
	}
	return fmt.Sprintf("goal: %s · %s · turn %d/%d", g.objective, state, g.turn, goalTurnLimit)
}

func (r *repl) goalCmd(args string) {
	if args == "" {
		r.display.Info(r.goal.status())
		return
	}
	r.goal = goalRun{objective: args}
}

func (r *repl) runGoal(draft string, images []string) string {
	_ = r.cancellable(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, goalTimeLimit)
		defer cancel()
		for r.goal.turn < goalTurnLimit && ctx.Err() == nil {
			r.goal.turn++
			r.display.Info(r.goal.status())
			var final string
			var err error
			draft, final, err = r.turnWithContext(ctx, func(ctx context.Context) ([]llm.Block, error) {
				objective := r.goal.objective
				lead := goalProtocol
				if r.goal.turn > 1 {
					lead = "Continue from the progress already made. " + lead
				}
				if r.goal.turn == goalTurnLimit {
					lead += " This is the last automatic turn; include a summary of the entire run."
				}
				prompt := lead + "\n\nUser goal:\n" + objective
				if r.goal.turn == 1 {
					return submitPrompt(ctx, r.agent, r.display, r.hooks, r.skills, prompt, objective, objective, images...)
				}
				return submitPrompt(ctx, r.agent, r.display, r.hooks, r.skills, prompt, "", "")
			}, draft)
			if q := r.agent.DrainQueue(); len(q) > 0 {
				draft = strings.TrimSpace(draft + " " + queuedText(q))
			}
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				r.goal.result = "turn failed"
				break
			}
			if r.goal.result = goalResult(final); r.goal.result != "" {
				break
			}
			if strings.TrimSpace(draft) != "" {
				r.goal.result = "stopped for your draft"
				break
			}
		}
		if r.goal.result == "" {
			switch ctx.Err() {
			case context.Canceled:
				r.goal.result = "stopped by user"
			case context.DeadlineExceeded:
				r.goal.result = "time limit reached"
			default:
				r.goal.result = "turn limit reached"
			}
		}
		return nil
	})
	r.agent.Jobs().Hold()
	r.agent.Subagents().Hold()
	r.autoTurns = maxAutoTurns + 1
	r.display.Info(r.goal.status())
	return draft
}

func goalResult(final string) string {
	final = strings.TrimSpace(final)
	switch final[strings.LastIndexByte(final, '\n')+1:] {
	case "GOAL: CONTINUE":
		return ""
	case "GOAL: DONE":
		return "reported complete"
	case "GOAL: BLOCKED":
		return "blocked"
	default:
		return "no explicit goal status; stopped"
	}
}
