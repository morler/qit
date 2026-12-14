package orchestration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestPilotRejectsNonLocalEndpoints(t *testing.T) {
	t.Parallel()
	for _, endpoint := range []string{"https://127.0.0.1:20/v1/responses", "http://localhost:20/v1/responses", "http://192.0.2.1:20/v1/responses", "http://u:p@127.0.0.1:20/v1/responses"} {
		if _, err := newPilotModel(endpoint); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
		chat := strings.Replace(endpoint, "/v1/responses", "/v1/chat/completions", 1)
		if _, err := newPilotTransport(chat, "/v1/chat/completions"); err == nil {
			t.Errorf("accepted %q", chat)
		}
	}
}

func TestPilotDoesNotRedirectOrRetry(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusServiceUnavailable} {
		var count atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			w.Header().Set("Location", "/v1/responses")
			w.WriteHeader(code)
		}))
		m, err := newPilotModel(s.URL + "/v1/responses")
		if err != nil {
			s.Close()
			t.Fatal(err)
		}
		_, _, status, err := m.request(t.Context(), "", nil, nil)
		s.Close()
		if err != nil || status != "infrastructure-failure" || count.Load() != 1 {
			t.Fatalf("%d: %q %v, requests=%d", code, status, err, count.Load())
		}
	}
}

func pilotSSE(model, status string, output ...any) string {
	data, err := json.Marshal(map[string]any{"type": "response." + status, "response": map[string]any{"model": model, "status": status, "output": output}})
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("event: response.%s\r\ndata: %s\r\n\r\n", status, data)
}

func pilotMessage(kind, text string) any {
	return map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": kind, "text": text}}}
}

