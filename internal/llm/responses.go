package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Responses struct {
	BaseURL string
	APIKey  string
}

func NewResponses(baseURL, apiKey string) *Responses {
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &Responses{BaseURL: baseURL, APIKey: apiKey}
}

func (r *Responses) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Message, Usage, error) {
	headers := map[string]string{"Authorization": "Bearer " + r.APIKey}
	resp, err := postStream(ctx, r.BaseURL+"/responses", headers, buildResponsesBody(req))
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	return runStream(resp.Body, &responsesStream{model: req.Model, onDelta: onDelta})
}

// The request body is built from these types rather than ad hoc maps. Struct
// fields encode in declaration order, so each type lists its fields in the
// key order JSON encoding gave the maps this replaced; the output stays
// byte-identical.
type rsInputText struct {
	Text string `json:"text"`
	Type string `json:"type"`
}

type rsInputImage struct {
	ImageURL string `json:"image_url"`
	Type     string `json:"type"`
}

type rsInputMessage struct {
	Content []any  `json:"content"`
	Role    string `json:"role"`
}

type rsOutputMessage struct {
	Content []rsInputText `json:"content"`
	Role    string        `json:"role"`
	Type    string        `json:"type"`
}

type rsFunctionCall struct {
	Arguments string `json:"arguments"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
}

type rsFunctionCallOutput struct {
	CallID string `json:"call_id"`
	Output any    `json:"output"`
	Type   string `json:"type"`
}

type rsReasoningConfig struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary"`
}

type rsTool struct {
	Description string          `json:"description"`
	Name        string          `json:"name"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
	Type        string          `json:"type"`
}

type rsBody struct {
	Include         []string          `json:"include"`
	Input           []any             `json:"input"`
	Instructions    string            `json:"instructions,omitempty"`
	MaxOutputTokens *int              `json:"max_output_tokens,omitempty"`
	Model           string            `json:"model"`
	PromptCacheKey  string            `json:"prompt_cache_key,omitempty"`
	Reasoning       rsReasoningConfig `json:"reasoning"`
	Store           bool              `json:"store"`
	Stream          bool              `json:"stream"`
	Tools           []rsTool          `json:"tools,omitempty"`
}

func buildResponsesBody(req Request) rsBody {
	reasoning := rsReasoningConfig{Summary: "auto"}
	if req.ReasoningEffort != "" {
		reasoning.Effort = req.ReasoningEffort
	}
	body := rsBody{
		Include:        []string{"reasoning.encrypted_content"},
		Input:          responsesInput(req),
		Model:          req.Model,
		Reasoning:      reasoning,
		Store:          false,
		Stream:         true,
		Instructions:   req.System,
		PromptCacheKey: req.SessionID,
	}
	if req.MaxTokens > 0 {
		body.MaxOutputTokens = &req.MaxTokens
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, rsTool{
			Description: t.Description,
			Name:        t.Name,
			Parameters:  t.Schema,
			Type:        "function",
		})
	}
	return body
}

func responsesInput(req Request) []any {
	var out []any
	for _, m := range MergeConsecutive(req.Messages) {
		if m.Role == RoleAssistant {
			out = append(out, assistantItems(m, req.Model)...)
			continue
		}
		var parts []any
		for _, b := range m.Blocks {
			switch b.Type {
			case BlockToolResult:
				out = append(out, toolOutputItem(b))
			case BlockText:
				parts = append(parts, rsInputText{Text: b.Text, Type: "input_text"})
			case BlockImage:
				parts = append(parts, inputImage(b))
			}
		}
		if len(parts) > 0 {
			out = append(out, rsInputMessage{Content: parts, Role: "user"})
		}
	}
	return out
}

func inputImage(b Block) rsInputImage {
	return rsInputImage{ImageURL: "data:" + b.MediaType + ";base64," + b.Data, Type: "input_image"}
}

func toolOutputItem(b Block) rsFunctionCallOutput {
	text := b.Text
	if text == "" {
		text = "(no output)"
	}
	var output any = text
	if len(b.Images) > 0 {
		parts := []any{rsInputText{Text: text, Type: "input_text"}}
		for _, img := range b.Images {
			parts = append(parts, inputImage(img))
		}
		output = parts
	}
	return rsFunctionCallOutput{CallID: b.ToolUseID, Output: output, Type: "function_call_output"}
}

func assistantItems(m Message, model string) []any {
	var out []any
	for _, b := range m.Blocks {
		switch b.Type {
		case BlockReasoning:
			if item, ok := replayableReasoning(b, model); ok {
				out = append(out, item)
			}
		case BlockText:
			if b.Text != "" {
				out = append(out, rsOutputMessage{
					Content: []rsInputText{{Text: b.Text, Type: "output_text"}},
					Role:    "assistant",
					Type:    "message",
				})
			}
		case BlockToolUse:
			args := string(b.Input)
			if args == "" {
				args = "{}"
			}
			out = append(out, rsFunctionCall{Arguments: args, CallID: b.ID, Name: b.Name, Type: "function_call"})
		}
	}
	return out
}

func replayableReasoning(b Block, model string) (json.RawMessage, bool) {
	if b.Model != model || len(b.Raw) == 0 {
		return nil, false
	}
	var item struct {
		Type             string `json:"type"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if json.Unmarshal(b.Raw, &item) != nil || item.Type != "reasoning" || item.EncryptedContent == "" {
		return nil, false
	}
	return b.Raw, true
}

