package orchestration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const pilotSnapshot = "gpt-5-mini-2025-08-07"

type pilotModel struct {
	endpoint string
	client   *http.Client
	snapshot string
	chat     bool
	headers  http.Header
	effort   string
}

func newPilotModel(endpoint string) (pilotModel, error) {
	return newPilotTransport(endpoint, "/v1/responses")
}

func newPilotTransport(endpoint, path string) (pilotModel, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Port() == "" || u.Path != path || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
		return pilotModel{}, errors.New("local pilot requires a numeric HTTP loopback endpoint at " + path)
	}
	return pilotModel{endpoint: u.String(), snapshot: pilotSnapshot, client: newPilotClient(), effort: "low"}, nil
}

func newPilotClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (m pilotModel) request(ctx context.Context, instructions string, input []json.RawMessage, usage *pilotUsage) (string, []json.RawMessage, string, error) {
	if m.chat {
		return m.requestChat(ctx, instructions, input, usage)
	}
	body, err := json.Marshal(map[string]any{
		"model": m.snapshot, "instructions": instructions, "input": input,
		"reasoning": map[string]string{"effort": "low", "summary": "auto"},
		"include":   []string{"reasoning.encrypted_content"}, "max_output_tokens": 4096, "store": false, "stream": true,
	})
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer synthetic-pilot")
	resp, err := m.client.Do(req)
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, "infrastructure-failure", nil
	}
	return readPilotResponse(resp.Body, m.snapshot, usage)
}

type pilotEvent struct {
	Type     string
	Response struct {
		Model  string
		Status string
		Output []json.RawMessage
		Usage  json.RawMessage
	}
}

type pilotUsage struct {
	Input     *int `json:"input_tokens,omitempty"`
	Output    *int `json:"output_tokens,omitempty"`
	Cached    *int `json:"cached_tokens,omitempty"`
	Reasoning *int `json:"reasoning_tokens,omitempty"`
}

func readPilotResponse(in io.Reader, snapshot string, usage *pilotUsage) (string, []json.RawMessage, string, error) {
	scan := bufio.NewScanner(io.LimitReader(in, dryWireLimit))
	scan.Buffer(make([]byte, 4096), dryWireLimit)
	scan.Split(dryLogLine)
	var data []string
	for scan.Scan() {
		line := strings.TrimSuffix(scan.Text(), "\r")
		if line != "" {
			if s, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(s, " "))
			}
			continue
		}
		if len(data) == 0 {
			continue
		}
		var event pilotEvent
		err := jsonv2.Unmarshal([]byte(strings.Join(data, "\n")), &event, jsonv2.MatchCaseInsensitiveNames(true))
		data = data[:0]
		if err != nil {
			break
		}
		switch event.Type {
		case "response.completed", "response.incomplete":
			if event.Response.Model != snapshot {
				return "", nil, "infrastructure-failure", errors.New("pilot response model differs from requested model")
			}
			readPilotUsage(event.Response.Usage, usage)
			if event.Type == "response.incomplete" || event.Response.Status != "completed" {
				return "", nil, "model-format-failure", nil
			}
			source, items, status := pilotSource(event.Response.Output)
			return source, items, status, nil
		case "response.failed", "error":
			readPilotUsage(event.Response.Usage, usage)
			return "", nil, "infrastructure-failure", nil
		}
	}
	return "", nil, "infrastructure-failure", nil
}

func readPilotUsage(raw json.RawMessage, dst *pilotUsage) {
	if dst == nil || len(raw) == 0 {
		return
	}
	var wire struct {
		pilotUsage
		InputDetails struct {
			Cached *int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails struct {
			Reasoning *int `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	}
	if jsonv2.Unmarshal(raw, &wire, jsonv2.MatchCaseInsensitiveNames(true)) != nil {
		return
	}
	if wire.InputDetails.Cached != nil {
		wire.Cached = wire.InputDetails.Cached
	}
	if wire.OutputDetails.Reasoning != nil {
		wire.Reasoning = wire.OutputDetails.Reasoning
	}
	cleanPilotUsage(&wire.pilotUsage)
	*dst = wire.pilotUsage
}

func cleanPilotUsage(usage *pilotUsage) {
	for _, n := range []**int{&usage.Input, &usage.Output, &usage.Cached, &usage.Reasoning} {
		if *n != nil && **n < 0 {
			*n = nil
		}
	}
}

func pilotSource(output []json.RawMessage) (string, []json.RawMessage, string) {
	var source string
	var items []json.RawMessage
	for _, b := range output {
		var item struct {
			Type      string
			Role      string
			Encrypted string `json:"encrypted_content"`
			Content   []struct{ Type, Text string }
		}
		if jsonv2.Unmarshal(b, &item, jsonv2.MatchCaseInsensitiveNames(true)) != nil {
			return "", nil, "infrastructure-failure"
		}
		switch item.Type {
		case "reasoning":
			if item.Encrypted != "" {
				items = append(items, b)
			}
		case "message":
			if source != "" || item.Role != "assistant" || len(item.Content) != 1 || item.Content[0].Type != "output_text" || strings.TrimSpace(item.Content[0].Text) == "" || strings.Contains(item.Content[0].Text, "```") {
				return "", nil, "model-format-failure"
			}
			source = item.Content[0].Text
			items = append(items, b)
		default:
			return "", nil, "model-format-failure"
		}
	}
	if source == "" {
		return "", nil, "model-format-failure"
	}
	if len(source) > frozenDryBudget.sourceBytes {
		return "", nil, "source-limit"
	}
	return source, items, ""
}
