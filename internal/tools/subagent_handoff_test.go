package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/config"
)

func TestStructuredSubagentResults(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	gate := make(chan struct{})
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string), _ func(string)) (string, error) {
		progress("private progress")
		switch task.Prompt {
		case "slow":
			select {
			case <-gate:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return "Slow report", nil
		case "missing":
			return "partial text", ErrSubagentNoReport
		case "cancel":
			return "partial text", context.Canceled
		case "fail":
			return "partial text", errors.New("private child log")
		case "release":
			close(gate)
		}
		return "Fast report", nil
	}
	res := k.cell(`
		const slow = subagent("slow");
		const fast = await subagent("fast");
		const settled = await Promise.allSettled([slow, subagent("missing"), subagent("cancel"), subagent("fail"), subagent("release")]);
		const expected = ["completed", "no_report", "canceled", "failed"];
		for (let i = 0; i < expected.length; i++) {
			const entry = settled[i];
			if (entry.status !== "fulfilled" || entry.value.status !== expected[i]) throw new Error(JSON.stringify(entry));
			if ((i === 0) !== (typeof entry.value.report === "string")) throw new Error(JSON.stringify(entry));
		}
		const ids = [fast.id, ...settled.slice(0, 4).map(x => x.value.id)];
		if (new Set(ids).size !== ids.length || !ids.every(id => id.startsWith("run."))) throw new Error(JSON.stringify(ids));
		return {fast, settled};
	`)
	if res.IsError || strings.Contains(res.Text, "private") || strings.Contains(res.Text, "partial text") {
		t.Fatalf("unexpected structured result: %q", res.Text)
	}
	for _, want := range []string{
		`"status": "completed"`, "Fast report", "Slow report",
		`"status": "no_report"`, `"status": "canceled"`, `"status": "failed"`,
	} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("result lacks %q: %s", want, res.Text)
		}
	}
	if len(res.Calls) != 6 || res.Calls[0].Label != "subagent current/default fast" {
		t.Errorf("expected completion out of submission order: %+v\n%s", res.Calls, res.Text)
	}
	k.wantErr(`return await subagent("fast", {structured: false})`, "unknown option structured")
}

func TestSubagentRefsValidation(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(k.env.Cwd, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing"), filepath.Join(k.env.Cwd, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(k.env.Cwd, filepath.Join(k.env.Cwd, "inside")); err != nil {
		t.Fatal(err)
	}
	k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string), _ func(string)) (string, error) {
		return task.Prompt + "\n" + task.RefsNote, nil
	}
	for _, bad := range []struct{ refs, want string }{
		{`[{path:"../secret"}]`, "workdir-relative file path"},
		{`[{path:"/secret"}]`, "workdir-relative file path"},
		{`[{path:"~"}]`, "workdir-relative file path"},
		{`[{path:"~/secret"}]`, "workdir-relative file path"},
		{`[{path:"./~/secret"}]`, "workdir-relative file path"},
		{`[{path:"qit://secret"}]`, "workdir-relative file path"},
		{`[{path:"outside/secret"}]`, "outside the working directory"},
		{`[{path:"inside/../outside/secret"}]`, "outside the working directory"},
		{`[{path:"dangling/secret"}]`, "cannot resolve reference path"},
		{`[{path:"bad\nfile"}]`, "without control characters"},
		{`[{path:"ok",limit:-1}]`, "non-negative integers"},
		{`[{path:"ok",offset:1.5}]`, "bad arguments"},
		{`Array.from({length:13}, () => ({path:"ok"}))`, "at most 12 references"},
	} {
		k.wantErr(`return await subagent("x", {refs: `+bad.refs+`})`, bad.want)
	}
	k.want(`return (await subagent("x", {refs: [{path:"./inside/missing.go",offset:3,limit:2}]})).report`,
		"x\nFile references (paths and optional read offsets/limits; no file contents):\n"+`[{"path":"inside/missing.go","offset":3,"limit":2}]`)
}

func TestCleanSubagentRefPath(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", maxSubagentRefPath+1)
	for _, bad := range []struct{ name, raw string }{
		{"empty", ""},
		{"absolute", "/secret"},
		{"parent", "../secret"},
		{"dot", "."},
		{"tilde", "~"},
		{"tilde path", "~/secret"},
		{"embedded", "qit://secret"},
		{"too long", long},
		{"control", "bad\tfile"},
	} {
		if _, err := cleanSubagentRefPath(bad.raw); err == nil || !strings.Contains(err.Error(), "workdir-relative file path") {
			t.Errorf("%s: got %v, want workdir-relative error", bad.name, err)
		}
	}
	for _, ok := range []struct{ raw, want string }{
		{"a.go", "a.go"},
		{"./inside/../a.go", "a.go"},
		{strings.Repeat("a", maxSubagentRefPath), strings.Repeat("a", maxSubagentRefPath)},
	} {
		got, err := cleanSubagentRefPath(ok.raw)
		if err != nil || got != ok.want {
			t.Errorf("cleanSubagentRefPath(%q) = %q, %v; want %q", ok.raw, got, err, ok.want)
		}
	}
}
