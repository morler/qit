package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/agent"
	"github.com/paul-nameless/qit/internal/config"
)

func TestSkillBlocks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	skills := []agent.Skill{
		writeSkill(t, dir, "review", "Review carefully; don't expand $help from this body."),
		writeSkill(t, dir, "format-code", "Format $ARGUMENTS"),
		writeSkill(t, dir, "help", "Help skill"),
	}
	skills[0].Hidden = true
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"please $format-code, then $review and $format-code", []string{"Format", "Review carefully"}},
		{"/review\nsummary with $review and $format-code", []string{"Arguments: summary with $review and $format-code", "Format"}},
		{"/format-code this file", []string{"Format this file"}},
		{"/help", nil},
		{"$help", []string{"Help skill"}},
		{"$unknown $review-more /review", nil},
		{"//review", nil},
		{"/review/README.md", nil},
	} {
		blocks, err := skillBlocks(tc.input, skills)
		if err != nil || len(blocks) != len(tc.want) {
			t.Errorf("%q: got %+v, %v; want %v", tc.input, blocks, err, tc.want)
			continue
		}
		for i, want := range tc.want {
			if !strings.Contains(blocks[i].Text, want) || !strings.Contains(blocks[i].Text, "Base directory for this skill: "+dir) {
				t.Errorf("%q: block %d = %q, want %q with base directory", tc.input, i, blocks[i].Text, want)
			}
		}
	}
	_, err := skillBlocks("$missing", []agent.Skill{{Name: "missing", Path: filepath.Join(dir, "missing")}})
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing skill: %v", err)
	}
}

func TestQueuedSkillKeepsOriginalDraft(t *testing.T) {
	r, _ := testRepl(t, config.Config{Model: "m"}, nopProvider{})
	r.skills = []agent.Skill{writeSkill(t, t.TempDir(), "review", "Review carefully")}
	line := "please $review"
	r.queueMessage(context.Background(), line)
	blocks := r.agent.DrainQueue()
	if len(blocks) != 2 || !strings.Contains(blocks[1].Text, "Review carefully") || queuedText(blocks) != line {
		t.Errorf("queued blocks: %+v", blocks)
	}
}

func TestHeadlessSkillInvocation(t *testing.T) {
	path := headlessConfig(t, headlessServer(t).URL)
	writeSkill(t, "none", "review", "Review skill instructions")
	dataPath := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(dataPath, []byte("pipe data with $review"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query   string
		piped   bool
		noTools bool
		want    bool
	}{
		{"please $review", false, false, true},
		{"/review this diff", true, false, true},
		{"please $review", false, true, false},
		{"explain this data", true, false, false},
		{"", true, false, true},
	} {
		var err error
		out := withStdio(t, func() {
			if tc.piped {
				f, openErr := os.Open(dataPath)
				if openErr != nil {
					err = openErr
					return
				}
				defer f.Close()
				os.Stdin = f
			}
			err = run(options{query: tc.query, configPath: path, json: true, noTools: tc.noTools})
		})
		if err != nil || !strings.Contains(out, tc.query) || strings.Contains(out, "Review skill instructions") != tc.want ||
			tc.piped && !strings.Contains(out, "pipe data with $review") || strings.Contains(out, "Arguments: this diff\n\n<stdin>") {
			t.Errorf("%q piped=%v no-tools=%v: %v\n%s", tc.query, tc.piped, tc.noTools, err, out)
		}
	}
}
