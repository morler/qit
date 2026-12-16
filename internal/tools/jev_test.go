package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/config"
)

type jevCapture struct {
	Method           string
	Path             string
	ContentType      string
	Accept           string
	Authorization    string
	HasAuthorization bool
	Images           string
	LongContext      string
	Body             map[string]json.RawMessage
}

func jevCaptureServer(t *testing.T, response string) (*httptest.Server, func() jevCapture) {
	t.Helper()
	var mu sync.Mutex
	var got jevCapture
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(data, &body); err != nil {
			t.Errorf("request body: %v", err)
		}
		mu.Lock()
		requests++
		got = jevCapture{
			Method:           r.Method,
			Path:             r.URL.Path,
			ContentType:      r.Header.Get("Content-Type"),
			Accept:           r.Header.Get("Accept"),
			Authorization:    r.Header.Get("Authorization"),
			HasAuthorization: len(r.Header.Values("Authorization")) > 0,
			Images:           r.Header.Get("TypeSafe-Danger-Zone-Images"),
			LongContext:      r.Header.Get("TypeSafe-Danger-Zone-Long-Context"),
			Body:             body,
		}
		mu.Unlock()
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv, func() jevCapture {
		mu.Lock()
		defer mu.Unlock()
		if requests != 1 {
			t.Errorf("requests = %d, want 1", requests)
		}
		return got
	}
}

func jevTestSleep(t *testing.T) (func(context.Context, time.Duration) error, func() []time.Duration) {
	t.Helper()
	var mu sync.Mutex
	var delays []time.Duration
	record := func(_ context.Context, d time.Duration) error {
		mu.Lock()
		delays = append(delays, d)
		mu.Unlock()
		return nil
	}
	return record, func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(delays)
	}
}

