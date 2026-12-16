package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/strutil"
)

const (
	jevAttempts      = 4
	jevTimeout       = 3 * time.Minute
	jevMaxRetryAfter = 30 * time.Second
	jevMaxResponse   = 8 << 20
)

var jevClient = &http.Client{Timeout: jevTimeout}

type jevArgs struct {
	State       json.RawMessage `json:"state"`
	Questions   json.RawMessage `json:"questions"`
	Model       *string         `json:"model"`
	Assets      json.RawMessage `json:"assets"`
	LongContext *bool           `json:"long_context"`
}

type jevRequest struct {
	Model     string          `json:"model"`
	State     json.RawMessage `json:"state"`
	Questions json.RawMessage `json:"questions"`
	Assets    json.RawMessage `json:"assets,omitempty"`
}

func Jev() *Function { return newJev(llm.Sleep) }

func newJev(sleep func(context.Context, time.Duration) error) *Function {
	return &Function{
		Name: "jev",
		Label: func(_ *Env, in json.RawMessage) string {
			a, err := decode[jevArgs](in)
			if err != nil {
				return "jev"
			}
			questions, err := jevObject(a.Questions)
			if err != nil {
				return "jev"
			}
			return "jev " + strutil.Plural(len(questions), "question")
		},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			return runJev(ctx, env, in, sleep)
		},
		Code: CodeSpec{
			Name:     "jev",
			Params:   []string{"state", "questions"},
			Required: 2,
			Options:  []string{"model", "assets", "long_context"},
			Doc:      "jev(state, questions, {model, assets, long_context}) → {model, answers, usage} — ask TypeSafe's System One (Jev) API typed questions about a state. state is non-empty text, an object or an array; questions maps ids to {type: \"noul\"|\"choice\"|\"score\"|\"box\", instructions, criteria}: noul gives P(yes), choice picks an option (criteria maps option to description), score rates levels (criteria lists them), box asks about images; assets maps image refs to {type: \"image\", format, data_base64}. model overrides jev.model; long_context allows a longer state and images.",
		},
	}
}

func runJev(ctx context.Context, env *Env, in json.RawMessage, sleep func(context.Context, time.Duration) error) Result {
	if env.readOnly() {
		return deniedResult("read-only mode: jev sends data to an external API")
	}
	a, err := decode[jevArgs](in)
	if err != nil {
		return errResult("jev: %v", err)
	}
	if err := checkJevState(a.State); err != nil {
		return errResult("jev: %v", err)
	}
	questions, err := jevObject(a.Questions)
	if err != nil {
		return errResult("jev: questions must be a non-empty object")
	}
	var assets json.RawMessage
	if len(a.Assets) > 0 && strings.TrimSpace(string(a.Assets)) != "null" {
		if _, err := jevObject(a.Assets); err != nil {
			return errResult("jev: assets must be a non-empty object")
		}
		assets = a.Assets
	}
	settings := env.Jev
	endpoint := settings.Endpoint
	if endpoint == "" {
		endpoint = config.DefaultJevEndpoint
	}
	if err := checkJevEndpoint(endpoint); err != nil {
		return errResult("jev: %v", err)
	}
	model := settings.Model
	if a.Model != nil && strings.TrimSpace(*a.Model) != "" {
		model = strings.TrimSpace(*a.Model)
	}
	if model == "" {
		model = config.DefaultJevModel
	}
	key, err := settings.ResolveAPIKey()
	if err != nil {
		return errResult("jev: %v", err)
	}
	if key == "" && isDefaultJevEndpoint(endpoint) {
		return errResult("jev: no API key: set api_key or api_key_shell in the jev config, or %s", config.JevKeyEnv)
	}
	hasImages := assets != nil
	for _, q := range questions {
		var meta struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(q, &meta) == nil && meta.Type == "box" {
			hasImages = true
		}
	}
	payload, err := json.Marshal(jevRequest{Model: model, State: a.State, Questions: a.Questions, Assets: assets})
	if err != nil {
		return errResult("jev: encode request: %v", err)
	}
	longContext := a.LongContext != nil && *a.LongContext
	var retryAfter time.Duration
	for attempt := range jevAttempts {
		if attempt > 0 {
			delay := max(retryAfter, time.Duration(1<<(attempt-1))*time.Second)
			if err := sleep(ctx, delay); err != nil {
				if ctx.Err() != nil {
					return errResult("interrupted by user")
				}
				return errResult("jev: %v", err)
			}
		}
		res, ra, err := jevAttempt(ctx, endpoint, model, key, payload, hasImages, longContext)
		if err == nil {
			return res
		}
		if ctx.Err() != nil {
			return errResult("interrupted by user")
		}
		if !llm.Retryable(err) || attempt == jevAttempts-1 {
			return errResult("jev: %v", err)
		}
		retryAfter = ra
	}
	return errResult("jev: request failed")
}

func checkJevState(raw json.RawMessage) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return errors.New("state must be a non-empty string, object or array")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return errors.New("state must be a non-empty string, object or array")
	}
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) == "" {
			return errors.New("state must be a non-empty string, object or array")
		}
	case map[string]any, []any:
	default:
		return errors.New("state must be a non-empty string, object or array")
	}
	return nil
}

func jevObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, errors.New("empty object")
	}
	return m, nil
}

func checkJevEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid endpoint %q: want http(s)://host/path", endpoint)
	}
	return nil
}

func jevAttempt(ctx context.Context, endpoint, model, key string, payload []byte, hasImages, longContext bool) (Result, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Result{}, 0, fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if hasImages {
		req.Header.Set("TypeSafe-Danger-Zone-Images", "true")
	}
	if longContext {
		req.Header.Set("TypeSafe-Danger-Zone-Long-Context", "true")
	}
	resp, err := jevClient.Do(req)
	if err != nil {
		return Result{}, 0, fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, jevMaxResponse+1))
	if err != nil {
		return Result{}, 0, fmt.Errorf("read response: %w", err)
	}
	if len(data) > jevMaxResponse {
		return Result{}, 0, fmt.Errorf("response exceeds %d bytes", jevMaxResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &llm.APIError{Status: resp.StatusCode, Body: cleanJevKey(strings.TrimSpace(string(data)), key), RetryAfter: jevRetryAfter(resp.Header)}
		return Result{}, apiErr.RetryAfter, apiErr
	}
	trimmed := strings.TrimSpace(string(data))
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return Result{}, 0, errors.New("response is not a JSON object")
	}
	var meta struct {
		Model   string                     `json:"model"`
		Answers map[string]json.RawMessage `json:"answers"`
	}
	_ = json.Unmarshal([]byte(trimmed), &meta)
	shownModel := meta.Model
	if shownModel == "" {
		shownModel = model
	}
	summary := shownModel
	if meta.Answers != nil {
		summary += " · " + strutil.Plural(len(meta.Answers), "answer")
	}
	return Result{Text: trimmed, Value: json.RawMessage(trimmed), Summary: summary}, 0, nil
}

func isDefaultJevEndpoint(endpoint string) bool {
	return strings.EqualFold(strings.TrimRight(endpoint, "/"), config.DefaultJevEndpoint)
}

func cleanJevKey(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "[redacted]")
}

func jevRetryAfter(h http.Header) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	return min(d, jevMaxRetryAfter)
}