type rsItem struct {
	Type      string          `json:"type"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Content   []rsContentPart `json:"content"`
}

type rsContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

type rsError struct {
	Type    string `json:"type"`
	Code    any    `json:"code"`
	Message string `json:"message"`
}

type rsEvent struct {
	Type         string          `json:"type"`
	Delta        string          `json:"delta"`
	SummaryIndex int             `json:"summary_index"`
	Item         json.RawMessage `json:"item"`
	Code         any             `json:"code"`
	Message      string          `json:"message"`
	Response     *struct {
		Status            string   `json:"status"`
		Error             *rsError `json:"error"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage *struct {
			InputTokens        int      `json:"input_tokens"`
			OutputTokens       int      `json:"output_tokens"`
			Cost               *float64 `json:"cost"`
			InputTokensDetails struct {
				CachedTokens     int `json:"cached_tokens"`
				CacheWriteTokens int `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response"`
}

type responsesStream struct {
	model   string
	onDelta func(Delta)
	blocks  []Block
	usage   Usage
	done    bool
	cutOff  bool
	refused bool
}

func (s *responsesStream) handle(ev sseEvent) error {
	var e rsEvent
	if err := json.Unmarshal(ev.Data, &e); err != nil {
		return fmt.Errorf("decode stream event: %w", err)
	}
	switch e.Type {
	case "response.output_text.delta":
		s.onDelta(Delta{Kind: DeltaText, Text: e.Delta})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		s.onDelta(Delta{Kind: DeltaReasoning, Text: e.Delta})
	case "response.reasoning_summary_part.added":
		if e.SummaryIndex > 0 {
			s.onDelta(Delta{Kind: DeltaReasoning, Text: "\n\n"})
		}
	case "response.function_call_arguments.delta", "response.refusal.delta":
		if e.Delta != "" {
			s.onDelta(Delta{Kind: DeltaActivity})
		}
	case "response.output_item.added":
		var it rsItem
		if json.Unmarshal(e.Item, &it) == nil && it.Type == "function_call" && it.Name != "" {
			s.onDelta(Delta{Kind: DeltaActivity})
		}
	case "response.output_item.done":
		before := len(s.blocks)
		if err := s.item(e.Item); err != nil {
			return err
		}
		if len(s.blocks) > before {
			s.onDelta(Delta{Kind: DeltaActivity})
		}
	case "response.completed", "response.incomplete":
		return s.end(e)
	case "response.failed":
		if e.Response != nil && e.Response.Error != nil {
			return &StreamError{Type: e.Response.Error.Type, Code: errorCode(e.Response.Error.Code), Message: e.Response.Error.Message}
		}
		return &StreamError{Message: "response failed"}
	case "error":
		return &StreamError{Code: errorCode(e.Code), Message: e.Message}
	}
	return nil
}

func (s *responsesStream) item(raw json.RawMessage) error {
	var it rsItem
	if err := json.Unmarshal(raw, &it); err != nil {
		return fmt.Errorf("decode output item: %w", err)
	}
	switch it.Type {
	case "reasoning":
		s.blocks = append(s.blocks, Block{Type: BlockReasoning, Raw: raw, Model: s.model})
	case "message":
		var text strings.Builder
		for _, p := range it.Content {
			text.WriteString(p.Text)
			if p.Type == "refusal" {
				s.refused = true
			}
		}
		if text.Len() > 0 {
			s.blocks = append(s.blocks, Block{Type: BlockText, Text: text.String()})
		}
	case "function_call":
		s.blocks = append(s.blocks, Block{Type: BlockToolUse, ID: it.CallID, Name: it.Name, Input: normalizeArgs(it.Arguments)})
	}
	return nil
}

func (s *responsesStream) end(e rsEvent) error {
	s.done = true
	if r := e.Response; r != nil {
		if r.IncompleteDetails != nil && r.IncompleteDetails.Reason == "max_output_tokens" {
			s.cutOff = true
		}
		if u := r.Usage; u != nil {
			s.usage = Usage{
				Input:      u.InputTokens,
				Output:     u.OutputTokens,
				CacheRead:  u.InputTokensDetails.CachedTokens,
				CacheWrite: u.InputTokensDetails.CacheWriteTokens,
				Cost:       u.Cost,
			}
		}
	}
	return errStreamDone
}

func (s *responsesStream) result() (Message, Usage, streamEnd) {
	return Message{Role: RoleAssistant, Blocks: s.blocks}, s.usage, streamEnd{complete: s.done, cutOff: s.cutOff, refused: s.refused}
}
