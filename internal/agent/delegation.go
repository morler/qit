package agent

import (
	"strings"

	"github.com/paul-nameless/qit/internal/llm"
)

const (
	delegationOpen  = "<delegation-policy>"
	delegationClose = "</delegation-policy>"
)

const delegationHint = "<delegation-policy>\nBefore working, decide whether this request can be split into independent pieces. For split-able codebase exploration, bulk searches, reviews, local implementation, tests or summaries, call subagent() with a self-contained prompt instead of investigating everything in this conversation; start several subagents at once for independent tasks. Choose the profile whose use_for fits the task: use fast for code exploration, bulk search, local implementation and tests, and reviewer for independent review or verification when the subagent tool lists them. Keep work here when it needs this conversation’s context, depends on earlier results, is a small single-file change, or the user asked not to delegate. If a subagent() call has already appeared in this turn, do not delegate again; no further hint is needed.\n</delegation-policy>"

func wantsDelegation(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "subagent") || strings.Contains(lower, "delegate") ||
		strings.Contains(s, "子代理") || strings.Contains(s, "委派")
}

func hasDelegationHint(blocks []llm.Block) bool {
	return hasTaggedBlock(blocks, delegationOpen)
}

func usedSubagent(blocks []llm.Block) bool {
	for _, b := range blocks {
		if b.Type != llm.BlockToolUse && b.Type != llm.BlockToolResult {
			continue
		}
		if b.Name == "subagent" {
			return true
		}
		for _, inner := range b.Calls {
			if inner.Tool == "subagent" {
				return true
			}
		}
	}
	return false
}

func hasTaggedBlock(blocks []llm.Block, open string) bool {
	for _, b := range blocks {
		if strings.Contains(b.Text, open) {
			return true
		}
	}
	return false
}
