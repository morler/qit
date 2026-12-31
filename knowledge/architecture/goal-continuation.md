---
type: Decision
title: Interactive goal continuation
description: Keep goal state in the REPL and continue only on an explicit model status under the existing mode and hooks.
generated: { by: agent/qit, at: "2026-12-31T02:55:13Z" }
status: stable
---

The interactive REPL owns goal progress, cancellation and run limits. Each step reuses the normal agent turn and tool permission path. A whole-line continuation marker in the final answer opts into another turn; an absent or terminal marker stops the run. Session switches clear goal state rather than silently restarting work.
