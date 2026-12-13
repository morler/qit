package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
)

type pilotChatMessage struct {
	Role      string            `json:"role"`
	Content   string            `json:"content"`
	Refusal   string            `json:"refusal,omitempty"`
	ToolCalls []json.RawMessage `json:"tool_calls,omitempty"`
	Function  *json.RawMessage  `json:"function_call,omitempty"`
}

func (m pilotModel) requestChat(ctx context.Context, instructions string, input []json.RawMessage, usage *pilotUsage) (string, []json.RawMessage, string, error) {
	system, err := json.Marshal(pilotChatMessage{Role: "system", Content: instructions})
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	inputBody := map[string]any{
		"model": m.snapshot, "messages": append([]json.RawMessage{system}, input...),
		"max_tokens": 4096, "stream": false,
	}
	if m.effort != "" {
		inputBody["reasoning_effort"] = m.effort
	}
	body, err := json.Marshal(inputBody)
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	if m.headers != nil {
		req.Header = m.headers.Clone()
	} else {
		req.Header.Set("Authorization", "Bearer synthetic-pilot")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, "infrastructure-failure", nil
	}
	return readPilotChat(resp.Body, m.snapshot, usage)
}

func readPilotChat(in io.Reader, snapshot string, usage *pilotUsage) (string, []json.RawMessage, string, error) {
	var reply struct {
		Model   string `json:"model"`
		Choices []struct {
			Index   int              `json:"index"`
			Finish  string           `json:"finish_reason"`
			Message pilotChatMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			Input        *int `json:"prompt_tokens"`
			Output       *int `json:"completion_tokens"`
			InputDetails struct {
				Cached *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			OutputDetails struct {
				Reasoning *int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	data, err := io.ReadAll(io.LimitReader(in, dryWireLimit+1))
	if err != nil || len(data) > dryWireLimit || jsonv2.Unmarshal(data, &reply) != nil {
		return "", nil, "infrastructure-failure", nil
	}
	if reply.Model != snapshot {
		return "", nil, "infrastructure-failure", errors.New("pilot response model differs from requested model")
	}
	if usage != nil {
		*usage = pilotUsage{Input: reply.Usage.Input, Output: reply.Usage.Output, Cached: reply.Usage.InputDetails.Cached, Reasoning: reply.Usage.OutputDetails.Reasoning}
		cleanPilotUsage(usage)
	}
	if len(reply.Choices) != 1 || reply.Choices[0].Index != 0 || reply.Choices[0].Finish != "stop" {
		return "", nil, "model-format-failure", nil
	}
	msg := reply.Choices[0].Message
	if msg.Role != "assistant" || msg.Refusal != "" || len(msg.ToolCalls) != 0 || msg.Function != nil {
		return "", nil, "model-format-failure", nil
	}
	if status := pilotSourceStatus(msg.Content); status != "" {
		return "", nil, status, nil
	}
	item, err := json.Marshal(msg)
	if err != nil {
		return "", nil, "infrastructure-failure", nil
	}
	return msg.Content, []json.RawMessage{item}, "", nil
}

func pilotSourceStatus(source string) string {
	if strings.TrimSpace(source) == "" || strings.Contains(source, "```") {
		return "model-format-failure"
	}
	if len(source) > frozenDryBudget.sourceBytes {
		return "source-limit"
	}
	return ""
}
