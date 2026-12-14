package orchestration

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func pilotSSEUsage(status string, usage any, output ...any) string {
	response := map[string]any{"model": pilotSnapshot, "status": status, "output": output}
	if usage != nil {
		response["usage"] = usage
	}
	data, err := json.Marshal(map[string]any{"type": "response." + status, "response": response})
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("event: response.%s\r\ndata: %s\r\n\r\n", status, data)
}

func TestPilotUsageUnreported(t *testing.T) {
	t.Parallel()
	var usage pilotUsage
	_, _, status, err := readPilotResponseModel(strings.NewReader(pilotSSE(pilotSnapshot, "completed", pilotMessage("output_text", "1"))), pilotSnapshot, &usage, nil)
	if status != "" || err != nil {
		t.Fatalf("status %q err %v", status, err)
	}
	if usage != (pilotUsage{}) {
		t.Errorf("want zero value, got %+v", usage)
	}
}

func TestPilotUsageDistinguishesZero(t *testing.T) {
	t.Parallel()
	var usage pilotUsage
	readPilotResponseModel(strings.NewReader(pilotSSEUsage("completed", map[string]any{"input_tokens": 0, "output_tokens": 0}, pilotMessage("output_text", "1"))), pilotSnapshot, &usage, nil)
	if usage.Input == nil || *usage.Input != 0 || usage.Output == nil || *usage.Output != 0 {
		t.Fatalf("reported zero lost: %+v", usage)
	}
	if usage.Cached != nil || usage.Reasoning != nil {
		t.Errorf("unreported fields must stay nil: %+v", usage)
	}
	out, err := json.Marshal(&usage)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"input_tokens":0,"output_tokens":0}` {
		t.Errorf("unexpected wire form: %s", out)
	}
}

func TestPilotUsageKeepsTerminalStatus(t *testing.T) {
	t.Parallel()
	reported := map[string]any{"input_tokens": 5, "output_tokens": 7, "cached_tokens": 2, "reasoning_tokens": 3}
	for _, c := range []struct {
		response, status string
	}{
		{pilotSSEUsage("completed", reported, pilotMessage("output_text", "1")), ""},
		{pilotSSEUsage("incomplete", reported), "model-format-failure"},
		{pilotSSEUsage("completed", reported, pilotMessage("refusal", "no")), "model-format-failure"},
		{pilotSSEUsage("completed", reported, pilotMessage("output_text", "1"), pilotMessage("output_text", "2")), "model-format-failure"},
	} {
		var got pilotUsage
		_, _, status, err := readPilotResponseModel(strings.NewReader(c.response), pilotSnapshot, &got, nil)
		if status != c.status || err != nil {
			t.Errorf("got status %q err %v; want %q", status, err, c.status)
		}
		if got.Input == nil || *got.Input != 5 || got.Output == nil || *got.Output != 7 || got.Cached == nil || *got.Cached != 2 || got.Reasoning == nil || *got.Reasoning != 3 {
			t.Errorf("%q: usage lost: %+v", c.status, got)
		}
	}
}

func TestPilotUsageFailureStillRecords(t *testing.T) {
	t.Parallel()
	var usage pilotUsage
	_, _, status, err := readPilotResponseModel(strings.NewReader(pilotSSEUsage("failed", map[string]any{"input_tokens": 9, "output_tokens": 0}, pilotMessage("output_text", "1"))), pilotSnapshot, &usage, nil)
	if status != "infrastructure-failure" || err != nil {
		t.Fatalf("status %q err %v", status, err)
	}
	if usage.Input == nil || *usage.Input != 9 || usage.Output == nil || *usage.Output != 0 {
		t.Errorf("failed terminal lost usage: %+v", usage)
	}
}

func TestPilotUsageNilSafeAndCaseInsensitive(t *testing.T) {
	t.Parallel()
	if _, _, status, err := readPilotResponseModel(strings.NewReader(pilotSSEUsage("completed", map[string]any{"Input_Tokens": 4}, pilotMessage("output_text", "1"))), pilotSnapshot, nil, nil); status != "" || err != nil {
		t.Fatalf("nil usage must be ignored: %q %v", status, err)
	}
	var usage pilotUsage
	readPilotResponseModel(strings.NewReader(pilotSSEUsage("completed", map[string]any{"input_Tokens": 4}, pilotMessage("output_text", "1"))), pilotSnapshot, &usage, nil)
	if usage.Input == nil || *usage.Input != 4 {
		t.Fatalf("case-insensitive match lost: %+v", usage)
	}
}

func TestPilotUsageNestedAndMalformed(t *testing.T) {
	t.Parallel()
	var usage pilotUsage
	nested := map[string]any{
		"input_tokens": -1, "output_tokens": 9,
		"input_tokens_details":  map[string]any{"cached_tokens": 0},
		"output_tokens_details": map[string]any{"reasoning_tokens": 3},
	}
	out := pilotMessage("output_text", "1")
	_, _, status, err := readPilotResponseModel(strings.NewReader(pilotSSEUsage("completed", nested, out)), pilotSnapshot, &usage, nil)
	if status != "" || err != nil || usage.Input != nil || usage.Output == nil || *usage.Output != 9 || usage.Cached == nil || *usage.Cached != 0 || usage.Reasoning == nil || *usage.Reasoning != 3 {
		t.Fatalf("nested usage misread: %q %v %+v", status, err, usage)
	}
	usage = pilotUsage{}
	_, _, status, err = readPilotResponseModel(strings.NewReader(pilotSSEUsage("completed", map[string]any{"input_tokens": "unknown"}, out)), pilotSnapshot, &usage, nil)
	if status != "" || err != nil || usage != (pilotUsage{}) {
		t.Fatalf("malformed usage changed response: %q %v %+v", status, err, usage)
	}
}
