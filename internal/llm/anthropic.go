package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type Anthropic struct {
	BaseURL string
	APIKey  string
}

func NewAnthropic(baseURL, apiKey string) *Anthropic {
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	baseURL = strings.TrimSuffix(baseURL, "/v1")
	return &Anthropic{BaseURL: baseURL, APIKey: apiKey}
}

var badToolID = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func toolID(id string) string {
	return badToolID.ReplaceAllString(id, "_")
}

type cacheControl struct {
	TTL  string `json:"ttl,omitempty"`
	Type string `json:"type"`
}

func cacheMark(ttl string) cacheControl {
	m := cacheControl{Type: "ephemeral"}
	if ttl == "1h" {
		m.TTL = "1h"
	}
	return m
}

// The request body is built from these types rather than ad hoc maps. Struct
// fields encode in declaration order, so each type lists its fields in the
// key order JSON encoding gave the maps this replaced; the output stays
// byte-identical.
type anthText struct {
	CacheControl *cacheControl `json:"cache_control,omitempty"`
	Text         string        `json:"text"`
	Type         string        `json:"type"`
}

type anthImageSource struct {
	Data      string `json:"data"`
	MediaType string `json:"media_type"`
	Type      string `json:"type"`
}

type anthImage struct {
	CacheControl *cacheControl   `json:"cache_control,omitempty"`
	Source       anthImageSource `json:"source"`
	Type         string          `json:"type"`
}

type anthToolUse struct {
	CacheControl *cacheControl   `json:"cache_control,omitempty"`
	ID           string          `json:"id"`
	Input        json.RawMessage `json:"input"`
	Name         string          `json:"name"`
	Type         string          `json:"type"`
}

type anthToolResult struct {
	CacheControl *cacheControl `json:"cache_control,omitempty"`
	Content      []any         `json:"content"`
	IsError      bool          `json:"is_error,omitempty"`
	ToolUseID    string        `json:"tool_use_id"`
	Type         string        `json:"type"`
}

type anthMessage struct {
	Content []any  `json:"content"`
	Role    string `json:"role"`
}

type anthTool struct {
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	Name        string          `json:"name"`
}

type anthThinking struct {
	Display string `json:"display,omitempty"`
	Type    string `json:"type"`
}

type anthOutputConfig struct {
	Effort string `json:"effort"`
}

type anthBody struct {
	MaxTokens    int               `json:"max_tokens"`
	Messages     []anthMessage     `json:"messages"`
	Model        string            `json:"model"`
	OutputConfig *anthOutputConfig `json:"output_config,omitempty"`
	Stream       bool              `json:"stream"`
	System       []anthText        `json:"system,omitempty"`
	Thinking     *anthThinking     `json:"thinking,omitempty"`
	Tools        []anthTool        `json:"tools,omitempty"`
}

func anthropicImage(b Block) anthImage {
	return anthImage{
		Source: anthImageSource{Data: b.Data, MediaType: b.MediaType, Type: "base64"},
		Type:   "image",
	}
}

func (a *Anthropic) content(m Message, model string) []any {
	var out []any
	for _, b := range m.Blocks {
		switch b.Type {
		case BlockText:
			if b.Text != "" {
				out = append(out, anthText{Text: b.Text, Type: "text"})
			}
		case BlockImage:
			out = append(out, anthropicImage(b))
		case BlockReasoning:
			if b.Model != model || len(b.Raw) == 0 {
				continue
			}
			var raw map[string]any
			if json.Unmarshal(b.Raw, &raw) == nil && (raw["type"] == "thinking" || raw["type"] == "redacted_thinking") {
				out = append(out, raw)
			}
		case BlockToolUse:
			input := b.Input
			if len(input) == 0 || InvalidArgs(input) {
				input = json.RawMessage("{}")
			}
			out = append(out, anthToolUse{ID: toolID(b.ID), Input: input, Name: b.Name, Type: "tool_use"})
		case BlockToolResult:
			text := b.Text
			if text == "" {
				text = "(no output)"
			}
			parts := []any{anthText{Text: text, Type: "text"}}
			for _, img := range b.Images {
				parts = append(parts, anthropicImage(img))
			}
			out = append(out, anthToolResult{Content: parts, IsError: b.IsError, ToolUseID: toolID(b.ToolUseID), Type: "tool_result"})
		}
	}
	return out
}

func InvalidArgs(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return true
	}
	_, bad := obj["_invalid_json"]
	return bad
}

