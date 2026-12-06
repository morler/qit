package tools

import (
	"strings"
	"testing"

	"github.com/paul-nameless/qit/internal/llm"
)

func TestGoBuildLogCommand(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]bool{
		"go test -v ./...":            true,
		"go build -x ./...":           true,
		"cat log.txt":                 false,
		"git diff":                    false,
		"go test ./...; cat log.txt":  false,
		"go test ./... | tee log.txt": false,
		"go test -exec=custom ./...":  false,
	} {
		if got := isGoTestOrBuild(command); got != want {
			t.Errorf("%q: got %t, want %t", command, got, want)
		}
	}
}

func TestCellMarksOnlyUnmodifiedBuildLog(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	log := strings.Repeat("--- PASS: TestFixture (0.00s)\n", 150)
	c := &cell{env: k.env}
	c.records = []llm.InnerCall{{Tool: "bash", OK: true}}
	c.logOutput = log
	if res := c.result(cellEnd{}, log, ""); !res.BuildLog {
		t.Fatal("complete successful log should be classified")
	}
	for _, text := range []string{"diff --git a/current b/current\n" + log, strings.Repeat("too many lines\n", cellOutLines+1)} {
		c.logOutput = text
		if res := c.result(cellEnd{}, text, ""); res.BuildLog {
			t.Error("diff or clipped output was classified as a build log")
		}
	}
	c.logOutput = log
	c.out.WriteString("extra output")
	if res := c.result(cellEnd{}, log, ""); res.BuildLog {
		t.Error("mixed output was classified as a build log")
	}
}
