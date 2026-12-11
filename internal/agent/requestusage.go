package agent

import (
	"context"
	"hash/maphash"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/llm"
)

const (
	requestTurn       = "turn"
	requestCompaction = "compaction"
)

type requestPrefix struct {
	seed   maphash.Seed
	header uint64
	tokens int
	blocks []requestBlock
}

type requestBlock struct {
	hash   uint64
	tokens int
}

func hashFields(h *maphash.Hash, fields ...string) {
	for _, field := range fields {
		_, _ = h.WriteString(strconv.Itoa(len(field)))
		_ = h.WriteByte(':')
		_, _ = h.WriteString(field)
	}
}

func (p *requestPrefix) measure(l live, req llm.Request, unclipped []llm.Message, d *llm.RequestUsage) {
	var h maphash.Hash
	if p.seed != (maphash.Seed{}) {
		h.SetSeed(p.seed)
	}
	cacheControl := "auto"
	if l.cfg.CacheControl != nil {
		cacheControl = strconv.FormatBool(*l.cfg.CacheControl)
	}
	parts := req.SystemParts()
	hashFields(&h, l.cfg.Provider, l.cfg.API, l.cfg.BaseURL, req.Model, req.ReasoningEffort, req.CacheTTL, cacheControl, strconv.Itoa(len(parts)))
	n := len(req.System)
	for _, part := range parts {
		hashFields(&h, strconv.FormatBool(part.Cache), part.Text)
	}
	for _, def := range req.Tools {
		hashFields(&h, def.Name, def.Description, string(def.Schema))
		n += len(def.Description) + len(def.Schema)
	}
	next := requestPrefix{seed: h.Seed(), header: h.Sum64(), tokens: n / 4}
	d.EstimatedInputAfter = next.tokens
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				d.ToolResultBytes += len(b.Text)
				d.ToolResults++
			}
			next.blocks = append(next.blocks, measureBlock(&h, m.Role, b))
		}
		d.EstimatedInputAfter += msgTokens(m)
	}
	d.EstimatedInputBefore = d.EstimatedInputAfter
	if unclipped != nil {
		d.EstimatedInputBefore = next.tokens
		for _, m := range unclipped {
			d.EstimatedInputBefore += msgTokens(m)
		}
	}
	d.PrefixChange, d.SharedPrefixTokens = p.compare(next)
	*p = next
}

func measureBlock(h *maphash.Hash, role llm.Role, b llm.Block) requestBlock {
	h.Reset()
	hashFields(h, string(role), string(b.Type), b.Text, string(b.Raw), b.Model, b.ID, b.Name, string(b.Input), b.ToolUseID, strconv.FormatBool(b.IsError), b.MediaType, b.Data)
	for _, img := range b.Images {
		hashFields(h, img.MediaType, img.Data)
	}
	return requestBlock{hash: h.Sum64(), tokens: (blockChars([]llm.Block{b}) + len(b.Raw) + len(b.Input)) / 4}
}

func (p requestPrefix) compare(next requestPrefix) (string, int) {
	if p.seed == (maphash.Seed{}) {
		return "first", 0
	}
	if p.header != next.header {
		return "changed", 0
	}
	shared, i := next.tokens, 0
	for i < len(p.blocks) && i < len(next.blocks) && p.blocks[i].hash == next.blocks[i].hash {
		shared += next.blocks[i].tokens
		i++
	}
	switch {
	case i < len(p.blocks):
		return "changed", shared
	case i < len(next.blocks):
		return "extended", shared
	default:
		return "same", shared
	}
}

func (a *Agent) requestStream(ctx context.Context, l live, req llm.Request, kind string, attempt int, overflow bool, unclipped []llm.Message, onDelta func(llm.Delta)) (llm.Message, llm.Usage, error) {
	if l.session == nil {
		return l.provider.Stream(ctx, req, onDelta)
	}
	if a.env.Activity != nil && !a.conv.modelOutputReported {
		show := onDelta
		onDelta = func(d llm.Delta) {
			if !a.conv.modelOutputReported && (d.Kind == llm.DeltaActivity || strings.TrimSpace(d.Text) != "") {
				a.conv.modelOutputReported = true
				a.env.Activity(subagentOutputActivity, "")
			}
			show(d)
		}
	}
	d := &llm.RequestUsage{
		Kind: kind, Attempt: attempt, AfterOverflow: overflow,
		API: l.cfg.API, Provider: l.cfg.Provider, ReasoningEffort: req.ReasoningEffort, CacheTTL: req.CacheTTL,
		Reduction: "disabled", Outcome: "ok",
	}
	original := req.Messages
	ttl, _ := time.ParseDuration(req.CacheTTL)
	eligible := l.cfg.RequestReduction && l.cfg.API == "anthropic" && (ttl == 5*time.Minute || ttl == time.Hour)
	if unclipped != nil {
		d.Reduction = "overflow_compaction"
	} else if eligible {
		if reduced := a.conv.reduction.apply(req.Messages, func() string {
			if scratch := a.env.Scratch(); scratch != "" {
				return filepath.Join(scratch, "reduced-logs")
			}
			return ""
		}, d, ttl, time.Now()); reduced != nil {
			unclipped, req.Messages = req.Messages, reduced
		}
	} else {
		a.conv.reduction.logs = nil
		if l.cfg.RequestReduction {
			d.Reduction = "unsupported_cache"
		}
	}
	a.conv.requestPrefix.measure(l, req, unclipped, d)
	ctx = llm.CountRequestAttempts(ctx, &d.HTTPAttempts)
	start := time.Now()
	msg, usage, err := l.provider.Stream(ctx, req, onDelta)
	d.DurationMS = time.Since(start).Milliseconds()
	if d.HTTPAttempts > 0 || err == nil {
		track := eligible && err == nil && d.Reduction != "overflow_compaction"
		a.conv.reduction.finish(original, req.Messages, track, ttl, time.Now())
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		d.Outcome = "canceled"
	case contextTooLong(err):
		d.Outcome = "overflow"
	default:
		d.Outcome = "error"
	}
	usage.Request = d
	return msg, usage, err
}