var modelVersion = regexp.MustCompile(`(opus|sonnet|haiku|fable|mythos)-(\d)(?:[-.](\d)(?:\D|$))?`)

type ClaudeModel struct {
	Family string
	Major  int
	Minor  int
}

func ParseClaude(model string) (ClaudeModel, bool) {
	v := modelVersion.FindStringSubmatch(model)
	if v == nil {
		return ClaudeModel{}, false
	}
	m := ClaudeModel{Family: v[1], Major: int(v[2][0] - '0')}
	if v[3] != "" {
		m.Minor = int(v[3][0] - '0')
	}
	return m, true
}

func (m ClaudeModel) AtLeast46() bool {
	return m.Major >= 5 || m.Major == 4 && m.Minor >= 6
}

func supportsAdaptive(model string) bool {
	model = strings.ToLower(model)
	if strings.Contains(model, "claude-3") {
		return false
	}
	m, ok := ParseClaude(model)
	return !ok || m.Family == "fable" || m.Family == "mythos" || m.AtLeast46()
}

func (a *Anthropic) buildBody(req Request) anthBody {
	var msgs []anthMessage
	for _, m := range MergeConsecutive(req.Messages) {
		c := a.content(m, req.Model)
		if len(c) == 0 {
			continue
		}
		msgs = append(msgs, anthMessage{Content: c, Role: string(m.Role)})
	}
	if n := len(msgs); n > 0 {
		setCacheControl(msgs[n-1].Content, cacheMark(req.CacheTTL))
	}
	body := anthBody{
		MaxTokens: req.MaxTokens,
		Messages:  msgs,
		Model:     req.Model,
		Stream:    true,
	}
	if req.System != "" {
		for _, part := range req.SystemParts() {
			block := anthText{Text: part.Text, Type: "text"}
			if part.Cache {
				mark := cacheMark(req.CacheTTL)
				block.CacheControl = &mark
			}
			body.System = append(body.System, block)
		}
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, anthTool{Description: t.Description, InputSchema: t.Schema, Name: t.Name})
	}
	switch {
	case req.ReasoningEffort == "none":
		body.Thinking = &anthThinking{Type: "disabled"}
	case supportsAdaptive(req.Model):
		body.Thinking = &anthThinking{Display: "summarized", Type: "adaptive"}
		if e := anthropicEffort(req.ReasoningEffort); e != "" {
			body.OutputConfig = &anthOutputConfig{Effort: e}
		}
	}
	return body
}

func setCacheControl(parts []any, mark cacheControl) {
	last := len(parts) - 1
	switch p := parts[last].(type) {
	case anthText:
		p.CacheControl = &mark
		parts[last] = p
	case anthImage:
		p.CacheControl = &mark
		parts[last] = p
	case anthToolUse:
		p.CacheControl = &mark
		parts[last] = p
	case anthToolResult:
		p.CacheControl = &mark
		parts[last] = p
	case map[string]any:
		p["cache_control"] = &mark
	}
}

func anthropicEffort(e string) string {
	switch e {
	case "minimal", "low":
		return "low"
	case "medium", "high", "xhigh", "max":
		return e
	}
	return ""
}

type anthEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage anthUsage `json:"usage"`
	} `json:"message"`
	ContentBlock json.RawMessage `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthUsage `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type anthUsage struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
}

type anthBlock struct {
	kind  string
	raw   map[string]any
	text  strings.Builder
	sig   strings.Builder
	input strings.Builder
}

func (a *Anthropic) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Message, Usage, error) {
	headers := map[string]string{"x-api-key": a.APIKey, "anthropic-version": "2023-06-01"}
	resp, err := postStream(ctx, a.BaseURL+"/v1/messages", headers, a.buildBody(req))
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	return runStream(resp.Body, &anthropicStream{model: req.Model, onDelta: onDelta})
}

const maxContentBlocks = 1024

type anthropicStream struct {
	model   string
	onDelta func(Delta)
	blocks  []*anthBlock
	usage   anthUsage
	stop    string
	done    bool
}