func TestJevRequestAndResponse(t *testing.T) {
	t.Parallel()
	const response = `{"model":"jev-1.14.0","answers":{"risky":{"type":"noul","noul":0.8}},"usage":{"input_tokens":12,"output_tokens":1}}`
	srv, capture := jevCaptureServer(t, response)
	f := newJev(func(context.Context, time.Duration) error {
		t.Error("unexpected sleep")
		return nil
	})
	k := newCellKit(t, f)
	k.env.Jev = config.JevConfig{Endpoint: srv.URL + "/v1/systemone", Model: "jev-test", APIKey: "secret-key"}
	res := k.cell(`const r = await jev("hello", {risky: {type: "noul", instructions: "Is it risky?"}}); return [r.model, r.answers.risky.noul, r.usage.input_tokens].join(" ")`)
	if res.IsError || res.Text != "jev-1.14.0 0.8 12" {
		t.Fatalf("cell: %+v", res)
	}
	got := capture()
	if got.Method != http.MethodPost || got.Path != "/v1/systemone" {
		t.Errorf("request %s %s", got.Method, got.Path)
	}
	if got.ContentType != "application/json" || got.Accept != "application/json" {
		t.Errorf("headers content-type=%q accept=%q", got.ContentType, got.Accept)
	}
	if !got.HasAuthorization || got.Authorization != "Bearer secret-key" {
		t.Errorf("authorization %q (present %v)", got.Authorization, got.HasAuthorization)
	}
	if got.Images != "" || got.LongContext != "" {
		t.Errorf("unexpected danger headers images=%q long=%q", got.Images, got.LongContext)
	}
	var model, state string
	_ = json.Unmarshal(got.Body["model"], &model)
	_ = json.Unmarshal(got.Body["state"], &state)
	if model != "jev-test" || state != "hello" {
		t.Errorf("body model=%q state=%q", model, state)
	}
	var questions map[string]struct {
		Type         string `json:"type"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(got.Body["questions"], &questions); err != nil || questions["risky"].Type != "noul" || questions["risky"].Instructions != "Is it risky?" {
		t.Errorf("questions %s: %v", got.Body["questions"], err)
	}
	if _, ok := got.Body["assets"]; ok {
		t.Errorf("assets should be omitted: %s", got.Body["assets"])
	}
}

func TestJevOptionsAndDangerHeaders(t *testing.T) {
	t.Parallel()
	const response = `{"model":"jev-test","answers":{"where":{"type":"box","box":[0,0,1,1]}}}`
	t.Run("box and long context", func(t *testing.T) {
		t.Parallel()
		srv, capture := jevCaptureServer(t, response)
		f := newJev(func(context.Context, time.Duration) error { return nil })
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		res := k.cell(`await jev({diff: "a patch"}, {where: {type: "box", instructions: "Find the button"}}, {model: "jev-preview", long_context: true})`)
		if res.IsError {
			t.Fatalf("cell: %+v", res)
		}
		got := capture()
		if got.Images != "true" || got.LongContext != "true" {
			t.Errorf("danger headers images=%q long=%q", got.Images, got.LongContext)
		}
		if got.Authorization != "Bearer k" {
			t.Errorf("authorization %q", got.Authorization)
		}
		var model string
		_ = json.Unmarshal(got.Body["model"], &model)
		if model != "jev-preview" {
			t.Errorf("model %q", model)
		}
		var state map[string]string
		if err := json.Unmarshal(got.Body["state"], &state); err != nil || state["diff"] != "a patch" {
			t.Errorf("state %s: %v", got.Body["state"], err)
		}
		if _, ok := got.Body["assets"]; ok {
			t.Errorf("assets should be omitted")
		}
	})
	t.Run("assets and array state", func(t *testing.T) {
		t.Parallel()
		srv, capture := jevCaptureServer(t, `{"model":"jev-test","answers":{"risky":{"type":"noul","noul":0.2}}}`)
		f := newJev(func(context.Context, time.Duration) error { return nil })
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		res := k.cell(`await jev([1, 2, 3], {risky: {type: "noul", instructions: "Risky?"}}, {assets: {shot: {type: "image", format: "png", data_base64: "aGk="}}})`)
		if res.IsError {
			t.Fatalf("cell: %+v", res)
		}
		got := capture()
		if got.Images != "true" || got.LongContext != "" {
			t.Errorf("danger headers images=%q long=%q", got.Images, got.LongContext)
		}
		var state []int
		if err := json.Unmarshal(got.Body["state"], &state); err != nil || !slices.Equal(state, []int{1, 2, 3}) {
			t.Errorf("state %s: %v", got.Body["state"], err)
		}
		var model string
		_ = json.Unmarshal(got.Body["model"], &model)
		if model != "jev-test" {
			t.Errorf("model %q", model)
		}
		var assets map[string]struct {
			Type   string `json:"type"`
			Format string `json:"format"`
		}
		if err := json.Unmarshal(got.Body["assets"], &assets); err != nil || assets["shot"].Type != "image" || assets["shot"].Format != "png" {
			t.Errorf("assets %s: %v", got.Body["assets"], err)
		}
	})
	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		srv, capture := jevCaptureServer(t, `{"model":"jev-test","answers":{"risky":{"type":"noul","noul":0.5}}}`)
		f := newJev(func(context.Context, time.Duration) error { return nil })
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		res := k.cell(`await jev("text", {risky: {type: "noul", instructions: "Risky?"}})`)
		if res.IsError {
			t.Fatalf("cell: %+v", res)
		}
		got := capture()
		if got.Images != "" || got.LongContext != "" {
			t.Errorf("unexpected danger headers images=%q long=%q", got.Images, got.LongContext)
		}
	})
	t.Run("long context only", func(t *testing.T) {
		t.Parallel()
		srv, capture := jevCaptureServer(t, `{"model":"jev-test","answers":{"risky":{"type":"noul","noul":0.5}}}`)
		f := newJev(func(context.Context, time.Duration) error { return nil })
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		res := k.cell(`await jev("text", {risky: {type: "noul", instructions: "Risky?"}}, {long_context: true})`)
		if res.IsError {
			t.Fatalf("cell: %+v", res)
		}
		got := capture()
		if got.Images != "" || got.LongContext != "true" {
			t.Errorf("danger headers images=%q long=%q", got.Images, got.LongContext)
		}
	})
}

func TestJevCustomEndpointWithoutKey(t *testing.T) {
	t.Parallel()
	const response = `{"model":"dgemma","answers":{"ok":{"type":"noul","noul":0.9}}}`
	srv, capture := jevCaptureServer(t, response)
	f := newJev(func(context.Context, time.Duration) error { return nil })
	k := newCellKit(t, f)
	k.env.Jev = config.JevConfig{Endpoint: srv.URL + "/v1/systemone"}
	res := k.cell(`const r = await jev("state", {ok: {type: "noul", instructions: "ok?"}}); return r.model + " " + r.answers.ok.noul`)
	if res.IsError || res.Text != "dgemma 0.9" {
		t.Fatalf("cell: %+v", res)
	}
	got := capture()
	if got.HasAuthorization {
		t.Errorf("custom endpoint without a key sent Authorization %q", got.Authorization)
	}
	var model string
	_ = json.Unmarshal(got.Body["model"], &model)
	if model != config.DefaultJevModel {
		t.Errorf("default model %q, want %q", model, config.DefaultJevModel)
	}
}

func TestJevNoKeyOnDefaultEndpoint(t *testing.T) {
	t.Parallel()
	f := newJev(func(context.Context, time.Duration) error { return nil })
	k := newCellKit(t, f)
	k.wantErr(`await jev("state", {ok: {type: "noul", instructions: "ok?"}})`, "jev: no API key", "TYPESAFE_API_KEY")
	k.env.Jev = config.JevConfig{Endpoint: config.DefaultJevEndpoint}
	k.wantErr(`await jev("state", {ok: {type: "noul", instructions: "ok?"}})`, "jev: no API key", "TYPESAFE_API_KEY")
	k.env.Jev = config.JevConfig{Endpoint: config.DefaultJevEndpoint + "/"}
	k.wantErr(`await jev("state", {ok: {type: "noul", instructions: "ok?"}})`, "jev: no API key", "TYPESAFE_API_KEY")
}

func TestJevAPIKeyShellError(t *testing.T) {
	t.Parallel()
	var called atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	f := newJev(func(context.Context, time.Duration) error { return nil })
	k := newCellKit(t, f)
	k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKeyShell: "echo boom >&2; exit 3"}
	k.wantErr(`await jev("state", {ok: {type: "noul", instructions: "ok?"}})`, "api_key_shell failed", "boom")
	if called.Load() != 0 {
		t.Errorf("server called %d times", called.Load())
	}
}

func TestJevReadOnlyDenied(t *testing.T) {
	t.Parallel()
	var called atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	f := newJev(func(context.Context, time.Duration) error { return nil })
	env := &Env{
		Mode: func() config.Mode { return config.ModeReadOnly },
		Jev:  config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"},
	}
	res := f.Run(context.Background(), env, json.RawMessage(`{"state":"s","questions":{"ok":{"type":"noul","instructions":"ok?"}}}`), func(string) {})
	if !res.IsError || !res.Denied || !strings.Contains(res.Text, "read-only mode") {
		t.Errorf("read-only result: %+v", res)
	}
	if called.Load() != 0 {
		t.Errorf("server called %d times", called.Load())
	}
}

func TestJevValidation(t *testing.T) {
	t.Parallel()
	f := newJev(func(context.Context, time.Duration) error {
		t.Error("unexpected sleep")
		return nil
	})
	k := newCellKit(t, f)
	k.env.Jev = config.JevConfig{Endpoint: "http://127.0.0.1:1/v1/systemone", Model: "jev-test", APIKey: "k"}
	cases := []struct{ code, want string }{
		{`await jev()`, "jev: state is undefined"},
		{`await jev(null, {q: {type: "noul", instructions: "i"}})`, "jev: state is null"},
		{`await jev("", {q: {type: "noul", instructions: "i"}})`, "state must be a non-empty string, object or array"},
		{`await jev("   ", {q: {type: "noul", instructions: "i"}})`, "state must be a non-empty string, object or array"},
		{`await jev(42, {q: {type: "noul", instructions: "i"}})`, "state must be a non-empty string, object or array"},
		{`await jev(true, {q: {type: "noul", instructions: "i"}})`, "state must be a non-empty string, object or array"},
		{`await jev("s", {})`, "questions must be a non-empty object"},
		{`await jev("s", [1])`, "questions must be a non-empty object"},
		{`await jev("s", {q: {type: "noul", instructions: "i"}}, {assets: {}})`, "assets must be a non-empty object"},
		{`await jev("s", {q: {type: "noul", instructions: "i"}}, {assets: []})`, "assets must be a non-empty object"},
		{`await jev("s", {q: {type: "noul", instructions: "i"}}, {model: 1})`, "bad arguments"},
		{`await jev("s", {q: {type: "noul", instructions: "i"}}, {long_context: "yes"})`, "bad arguments"},
		{`await jev("s", {q: {type: "noul", instructions: "i"}}, {foo: true})`, "unknown option"},
	}
	for _, c := range cases {
		k.wantErr(c.code, c.want)
	}
}

func TestJevRetry(t *testing.T) {
	t.Parallel()
	t.Run("retry after", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "2")
				http.Error(w, `{"error":"slow down"}`, http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"model":"jev-test","answers":{"ok":{"type":"noul","noul":0.5}}}`)
		}))
		defer srv.Close()
		sleep, delays := jevTestSleep(t)
		f := newJev(sleep)
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		res := k.cell(`return (await jev("s", {ok: {type: "noul", instructions: "i"}})).answers.ok.noul`)
		if res.IsError || res.Text != "0.5" {
			t.Fatalf("cell: %+v", res)
		}
		if calls.Load() != 2 || !slices.Equal(delays(), []time.Duration{2 * time.Second}) {
			t.Errorf("calls=%d delays=%v", calls.Load(), delays())
		}
	})
	t.Run("retry after capped", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "100")
				http.Error(w, `{"error":"slow down"}`, http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"model":"jev-test","answers":{"ok":{"type":"noul","noul":0.5}}}`)
		}))
		defer srv.Close()
		sleep, delays := jevTestSleep(t)
		f := newJev(sleep)
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		if res := k.cell(`await jev("s", {ok: {type: "noul", instructions: "i"}})`); res.IsError {
			t.Fatalf("cell: %+v", res)
		}
		if calls.Load() != 2 || !slices.Equal(delays(), []time.Duration{30 * time.Second}) {
			t.Errorf("calls=%d delays=%v", calls.Load(), delays())
		}
	})
	t.Run("exhausted", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, `{"error":"overloaded"}`, 529)
		}))
		defer srv.Close()
		sleep, delays := jevTestSleep(t)
		f := newJev(sleep)
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
		k.wantErr(`await jev("s", {ok: {type: "noul", instructions: "i"}})`, "api error 529", "overloaded")
		if calls.Load() != 4 {
			t.Errorf("calls = %d, want 4", calls.Load())
		}
		want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
		if got := delays(); !slices.Equal(got, want) {
			t.Errorf("delays %v, want %v", got, want)
		}
	})
	t.Run("not retried and key redacted", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, `{"error":"invalid input for secret-key"}`, http.StatusUnprocessableEntity)
		}))
		defer srv.Close()
		sleep, delays := jevTestSleep(t)
		f := newJev(sleep)
		k := newCellKit(t, f)
		k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "secret-key"}
		res := k.cell(`await jev("s", {ok: {type: "noul", instructions: "i"}})`)
		if !res.IsError || !strings.Contains(res.Text, "api error 422") || !strings.Contains(res.Text, "[redacted]") || strings.Contains(res.Text, "secret-key") {
			t.Errorf("error result: %+v", res)
		}
		if calls.Load() != 1 || len(delays()) != 0 {
			t.Errorf("calls=%d delays=%v", calls.Load(), delays())
		}
	})
	t.Run("invalid response", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{"not json", "null", "[]"} {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, body)
			}))
			sleep, delays := jevTestSleep(t)
			f := newJev(sleep)
			k := newCellKit(t, f)
			k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
			k.wantErr(`await jev("s", {ok: {type: "noul", instructions: "i"}})`, "response is not a JSON object")
			if calls.Load() != 1 || len(delays()) != 0 {
				t.Errorf("body %q: calls=%d delays=%v", body, calls.Load(), delays())
			}
			srv.Close()
		}
	})
}

func TestJevResponseTooLarge(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", jevMaxResponse+1))
	}))
	defer srv.Close()
	f := newJev(func(context.Context, time.Duration) error {
		t.Error("unexpected sleep")
		return nil
	})
	k := newCellKit(t, f)
	k.env.Jev = config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}
	k.wantErr(`await jev("s", {ok: {type: "noul", instructions: "i"}})`, "response exceeds")
}

func TestJevSummaryAndLabel(t *testing.T) {
	t.Parallel()
	f := Jev()
	if !strings.Contains(f.Code.Doc, "jev(state, questions, {model, assets, long_context})") || !strings.Contains(f.Code.Doc, "System One") {
		t.Errorf("doc: %q", f.Code.Doc)
	}
	labelCases := map[string]string{
		`{"state":"s","questions":{"a":{"type":"noul","instructions":"i"},"b":{"type":"noul","instructions":"i"}}}`: "jev 2 questions",
		`{"state":"s","questions":{"a":{"type":"noul","instructions":"i"}}}`:                                        "jev 1 question",
		`{"state":"s","questions":{}}`: "jev",
		`{"state":"s"}`:                "jev",
		`not json`:                     "jev",
	}
	for in, want := range labelCases {
		if got := f.Label(nil, json.RawMessage(in)); got != want {
			t.Errorf("Label(%s) = %q, want %q", in, got, want)
		}
	}
	const body = `{"model":"jev-1.14.0","answers":{"a":{"type":"noul","noul":0.4},"b":{"type":"noul","noul":0.6}},"usage":{"input_tokens":5,"output_tokens":1}}`
	srv, _ := jevCaptureServer(t, body)
	env := &Env{Jev: config.JevConfig{Endpoint: srv.URL, Model: "jev-test", APIKey: "k"}}
	res := f.Run(context.Background(), env, json.RawMessage(`{"state":"s","questions":{"a":{"type":"noul","instructions":"i"}}}`), func(string) {})
	if res.IsError || res.Summary != "jev-1.14.0 · 2 answers" || res.Text != body || string(res.Value) != body {
		t.Errorf("result: %+v text=%q value=%s", res, res.Text, res.Value)
	}
}