func TestPilotResponseClassification(t *testing.T) {
	t.Parallel()
	valid := pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", "1"))
	for _, c := range []struct {
		response, status string
		fatal            bool
	}{
		{valid, "", false}, {strings.TrimSuffix(valid, "\r\n"), "infrastructure-failure", false},
		{strings.Replace(valid, `"status":"completed"`, `"status":"failed"`, 1), "infrastructure-failure", false},
		{pilotSSE("floating-alias", "completed"), "infrastructure-failure", true}, {pilotSSE(pilotSnapshot, "incomplete"), "model-format-failure", false},
		{pilotSSE(pilotSnapshot, "completed", pilotMessage("refusal", "no")), "model-format-failure", false},
		{pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", "1"), pilotMessage("output_text", "2")), "model-format-failure", false},
		{pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", strings.Repeat("x", 8193))), "source-limit", false},
	} {
		source, _, status, err := readPilotResponseModel(strings.NewReader(c.response), pilotSnapshot, nil, nil)
		if status != c.status || (err != nil) != c.fatal || (c.response == valid && source != "1") {
			t.Errorf("got source length %d, status %q, err %v; want %q fatal=%v", len(source), status, err, c.status, c.fatal)
		}
	}
}

func TestPilotWorkerRejectsNonFixtureSource(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := PilotWorker(strings.NewReader("\"return 1;\"\n"), &out, "probe", "A", 0); err == nil || out.String() != "\"ready\"\n" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestBasaltLogRejectedByFixedLogCheckers(t *testing.T) {
	t.Parallel()
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, pilot := range []bool{false, true} {
		header := makeDryHeader(cfg)
		if pilot {
			header.Mode = pilotMode
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		if err := enc.Encode(header); err != nil {
			t.Fatal(err)
		}
		for _, sample := range dryPlan(cfg, dryFixtures(), false) {
			if pilot {
				sample.ID = "pilot-" + sample.ID
			}
			if err := enc.Encode(dryRecord{Kind: "start", drySample: sample}); err != nil {
				t.Fatal(err)
			}
			if err := enc.Encode(dryRecord{Kind: "end", drySample: sample, Status: "success"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := enc.Encode(map[string]any{"kind": "complete", "samples": 6, "unexpected": 0}); err != nil {
			t.Fatal(err)
		}
		check := func(data string) error { return CheckDryLog(strings.NewReader(data), ".", false) }
		if pilot {
			check = func(data string) error { return CheckPilotLog(strings.NewReader(data), ".") }
		}
		if err := check(buf.String()); err != nil {
			t.Fatal(err)
		}
		basalt := strings.Replace(buf.String(), header.Mode, "basalt-model-pilot", 1)
		if err := check(basalt); err == nil || !strings.Contains(err.Error(), "unexpected dry log header") {
			t.Fatalf("pilot=%v: did not reject Basalt mode: %v", pilot, err)
		}
	}
}

func TestBasaltWorkerEvaluatesNonFixtureSource(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	source, err := json.Marshal("return JSON.stringify(1);")
	if err != nil {
		t.Fatal(err)
	}
	err = PilotWorker(bytes.NewReader(append(source, '\n')), &out, basaltSamplePrefix+"probe", "A", 0)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(out.String(), "\"Value\":\"1\"") {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestPilotPipeTimeoutUnblocksRead(t *testing.T) {
	t.Parallel()
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	pipe := pilotPipe{output: bufio.NewScanner(r), timeout: time.Millisecond, cancel: func() { r.Close() }}
	var reply dryReply
	if err := pipe.exchange(nil, &reply); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func pilotTestBinary(t *testing.T) string {
	t.Helper()
	exe := os.Getenv("PAIRED_PILOT_BIN")
	if exe == "" {
		t.Skip("set PAIRED_PILOT_BIN to the absolute path of a static paired-dry binary")
	}
	return exe
}

func TestLocalPilotInterrupt(t *testing.T) {
	exe := pilotTestBinary(t)
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer s.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, "--local-pilot", s.URL+"/v1/responses")
	cmd.Stdout = &out
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case <-arrived:
	case err := <-wait:
		t.Fatalf("pilot exited before request: %v: %s", err, diagnostic.String())
	case <-ctx.Done():
		<-wait
		t.Fatal("no local request")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := <-wait; err == nil || !strings.Contains(out.String(), `"kind":"start"`) || strings.Contains(out.String(), `"kind":"end"`) || CheckPilotLog(bytes.NewReader(out.Bytes()), ".") == nil {
		t.Fatalf("interrupted run had wrong exit or log: %v / %s", err, out.String())
	}
}

func TestLocalPilotEndToEnd(t *testing.T) {
	exe := pilotTestBinary(t)
	cfg, err := loadDryConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	fixtures := dryFixtures()
	plan := dryPlan(cfg, fixtures, false)
	var calls atomic.Int32
	reasoning := map[string]any{"type": "reasoning", "encrypted_content": "synthetic-ciphertext", "id": "rs_test", "summary": []any{}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(plan)*2 {
			t.Error("unexpected model request")
			w.WriteHeader(500)
			return
		}
		sample, cell := plan[index/2], index%2
		var req struct {
			Instructions, Model string
			Input               []json.RawMessage
			Include             []string
			Store, Stream       bool
			MaxTokens           int `json:"max_output_tokens"`
			Tools               []any
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		guide, err := os.ReadFile("guides/" + strings.ToLower(sample.Group) + ".md")
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic-pilot" || req.Model != pilotSnapshot || req.Instructions != pilotInstruction+"\n\n"+string(guide) || req.Store || !req.Stream || req.MaxTokens != 4096 || len(req.Tools) != 0 || len(req.Include) != 1 || req.Include[0] != "reasoning.encrypted_content" {
			t.Error("request options mismatch")
			w.WriteHeader(400)
			return
		}
		if len(req.Input) != 1+3*cell {
			t.Error("unexpected history length")
			w.WriteHeader(400)
			return
		}
		prompt := pilotPrompts[sample.Index][cell]
		if cell == 1 {
			if !bytes.Contains(req.Input[1], []byte("synthetic-ciphertext")) || !bytes.Contains(req.Input[2], []byte("output_text")) {
				t.Error("missing replay")
			}
			feedback := `{"status":"ok","value":[5,null]}`
			if sample.Index == 1 {
				feedback = `{"status":"cancelled"}`
			}
			prompt = feedback + "\n\n" + prompt
		}
		var last struct{ Role, Content string }
		if json.Unmarshal(req.Input[len(req.Input)-1], &last) != nil || last.Role != "user" || last.Content != prompt {
			t.Error("unexpected prompt or feedback")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, pilotSSE(pilotSnapshot, "completed", reasoning, pilotMessage("output_text", fixtures[sample.Index].sources[sample.Group][cell])))
	}))
	defer s.Close()
	cmd := exec.CommandContext(t.Context(), exe, "--local-pilot", s.URL+"/v1/responses")
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("%v: %s / %s", err, exit.Stderr, out)
		}
		t.Fatal(err)
	}
	if err := CheckPilotLog(bytes.NewReader(out), "."); err != nil {
		t.Fatal(err)
	}
	if CheckDryLog(bytes.NewReader(out), ".", false) == nil || CheckPilotLog(bytes.NewReader(out[:len(out)-1]), ".") == nil {
		t.Fatal("accepted wrong log mode or partial log")
	}
	if calls.Load() != 12 {
		t.Errorf("requests=%d", calls.Load())
	}

	var rejected atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rejected.Add(1)
		fmt.Fprint(w, pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", "1")))
	}))
	defer bad.Close()
	badOut, err := exec.CommandContext(t.Context(), exe, "--local-pilot", bad.URL+"/v1/responses").Output()
	if err == nil || bytes.Count(badOut, []byte("unexpected-fixture-source")) != 6 || rejected.Load() != 6 || CheckPilotLog(bytes.NewReader(badOut), ".") == nil {
		var stderr []byte
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = exit.Stderr
		}
		t.Fatalf("untrusted source not rejected: requests=%d err=%v stderr=%s log=%s", rejected.Load(), err, stderr, badOut)
	}
}