func (s *anthropicStream) handle(ev sseEvent) error {
	var e anthEvent
	if err := json.Unmarshal(ev.Data, &e); err != nil {
		return fmt.Errorf("decode stream event: %w", err)
	}
	switch e.Type {
	case "message_start":
		s.usage = e.Message.Usage
	case "content_block_start", "content_block_delta":
		if e.Index < 0 || e.Index >= maxContentBlocks {
			return fmt.Errorf("stream event with content block index %d out of range (0-%d)", e.Index, maxContentBlocks-1)
		}
		if e.Type == "content_block_start" {
			s.startBlock(e)
		} else {
			s.delta(e)
		}
	case "message_delta":
		s.messageDelta(e)
	case "message_stop":
		s.done = true
		return errStreamDone
	case "error":
		if e.Error != nil {
			return &StreamError{Type: e.Error.Type, Message: e.Error.Message}
		}
		return &StreamError{}
	}
	return nil
}

func (s *anthropicStream) startBlock(e anthEvent) {
	var raw map[string]any
	_ = json.Unmarshal(e.ContentBlock, &raw)
	kind, _ := raw["type"].(string)
	for len(s.blocks) <= e.Index {
		s.blocks = append(s.blocks, nil)
	}
	b := &anthBlock{kind: kind, raw: raw}
	text, _ := raw["text"].(string)
	b.text.WriteString(text)
	s.blocks[e.Index] = b
	thinking, _ := raw["thinking"].(string)
	if text != "" || thinking != "" || kind == "redacted_thinking" || kind == "tool_use" {
		s.onDelta(Delta{Kind: DeltaActivity})
	}
}

func (s *anthropicStream) delta(e anthEvent) {
	if e.Index >= len(s.blocks) || s.blocks[e.Index] == nil {
		return
	}
	b := s.blocks[e.Index]
	switch e.Delta.Type {
	case "text_delta":
		b.text.WriteString(e.Delta.Text)
		s.onDelta(Delta{Kind: DeltaText, Text: e.Delta.Text})
	case "thinking_delta":
		b.text.WriteString(e.Delta.Thinking)
		s.onDelta(Delta{Kind: DeltaReasoning, Text: e.Delta.Thinking})
	case "signature_delta":
		b.sig.WriteString(e.Delta.Signature)
	case "input_json_delta":
		b.input.WriteString(e.Delta.PartialJSON)
	}
}

func (s *anthropicStream) messageDelta(e anthEvent) {
	if e.Delta.StopReason != "" {
		s.stop = e.Delta.StopReason
	}
	if e.Usage == nil {
		return
	}
	s.usage.OutputTokens = e.Usage.OutputTokens
	if e.Usage.InputTokens > 0 {
		s.usage.InputTokens = e.Usage.InputTokens
	}
	if e.Usage.CacheReadTokens > 0 {
		s.usage.CacheReadTokens = e.Usage.CacheReadTokens
	}
	if e.Usage.CacheCreationTokens > 0 {
		s.usage.CacheCreationTokens = e.Usage.CacheCreationTokens
	}
}

func (s *anthropicStream) result() (Message, Usage, streamEnd) {
	u := Usage{
		Input:      s.usage.InputTokens + s.usage.CacheReadTokens + s.usage.CacheCreationTokens,
		Output:     s.usage.OutputTokens,
		CacheRead:  s.usage.CacheReadTokens,
		CacheWrite: s.usage.CacheCreationTokens,
	}
	msg := Message{Role: RoleAssistant}
	for i, b := range s.blocks {
		if b != nil {
			msg.Blocks = append(msg.Blocks, b.block(i, s.model)...)
		}
	}
	return msg, u, streamEnd{complete: s.done, cutOff: s.stop == "max_tokens", refused: s.stop == "refusal"}
}

func (b *anthBlock) block(i int, model string) []Block {
	switch b.kind {
	case "text":
		if b.text.Len() > 0 {
			return []Block{{Type: BlockText, Text: b.text.String()}}
		}
	case "thinking":
		raw, _ := json.Marshal(map[string]any{"type": "thinking", "thinking": b.text.String(), "signature": b.sig.String()})
		return []Block{{Type: BlockReasoning, Raw: raw, Model: model}}
	case "redacted_thinking":
		raw, _ := json.Marshal(b.raw)
		return []Block{{Type: BlockReasoning, Raw: raw, Model: model}}
	case "tool_use":
		id, _ := b.raw["id"].(string)
		if id == "" {
			id = fmt.Sprintf("toolu_%d", i)
		}
		name, _ := b.raw["name"].(string)
		return []Block{{Type: BlockToolUse, ID: id, Name: name, Input: normalizeArgs(b.input.String())}}
	}
	return nil
}
