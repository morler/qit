package orchestration

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCheckDryLog(t *testing.T) {
	t.Parallel()
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = runDry(t.Context(), &out, cfg, false, func(_ context.Context, s drySample) ([]byte, error) {
		return DryWorker(s.ID, s.Group, s.Scenario, s.Index)
	})
	if err != nil {
		t.Fatal(err)
	}
	valid := out.String()
	check := func(s string, faults bool) error { return CheckDryLog(strings.NewReader(s), ".", faults) }
	if err := check(valid, false); err != nil {
		t.Fatal(err)
	}
	if err := check(valid, true); err == nil {
		t.Fatal("normal log accepted as fault log")
	}
	lines := strings.SplitAfter(strings.TrimSuffix(valid, "\n"), "\n")
	for name, invalid := range map[string]string{
		"missing complete":   strings.Join(lines[:len(lines)-1], ""),
		"partial complete":   valid[:len(valid)-2],
		"no final newline":   strings.TrimSuffix(valid, "\n"),
		"missing end":        lines[0] + lines[1] + strings.Join(lines[3:], ""),
		"duplicate start":    lines[0] + lines[1] + lines[1] + strings.Join(lines[2:], ""),
		"wrong sample":       strings.Replace(valid, "dry-batch-r0-A", "dry-batch-r0-Z", 1),
		"wrong result":       strings.Replace(valid, "success", "semantic-failure", 1),
		"wrong header":       strings.Replace(valid, "offline-dry-run", "formal", 1),
		"missing unexpected": strings.Replace(valid, ",\"unexpected\":0", "", 1),
		"after complete":     valid + lines[1],
		"partial tail":       valid + "{",
	} {
		if err := check(invalid, false); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
