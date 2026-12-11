package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const GeminiEndpoint = "https://generativelanguage.googleapis.com/v1beta/models"

type Gemini struct {
	BaseURL string
	APIKey  string
	Headers map[string]string
}

func NewGemini(baseURL, apiKey string, headers map[string]string) *Gemini {
	return &Gemini{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, Headers: headers}
}

type gmPart struct {
	Text             string          `json:"text,omitempty"`
	InlineData       *gmInlineData   `json:"inlineData,omitempty"`
	FunctionCall     *gmFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *gmFunctionResp `json:"functionResponse,omitempty"`
	Thought          bool            `json:"thought,omitempty"`
	ThoughtSignature string          `json:"thoughtSignature,omitempty"`
	Raw              json.RawMessage `json:"-"`
}

func (p gmPart) MarshalJSON() ([]byte, error) {
	if len(p.Raw) > 0 {
		return p.Raw, nil
	}
	type wire gmPart
	return json.Marshal(wire(p))
}

func (p *gmPart) UnmarshalJSON(data []byte) error {
	type wire gmPart
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = gmPart(decoded)
	p.Raw = append(p.Raw[:0], data...)
	return nil
}

type gmInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type gmFunctionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type gmFunctionResp struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Response any    `json:"response"`
}

type gmContent struct {
	Role  string   `json:"role,omitempty"`
	Parts []gmPart `json:"parts"`
}

type gmThinking struct {
	ThinkingBudget int `json:"thinkingBudget"`
}

