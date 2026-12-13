package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDryRunRejectsChangedConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testdata := filepath.Join(dir, "testdata")
	if err := os.Mkdir(testdata, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testdata, "paired-config-v1.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDryConfig(dir); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("got %v", err)
	}
}

func TestDryRunScoresWireResultsInPairedOrder(t *testing.T) {
	t.Parallel()
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	seen := ""
	if err := runDry(t.Context(), &out, cfg, false, func(_ context.Context, s drySample) ([]byte, error) {
		seen += s.Group
		return DryWorker(s.ID, s.Group, s.Scenario, s.Index)
	}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if seen != "ABCBCA" {
		t.Fatalf("group order = %q", seen)
	}
	d := json.NewDecoder(&out)
	var successes int
	for {
		var r dryRecord
		if err := d.Decode(&r); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if r.Kind == "end" && r.Status == "success" && r.ID != "" && r.Position > 0 {
			successes++
		}
	}
	if successes != 6 {
		t.Fatalf("got %d successes", successes)
	}
}

func TestDryRunDoesNotCompleteInterruptedRecord(t *testing.T) {
	t.Parallel()
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("writer", func(t *testing.T) {
		w := &dryBrokenLog{}
		err := runDry(t.Context(), w, cfg, false, func(_ context.Context, s drySample) ([]byte, error) {
			return DryWorker(s.ID, s.Group, s.Scenario, s.Index)
		})
		if !errors.Is(err, io.ErrClosedPipe) || !strings.Contains(w.String(), `"kind":"start"`) || strings.Contains(w.String(), `"kind":"end"`) || strings.Contains(w.String(), `"kind":"complete"`) {
			t.Fatalf("got %v and %s", err, w.String())
		}
	})
	t.Run("context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var out bytes.Buffer
		err := runDry(ctx, &out, cfg, false, func(_ context.Context, s drySample) ([]byte, error) {
			result, err := DryWorker(s.ID, s.Group, s.Scenario, s.Index)
			cancel()
			return result, err
		})
		if !errors.Is(err, context.Canceled) || strings.Contains(out.String(), `"kind":"end"`) || strings.Contains(out.String(), `"kind":"complete"`) {
			t.Fatalf("got %v and %s", err, out.String())
		}
	})
}

type dryBrokenLog struct{ bytes.Buffer }

func (w *dryBrokenLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"kind":"end"`)) {
		return 0, io.ErrClosedPipe
	}
	return w.Buffer.Write(p)
}

func TestDryStatusRejectsBadWorkerReplies(t *testing.T) {
	t.Parallel()
	task := dryFixtures()[0].task
	sample := drySample{Group: "A", ID: "sample"}
	for _, p := range []struct {
		wire   string
		err    error
		status string
	}{
		{"{", nil, "infrastructure-failure"},
		{`{"Failure":"","Failure":""}`, nil, "infrastructure-failure"},
		{"{}", nil, "semantic-failure"},
		{"{}", context.DeadlineExceeded, "worker-timeout"},
		{"{}", io.ErrUnexpectedEOF, "infrastructure-failure"},
	} {
		if got := dryStatus([]byte(p.wire), p.err, sample, task); got != p.status {
			t.Errorf("%s %v: got %s, want %s", p.wire, p.err, got, p.status)
		}
	}
}
