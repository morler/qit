package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type OpenAI struct {
	BaseURL      string
	APIKey       string
	CacheControl bool
	OpenRouter   bool
	// Headers are sent on every request, on top of Authorization. Gateways
	// like OpenCode Go require one: they answer 400 MissingSessionID when
	// x-opencode-session is absent.
	Headers map[string]string
}

func NewOpenAI(baseURL, apiKey string, cacheControl *bool) *OpenAI {
	return NewOpenAIOptions(baseURL, apiKey, cacheControl, nil)
}

func NewOpenAIOptions(baseURL, apiKey string, cacheControl *bool, headers map[string]string) *OpenAI {
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	isOR := strings.Contains(baseURL, "openrouter.ai")
	cc := isOR
	if cacheControl != nil {
		cc = *cacheControl
	}
	return &OpenAI{BaseURL: baseURL, APIKey: apiKey, CacheControl: cc, OpenRouter: isOR, Headers: headers}
}

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// The request body is built from these types rather than ad hoc maps. Struct
// fields encode in declaration order, so each type lists its fields in the
// key order JSON encoding gave the maps this replaced; the output stays
// byte-identical.
type oaTextPart struct {
	CacheControl *cacheControl `json:"cache_control,omitempty"`
	Text         string        `json:"text"`
	Type         string        `json:"type"`
}

type oaImage struct {
	URL string `json:"url"`
}

type oaImagePart struct {
	CacheControl *cacheControl `json:"cache_control,omitempty"`
	ImageURL     oaImage       `json:"image_url"`
	Type         string        `json:"type"`
}

type oaMessage struct {
	Content          any               `json:"content"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details,omitempty"`
	Role             string            `json:"role"`
	ToolCallID       *string           `json:"tool_call_id,omitempty"`
	ToolCalls        []oaToolCall      `json:"tool_calls,omitempty"`
}

type oaToolFunction struct {
	Description string          `json:"description"`
	Name        string          `json:"name"`
	Parameters  json.RawMessage `json:"parameters"`
}

type oaTool struct {
	Function oaToolFunction `json:"function"`
	Type     string         `json:"type"`
}

type oaReasoning struct {
	Effort string `json:"effort"`
}

type oaStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type oaUsageFlag struct {
	Include bool `json:"include"`
}

type oaBody struct {
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	Messages            []oaMessage     `json:"messages"`
	Model               string          `json:"model"`
	Reasoning           *oaReasoning    `json:"reasoning,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	Stream              bool            `json:"stream"`
	StreamOptions       oaStreamOptions `json:"stream_options"`
	Tools               []oaTool        `json:"tools,omitempty"`
	Usage               *oaUsageFlag    `json:"usage,omitempty"`
}

func textPart(text string) oaTextPart {
	return oaTextPart{Text: text, Type: "text"}
}

func imagePart(b Block) oaImagePart {
	return oaImagePart{
		ImageURL: oaImage{URL: "data:" + b.MediaType + ";base64," + b.Data},
		Type:     "image_url",
	}
}

func (o *OpenAI) buildMessages(req Request) []oaMessage {
	var out []oaMessage
	if req.System != "" {
		var parts []any
		for _, sp := range req.SystemParts() {
			part := textPart(sp.Text)
			if o.CacheControl && sp.Cache {
				mark := cacheMark(req.CacheTTL)
				part.CacheControl = &mark
			}
			parts = append(parts, part)
		}
		out = append(out, oaMessage{Content: parts, Role: "system"})
	}
	for _, m := range MergeConsecutive(req.Messages) {
		if m.Role == RoleAssistant {
			out = append(out, o.assistantMessage(m, req.Model))
			continue
		}
		var parts []any
		var toolImages []any
		for _, b := range m.Blocks {
			switch b.Type {
			case BlockToolResult:
				text := b.Text
				if text == "" {
					text = "(no output)"
				}
				id := b.ToolUseID
				out = append(out, oaMessage{
					Content:    []any{textPart(text)},
					Role:       "tool",
					ToolCallID: &id,
				})
				for _, img := range b.Images {
					toolImages = append(toolImages, imagePart(img))
				}
			case BlockText:
				parts = append(parts, textPart(b.Text))
			case BlockImage:
				parts = append(parts, imagePart(b))
			}
		}
		if len(toolImages) > 0 {
			lead := []any{textPart("Images returned by the tool calls above:")}
			parts = append(append(lead, toolImages...), parts...)
		}
		if len(parts) > 0 {
			out = append(out, oaMessage{Content: parts, Role: "user"})
		}
	}
	if o.CacheControl && len(out) > 0 {
		last := &out[len(out)-1]
		if parts, ok := last.Content.([]any); ok && len(parts) > 0 {
			mark := cacheMark(req.CacheTTL)
			switch p := parts[len(parts)-1].(type) {
			case oaTextPart:
				p.CacheControl = &mark
				parts[len(parts)-1] = p
			case oaImagePart:
				p.CacheControl = &mark
				parts[len(parts)-1] = p
			}
		}
	}
	return out
}

func (o *OpenAI) assistantMessage(m Message, model string) oaMessage {
	msg := oaMessage{Role: "assistant"}
	var text strings.Builder
	var calls []oaToolCall
	var details []json.RawMessage
	for _, b := range m.Blocks {
		switch b.Type {
		case BlockText:
			text.WriteString(b.Text)
		case BlockToolUse:
			var c oaToolCall
			c.ID = b.ID
			c.Type = "function"
			c.Function.Name = b.Name
			c.Function.Arguments = string(b.Input)
			if len(b.Input) == 0 {
				c.Function.Arguments = "{}"
			}
			calls = append(calls, c)
		case BlockReasoning:
			if b.Model == model && len(b.Raw) > 0 {
				details = append(details, b.Raw)
			}
		}
	}
	msg.Content = text.String()
	msg.ToolCalls = calls
	if len(details) > 0 && o.OpenRouter {
		msg.ReasoningDetails = details
	}
	return msg
}

func (o *OpenAI) buildBody(req Request) oaBody {
	body := oaBody{
		Messages:      o.buildMessages(req),
		Model:         req.Model,
		Stream:        true,
		StreamOptions: oaStreamOptions{IncludeUsage: true},
	}
	if len(req.Tools) > 0 {
		for _, t := range req.Tools {
			body.Tools = append(body.Tools, oaTool{
				Function: oaToolFunction{Description: t.Description, Name: t.Name, Parameters: t.Schema},
				Type:     "function",
			})
		}
	}
	if o.OpenRouter {
		body.Usage = &oaUsageFlag{Include: true}
		if req.ReasoningEffort != "" {
			body.Reasoning = &oaReasoning{Effort: req.ReasoningEffort}
		}
		if req.MaxTokens > 0 {
			body.MaxTokens = req.MaxTokens
		}
	} else {
		if req.ReasoningEffort != "" {
			body.ReasoningEffort = req.ReasoningEffort
		}
		if req.MaxTokens > 0 {
			body.MaxCompletionTokens = req.MaxTokens
		}
	}
	return body
}

type oaToolDelta struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaDelta struct {
	Content          *string           `json:"content"`
	Reasoning        *string           `json:"reasoning"`
	ReasoningContent *string           `json:"reasoning_content"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details"`
	ToolCalls        []oaToolDelta     `json:"tool_calls"`
}

