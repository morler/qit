package orchestration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFormalSandboxEntry(t *testing.T) {
	t.Parallel()
	exe := pilotTestBinary(t)
	out, err := exec.CommandContext(t.Context(), exe, "--check-formal-sandbox").CombinedOutput()
	if err != nil {
		t.Fatalf("preflight: %v: %s", err, out)
	}
	for _, args := range [][]string{{"--matrix-formal"}, {"--matrix-formal", "--allow-model-requests=575"}, {"--worker", "matrix-formal", "paired-v1-seq-echo-then-mark-r0-A", "A", "0"}} {
		if err := exec.CommandContext(t.Context(), exe, args...).Run(); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestFormalWritesInterruptedPrefix(t *testing.T) {
	t.Parallel()
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	h, err := pairedMatrixHeader(plan, pairedFormalMode)
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("snapshot mismatch")
	var out bytes.Buffer
	calls := 0
	err = writePairedFormal(t.Context(), &out, plan, pairedFormalHeader{pairedMatrixRecord: h}, func(s pairedPlanSample, st *pilotStats) (string, error) {
		if s != plan.Samples[calls] {
			t.Fatalf("out of order: %+v", s)
		}
		calls++
		return "infrastructure-failure", stop
	})
	if !errors.Is(err, stop) || calls != 1 || strings.Count(out.String(), "\n") != 3 || strings.Contains(out.String(), `"kind":"complete"`) {
		t.Fatalf("calls=%d err=%v log=%s", calls, err, out.String())
	}
}

func TestFormalModelSnapshotAndCredential(t *testing.T) {
	t.Parallel()
	const other = "synthetic-other-snapshot"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("missing synthetic credential")
		}
		_, _ = io.WriteString(w, pilotSSE(other, "created")+pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", "return 1")))
	}))
	defer server.Close()
	var reported string
	model := pilotModel{endpoint: server.URL, snapshot: pilotSnapshot, client: newPilotClient(), headers: http.Header{"Authorization": {"Bearer test-only"}}, reportModel: &reported}
	source, _, status, err := model.request(t.Context(), pilotInstruction, nil, new(pilotUsage))
	if err == nil || status != "infrastructure-failure" || source != "" || reported != other {
		t.Fatalf("unexpected snapshot handling: %q %q %q %v", source, status, reported, err)
	}
}

func TestFormalHTTPFailureDoesNotRetryOrRedirect(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusTemporaryRedirect, http.StatusServiceUnavailable} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Location", "/other")
			w.WriteHeader(code)
		}))
		var reported string
		model := pilotModel{endpoint: server.URL, snapshot: pilotSnapshot, client: newPilotClient(), reportModel: &reported}
		_, _, status, err := model.request(t.Context(), pilotInstruction, nil, nil)
		server.Close()
		fatal := code == http.StatusUnauthorized || code == http.StatusTooManyRequests
		if status != "infrastructure-failure" || (err != nil) != fatal || calls.Load() != 1 {
			t.Fatalf("HTTP %d: status=%q err=%v requests=%d", code, status, err, calls.Load())
		}
	}
}

func TestFormalSyntheticRepair(t *testing.T) {
	t.Parallel()
	exe := pilotTestBinary(t)
	fixtures, err := pairedFixtures()
	if err != nil {
		t.Fatal(err)
	}
	f := fixtures[0]
	sample := drySample{ID: "paired-v1-seq-echo-then-mark-r0-A", Group: "A", Matrix: true, Formal: true}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		source := f.sources["A"][0]
		if calls.Add(1) == 1 {
			source = "return ("
		}
		if _, err := io.WriteString(w, pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", source))); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--launch", "matrix-formal", sample.ID, sample.Group, "0")
	cmd.Env = []string{}
	pipe, err := startPilotPipe(ctx, cancel, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.close()
	model, err := newPilotModel(server.URL + "/v1/responses")
	if err != nil {
		t.Fatal(err)
	}
	stats := pilotStats{}
	status, err := runPilotCells(ctx, model, pilotInstruction, sample, f, &stats, pipe)
	if err != nil || status != "success" || !stats.TracePassed || stats.FirstFailure != "language-error" || calls.Load() != 2 || len(stats.Requests) != 2 || stats.Requests[1].Attempt != "step-repair" || stats.Requests[1].Model != pilotSnapshot {
		t.Fatalf("unexpected repair result: %q %+v %v", status, stats, err)
	}
}

func TestFormalWorkerLimits(t *testing.T) {
	t.Parallel()
	exe := pilotTestBinary(t)
	for _, tc := range []struct{ group, source, status string }{
		{"B", strings.Repeat("x", frozenDryBudget.sourceBytes+1), "source-limit"},
		{"B", "return 'x'.repeat(17000);", "result-limit"},
		{"B", "while (true) {}", "cell-timeout"},
		{"C", "(dotimes (i 2000000000))", "step-limit"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "--launch", "matrix-formal", "paired-v1-seq-echo-then-mark-r0-"+tc.group, tc.group, "0")
			cmd.Env = []string{}
			pipe, err := startPilotPipe(ctx, cancel, cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer pipe.close()
			var reply dryReply
			if err := pipe.exchange(&tc.source, &reply); err != nil || reply.Failure != tc.status {
				t.Fatalf("got %q, %v", reply.Failure, err)
			}
			if err := pipe.finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