type gmGeneration struct {
	MaxOutputTokens int         `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *gmThinking `json:"thinkingConfig,omitempty"`
}

type gmDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type gmTool struct {
	FunctionDeclarations []gmDeclaration `json:"functionDeclarations"`
}

type gmBody struct {
	Contents          []gmContent   `json:"contents"`
	GenerationConfig  *gmGeneration `json:"generationConfig,omitempty"`
	SystemInstruction *gmContent    `json:"systemInstruction,omitempty"`
	Tools             []gmTool      `json:"tools,omitempty"`
}

var geminiBudgets = map[string]int{
	"none": 0, "low": 1024, "medium": 8192, "high": 24576, "xhigh": 32768, "max": 65536,
}

const geminiEffortNames = "none, low, medium, high, xhigh, max"

func geminiThinking(effort string) (*gmThinking, error) {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "" {
		return nil, nil
	}
	if budget, ok := geminiBudgets[effort]; ok {
		return &gmThinking{ThinkingBudget: budget}, nil
	}
	if n, err := strconv.Atoi(effort); err == nil && n >= 0 {
		return &gmThinking{ThinkingBudget: n}, nil
	}
	return nil, fmt.Errorf("gemini cannot express reasoning effort %q: use %s, or a thinking budget of 0 or more", effort, geminiEffortNames)
}

func geminiPart(raw json.RawMessage) (gmPart, bool) {
	var p gmPart
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil {
		return gmPart{}, false
	}
	if p.Thought || p.ThoughtSignature != "" {
		return p, true
	}
	return gmPart{}, false
}

func withEmptyArgs(p gmPart) gmPart {
	p.FunctionCall.Args = json.RawMessage("{}")
	if len(p.Raw) == 0 {
		return p
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(p.Raw, &raw) != nil {
		p.Raw = nil
		return p
	}
	var call map[string]json.RawMessage
	if json.Unmarshal(raw["functionCall"], &call) != nil {
		p.Raw = nil
		return p
	}
	call["args"] = json.RawMessage("{}")
	callBytes, err := json.Marshal(call)
	if err != nil {
		p.Raw = nil
		return p
	}
	raw["functionCall"] = callBytes
	patched, err := json.Marshal(raw)
	if err != nil {
		p.Raw = nil
		return p
	}
	p.Raw = patched
	return p
}

func geminiParts(blocks []Block, refs map[string]gmPart) []gmPart {
	var out []gmPart
	for _, b := range blocks {
		switch b.Type {
		case BlockText:
			if b.Text == "" {
				if p, ok := geminiPart(b.Raw); ok {
					out = append(out, p)
				}
				continue
			}
			if p, ok := geminiPart(b.Raw); ok && p.Text == b.Text {
				out = append(out, p)
			} else {
				out = append(out, gmPart{Text: b.Text})
			}
		case BlockImage:
			out = append(out, gmPart{InlineData: &gmInlineData{MimeType: b.MediaType, Data: b.Data}})
		case BlockToolUse:
			args := b.Input
			if len(args) == 0 || InvalidArgs(args) {
				args = json.RawMessage("{}")
			}
			if p, ok := geminiPart(b.Raw); ok && p.FunctionCall != nil && p.FunctionCall.Name == b.Name {
				if len(p.FunctionCall.Args) == 0 || string(p.FunctionCall.Args) == "null" {
					p = withEmptyArgs(p)
				}
				refs[b.ID] = p
				out = append(out, p)
				continue
			}
			p := gmPart{FunctionCall: &gmFunctionCall{ID: b.ID, Name: b.Name, Args: args}}
			refs[b.ID] = p
			out = append(out, p)
		case BlockToolResult:
			name, id := b.Name, b.ToolUseID
			if ref, ok := refs[b.ToolUseID]; ok && ref.FunctionCall != nil {
				if name == "" {
					name = ref.FunctionCall.Name
				}
				id = ref.FunctionCall.ID
			}
			if name == "" {
				name = b.ToolUseID
			}
			text := b.Text
			if text == "" {
				text = "(no output)"
			}
			key := "output"
			if b.IsError {
				key = "error"
			}
			out = append(out, gmPart{FunctionResponse: &gmFunctionResp{
				ID: id, Name: name, Response: map[string]any{key: text},
			}})
			for _, img := range b.Images {
				out = append(out, gmPart{InlineData: &gmInlineData{MimeType: img.MediaType, Data: img.Data}})
			}
		case BlockReasoning:
			if p, ok := geminiPart(b.Raw); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

func geminiContents(messages []Message) []gmContent {
	refs := map[string]gmPart{}
	var out []gmContent
	for _, m := range MergeConsecutive(messages) {
		parts := geminiParts(m.Blocks, refs)
		if len(parts) == 0 {
			continue
		}
		role := "user"
		if m.Role == RoleAssistant {
			role = "model"
		}
		out = append(out, gmContent{Role: role, Parts: parts})
	}
	return out
}

func geminiBody(req Request) (gmBody, error) {
	var body gmBody
	thinking, err := geminiThinking(req.ReasoningEffort)
	if err != nil {
		return body, err
	}
	if req.System != "" {
		body.SystemInstruction = &gmContent{Parts: []gmPart{{Text: req.System}}}
	}
	body.Contents = geminiContents(req.Messages)
	if req.MaxTokens > 0 || thinking != nil {
		body.GenerationConfig = &gmGeneration{MaxOutputTokens: req.MaxTokens, ThinkingConfig: thinking}
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, gmTool{FunctionDeclarations: []gmDeclaration{{
			Name: t.Name, Description: t.Description, Parameters: t.Schema,
		}}})
	}
	return body, nil
}

func (g *Gemini) Stream(ctx context.Context, req Request, onDelta func(Delta)) (Message, Usage, error) {
	body, err := geminiBody(req)
	if err != nil {
		return Message{}, Usage{}, err
	}
	base := g.BaseURL
	if base == "" {
		base = GeminiEndpoint
	}
	endpoint := strings.TrimRight(base, "/") + "/" + url.PathEscape(req.Model) + ":streamGenerateContent?alt=sse"
	resp, err := postStream(ctx, endpoint, g.streamHeaders(), body)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	return runStream(resp.Body, &geminiStream{model: req.Model, onDelta: onDelta})
}

func (g *Gemini) streamHeaders() map[string]string {
	headers := make(map[string]string, len(g.Headers)+1)
	for k, v := range g.Headers {
		headers[k] = v
	}
	headers["x-goog-api-key"] = g.APIKey
	return headers
}

type gmUsage struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	CachedTokenCount     int `json:"cachedContentTokenCount"`
}

type gmCandidate struct {
	Content       gmContent `json:"content"`
	FinishReason  string    `json:"finishReason"`
	FinishMessage string    `json:"finishMessage"`
}

type gmChunk struct {
	Candidates []gmCandidate `json:"candidates"`
	Usage      *gmUsage      `json:"usageMetadata"`
	Error      *struct {
		Message string `json:"message"`
	} `json:"error"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
}