type oaChunk struct {
	Choices []struct {
		Delta        oaDelta `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int      `json:"prompt_tokens"`
		CompletionTokens    int      `json:"completion_tokens"`
		Cost                *float64 `json:"cost"`
		PromptTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
		OpenCode *struct {
			ListCost  *float64 `json:"list_cost"`
			Allowance *float64 `json:"allowance"`
			Tokens    struct {
				CacheWrite5m int `json:"cache_write_5m"`
				CacheWrite1h int `json:"cache_write_1h"`
			} `json:"tokens"`
		} `json:"opencode"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func errorCode(code any) string {
	if code == nil {
		return ""
	}
	return fmt.Sprint(code)
}

type callSlot struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

func (o *OpenAI) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Message, Usage, error) {
	headers := o.streamHeaders()
	if o.OpenRouter {
		headers["X-Title"] = "qit"
		if req.SessionID != "" {
			headers["x-session-id"] = req.SessionID
		}
	}
	resp, err := postStream(ctx, o.BaseURL+"/chat/completions", headers, o.buildBody(req))
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	return runStream(resp.Body, &openAIStream{model: req.Model, onDelta: onDelta})
}

// streamHeaders returns the request headers, custom ones first so the
// headers this client owns always win.
func (o *OpenAI) streamHeaders() map[string]string {
	headers := make(map[string]string, len(o.Headers)+1)
	for k, v := range o.Headers {
		headers[k] = v
	}
	headers["Authorization"] = "Bearer " + o.APIKey
	return headers
}

type openAIStream struct {
	model   string
	onDelta func(Delta)
	text    strings.Builder
	slots   []*callSlot
	details reasoningMerger
	usage   Usage
	finish  string
	done    bool
}

func (s *openAIStream) handle(ev sseEvent) error {
	if string(ev.Data) == "[DONE]" {
		s.done = true
		return errStreamDone
	}
	var ch oaChunk
	if err := json.Unmarshal(ev.Data, &ch); err != nil {
		return fmt.Errorf("decode stream chunk: %w", err)
	}
	if ch.Error != nil {
		return &StreamError{Type: ch.Error.Type, Code: errorCode(ch.Error.Code), Message: ch.Error.Message}
	}
	if ch.Usage != nil {
		s.usage = Usage{
			Input:      ch.Usage.PromptTokens,
			Output:     ch.Usage.CompletionTokens,
			CacheRead:  ch.Usage.PromptTokensDetails.CachedTokens,
			CacheWrite: ch.Usage.PromptTokensDetails.CacheWriteTokens,
			Cost:       ch.Usage.Cost,
		}
		if oc := ch.Usage.OpenCode; oc != nil {
			s.usage.ListCost, s.usage.Allowance = oc.ListCost, oc.Allowance
			if s.usage.CacheWrite == 0 {
				s.usage.CacheWrite = oc.Tokens.CacheWrite5m + oc.Tokens.CacheWrite1h
			}
		}
	}
	for _, c := range ch.Choices {
		if c.FinishReason != nil && *c.FinishReason != "" {
			s.finish = *c.FinishReason
		}
		s.delta(c.Delta)
	}
	return nil
}

func (s *openAIStream) delta(d oaDelta) {
	reasoningShown := false
	for _, r := range []*string{d.Reasoning, d.ReasoningContent} {
		if r != nil && *r != "" {
			s.onDelta(Delta{Kind: DeltaReasoning, Text: *r})
			reasoningShown = true
			break
		}
	}
	for _, raw := range d.ReasoningDetails {
		t, hidden := s.details.add(raw)
		if t != "" && !reasoningShown {
			s.onDelta(Delta{Kind: DeltaReasoning, Text: t})
		} else if hidden && !reasoningShown {
			s.onDelta(Delta{Kind: DeltaActivity})
		}
	}
	if d.Content != nil && *d.Content != "" {
		s.text.WriteString(*d.Content)
		s.onDelta(Delta{Kind: DeltaText, Text: *d.Content})
	}
	for _, tc := range d.ToolCalls {
		if tc.Function.Name != "" || tc.Function.Arguments != "" {
			s.onDelta(Delta{Kind: DeltaActivity})
		}
		s.toolCall(tc)
	}
}

func (s *openAIStream) toolCall(tc oaToolDelta) {
	slot := findSlot(s.slots, tc.Index, tc.ID)
	if slot == nil {
		idx := len(s.slots)
		if tc.Index != nil {
			idx = *tc.Index
		}
		slot = &callSlot{index: idx, id: tc.ID}
		s.slots = append(s.slots, slot)
	}
	if slot.name == "" {
		slot.name = tc.Function.Name
	}
	slot.args.WriteString(tc.Function.Arguments)
}

func (s *openAIStream) result() (Message, Usage, streamEnd) {
	msg := Message{Role: RoleAssistant}
	for _, raw := range s.details.result() {
		msg.Blocks = append(msg.Blocks, Block{Type: BlockReasoning, Raw: raw, Model: s.model})
	}
	if s.text.Len() > 0 {
		msg.Blocks = append(msg.Blocks, Block{Type: BlockText, Text: s.text.String()})
	}
	for i, slot := range s.slots {
		id := slot.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		msg.Blocks = append(msg.Blocks, Block{Type: BlockToolUse, ID: id, Name: slot.name, Input: normalizeArgs(slot.args.String())})
	}
	return msg, s.usage, streamEnd{complete: s.done || s.finish != "", cutOff: s.finish == "length"}
}

func findSlot(slots []*callSlot, index *int, id string) *callSlot {
	if index == nil {
		if id != "" {
			for _, s := range slots {
				if s.id == id {
					return s
				}
			}
			return nil
		}
		if len(slots) > 0 {
			return slots[len(slots)-1]
		}
		return nil
	}
	for _, s := range slices.Backward(slots) {
		if s.index != *index {
			continue
		}
		if id != "" && s.id != "" && s.id != id {
			return nil
		}
		if id != "" && s.id == "" {
			s.id = id
		}
		return s
	}
	return nil
}

func normalizeArgs(args string) json.RawMessage {
	args = strings.TrimSpace(args)
	if args == "" {
		return json.RawMessage("{}")
	}
	if json.Valid([]byte(args)) {
		return json.RawMessage(args)
	}
	wrapped, _ := json.Marshal(map[string]string{"_invalid_json": args})
	return wrapped
}

type reasoningMerger struct {
	items []map[string]any
	byIdx map[float64]int
}

func (r *reasoningMerger) add(raw json.RawMessage) (string, bool) {
	var item map[string]any
	if err := json.Unmarshal(raw, &item); err != nil {
		return "", false
	}
	data, _ := item["data"].(string)
	if r.byIdx == nil {
		r.byIdx = map[float64]int{}
	}
	shown := ""
	for _, k := range []string{"summary", "text"} {
		if s, ok := item[k].(string); ok {
			shown += s
		}
	}
	idx, hasIdx := item["index"].(float64)
	if pos, ok := r.byIdx[idx]; hasIdx && ok {
		cur := r.items[pos]
		for k, v := range item {
			if s, ok := v.(string); ok && (k == "summary" || k == "text" || k == "data") {
				prev, _ := cur[k].(string)
				cur[k] = prev + s
				continue
			}
			cur[k] = v
		}
		return shown, data != ""
	}
	r.items = append(r.items, item)
	if hasIdx {
		r.byIdx[idx] = len(r.items) - 1
	}
	return shown, data != ""
}

func (r *reasoningMerger) result() []json.RawMessage {
	var out []json.RawMessage
	for _, it := range r.items {
		b, err := json.Marshal(it)
		if err == nil {
			out = append(out, b)
		}
	}
	return out
}