type geminiStream struct {
	model   string
	onDelta func(Delta)
	parts   []gmPart
	usage   Usage
	finish  string
	done    bool
}

func (s *geminiStream) handle(ev sseEvent) error {
	if string(ev.Data) == "[DONE]" {
		s.done = true
		return errStreamDone
	}
	var ch gmChunk
	if err := json.Unmarshal(ev.Data, &ch); err != nil {
		return fmt.Errorf("decode stream chunk: %w", err)
	}
	if ch.Error != nil {
		return &StreamError{Message: ch.Error.Message}
	}
	if ch.PromptFeedback != nil && ch.PromptFeedback.BlockReason != "" {
		return &StreamError{Type: "safety", Message: "prompt blocked with " + ch.PromptFeedback.BlockReason}
	}
	if ch.Usage != nil {
		s.usage = Usage{
			Input:     max(0, ch.Usage.PromptTokenCount-ch.Usage.CachedTokenCount),
			Output:    ch.Usage.CandidatesTokenCount + ch.Usage.ThoughtsTokenCount,
			CacheRead: ch.Usage.CachedTokenCount,
		}
	}
	for _, cand := range ch.Candidates {
		if cand.FinishReason != "" {
			s.finish = cand.FinishReason
		}
		for _, p := range cand.Content.Parts {
			if p.FunctionCall != nil || p.InlineData != nil || p.Thought && p.Text != "" {
				s.onDelta(Delta{Kind: DeltaActivity})
			}
			if p.Thought && p.FunctionCall == nil {
				s.parts = append(s.parts, p)
				continue
			}
			if p.Text != "" {
				s.onDelta(Delta{Kind: DeltaText, Text: p.Text})
			}
			s.parts = append(s.parts, p)
		}
	}
	return nil
}

func (s *geminiStream) result() (Message, Usage, streamEnd) {
	msg := Message{Role: RoleAssistant}
	missing := map[string]int{}
	for _, p := range s.parts {
		msg.Blocks = append(msg.Blocks, geminiOutput(p, missing)...)
	}
	complete := s.done || s.finish != ""
	if s.finish != "" && s.finish != "STOP" && s.finish != "MAX_TOKENS" {
		return msg, s.usage, streamEnd{complete: complete, refused: true}
	}
	return msg, s.usage, streamEnd{complete: complete, cutOff: s.finish == "MAX_TOKENS"}
}

func geminiOutput(p gmPart, missing map[string]int) []Block {
	var out []Block
	raw, _ := json.Marshal(p)
	if p.Thought && p.FunctionCall == nil {
		return []Block{{Type: BlockReasoning, Raw: raw}}
	}
	if p.Text != "" {
		b := Block{Type: BlockText, Text: p.Text}
		if p.ThoughtSignature != "" || p.Thought {
			b.Raw = raw
		}
		out = append(out, b)
	}
	if p.FunctionCall != nil {
		id := p.FunctionCall.ID
		if id == "" {
			missing[p.FunctionCall.Name]++
			id = p.FunctionCall.Name
			if n := missing[p.FunctionCall.Name]; n > 1 {
				id = id + "_" + strconv.Itoa(n)
			}
		}
		args := p.FunctionCall.Args
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		out = append(out, Block{Type: BlockToolUse, ID: id, Name: p.FunctionCall.Name, Input: args, Raw: raw})
	}
	if len(out) == 0 && len(raw) > 0 && (p.ThoughtSignature != "" || p.Thought) {
		out = append(out, Block{Type: BlockReasoning, Raw: raw})
	}
	return out
}
