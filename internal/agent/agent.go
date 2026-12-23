package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/session"
	"github.com/paul-nameless/qit/internal/tools"
)

type Display interface {
	tools.UI
	Text(s string)
	Reasoning(s string)
	EndBlock()
	Info(s string)
	Error(s string)
}

type StopHook func(ctx context.Context, lastText string, active bool) (cont bool, reason string)

type Options struct {
	Config             config.Config
	Cwd                string
	Provider           llm.Provider
	UI                 Display
	Headless           bool
	Mode               config.Mode
	Tool               *tools.Tool
	Subagent           tools.SubagentFunc
	BackgroundSubagent func() tools.SubagentFunc
	ReportActivity     bool
	SpillDir           string
}

type Agent struct {
	cwd      string
	ui       Display
	headless bool
	env      *tools.Env
	mode     atomic.Int32

	mu   sync.Mutex
	live live

	busy sync.Mutex
	conv conversation
}

type live struct {
	cfg       config.Config
	provider  llm.Provider
	session   *session.Session
	system    SystemPrompt
	steer     []llm.Block
	ctxTokens int
}

type conversation struct {
	messages      []llm.Message
	tool          *tools.Tool
	onStop        StopHook
	announced     config.Mode
	carry         []llm.Block
	paused        bool
	thrashAt      int
	compactBase   int
	windowWarned  bool
	delegated     bool
	requestPrefix requestPrefix
	reduction     requestReduction

	modelOutputReported bool
}

func New(o Options) *Agent {
	a := &Agent{cwd: o.Cwd, ui: o.UI, headless: o.Headless}
	a.mode.Store(int32(o.Mode))
	subagents := tools.NewSubagents()
	subagents.SetStallAfter(time.Duration(o.Config.SubagentStallAfter) * time.Second)
	subagents.SetHardLimit(time.Duration(o.Config.SubagentHardLimit) * time.Second)
	var lsp *tools.LSPManager
	if o.Config.LSPOn() {
		lsp = tools.NewLSPManager(o.Config.LSPSettings())
	}
	env := &tools.Env{Cwd: o.Cwd, Mode: a.Mode, Scratch: a.scratch, Writable: o.Config.ProjectWritable, Allow: o.Config.ReadOnlyAllow, BashTimeout: o.Config.BashTimeout, SpillDir: o.SpillDir, Subagent: o.Subagent, BackgroundSubagent: o.BackgroundSubagent, Subagents: subagents, Jobs: tools.NewJobs(), Jev: o.Config.JevSettings(), LSP: lsp}
	a.env = env
	if o.ReportActivity {
		a.env.Activity = a.recordActivity
	}
	a.live = live{cfg: o.Config, provider: o.Provider}
	a.conv.tool = o.Tool
	return a
}

func (a *Agent) recordActivity(kind, text string) {
	if s := a.Session(); s != nil {
		if err := s.Activity(kind, text); err != nil {
			a.ui.Error("session: " + err.Error())
		}
	}
}

const modeUnknown config.Mode = -1

const (
	readOnlyNote   = "<mode>Read-only mode is on: write and edit are refused, and bash only runs allowlisted read-only commands.</mode>"
	projectNote    = "<mode>Project mode is on: write, edit and bash can only change files inside the working directory (plus temp and build caches), not .git/config or .git/hooks; bash runs sandboxed with the network on; git cannot change its config, so remotes and upstreams cannot be set.</mode>"
	yoloNote       = "<mode>Yolo mode is on: all tools are available with no limits.</mode>"
	legacyYoloNote = "<mode>Read-only mode is off: all tools are available again.</mode>"
)

var modeNotes = map[config.Mode]string{config.ModeReadOnly: readOnlyNote, config.ModeProject: projectNote, config.ModeYolo: yoloNote}

func (a *Agent) Mode() config.Mode { return config.Mode(a.mode.Load()) }

func (a *Agent) SetMode(m config.Mode) {
	if a.env != nil && a.env.LSP != nil {
		a.env.LSP.SetMode(func() { a.mode.Store(int32(m)) })
		return
	}
	a.mode.Store(int32(m))
}

func (a *Agent) scratch() string {
	if s := a.Session(); s != nil {
		return ensureScratch(ScratchDir(s.ID))
	}
	return ""
}

func (a *Agent) Cwd() string { return a.cwd }

func (a *Agent) snapshot() live {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.live
}

func (a *Agent) Config() config.Config { return a.snapshot().cfg }

func (a *Agent) Model() string { return a.snapshot().cfg.Model }

func (a *Agent) Session() *session.Session { return a.snapshot().session }

func (a *Agent) System() string { return a.snapshot().system.Text }

func (a *Agent) Messages() []llm.Message {
	a.busy.Lock()
	defer a.busy.Unlock()
	return slices.Clone(a.conv.messages)
}

func (a *Agent) setSession(s *session.Session) {
	a.mu.Lock()
	old := a.live.session
	a.live.session = s
	a.mu.Unlock()
	if old != nil && old != s {
		old.Close()
	}
}

func (a *Agent) resetConversation(msgs []llm.Message) {
	a.conv.messages = msgs
	a.conv.requestPrefix = requestPrefix{}
	a.conv.reduction = requestReduction{}
	a.conv.modelOutputReported = false
	a.env.ForgetFiles()
	a.env.ForgetWorkflow()
	a.conv.announced, a.conv.carry = config.ModeYolo, nil
	a.conv.paused, a.conv.thrashAt, a.conv.compactBase, a.conv.delegated = false, 0, 0, false
}

func (a *Agent) Reset(s *session.Session) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.env.Jobs.KillAll()
	a.env.Subagents.Reset(0)
	if a.env.LSP != nil {
		a.env.LSP.Reset()
	}
	a.resetVM(false)
	a.setSession(s)
	a.resetConversation(nil)
	a.SetContextTokens(0)
}

func (a *Agent) Load(s *session.Session, ld session.Loaded) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.env.Jobs.KillAll()
	a.env.Subagents.Reset(ld.SubagentCalls)
	if a.env.LSP != nil {
		a.env.LSP.Reset()
	}
	a.resetVM(hasCells(ld.Messages))
	a.setSession(s)
	a.resetConversation(ld.Messages)
	a.restoreMode()
	if ld.CtxTokens == 0 {
		ld.CtxTokens = a.estimateTokens()
	}
	a.SetContextTokens(ld.CtxTokens)
}

func hasCells(msgs []llm.Message) bool {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolUse && b.Name == tools.RunName {
				return true
			}
		}
	}
	return false
}

func (a *Agent) update(edit func(*live)) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	edit(&a.live)
}

func (a *Agent) Reconfigure(cfg config.Config, p llm.Provider) {
	var stopLSP func()
	a.update(func(l *live) {
		l.cfg, l.provider = cfg, p
		a.env.Allow, a.env.Writable, a.env.BashTimeout = cfg.ReadOnlyAllow, cfg.ProjectWritable, cfg.BashTimeout
		a.env.Jev = cfg.JevSettings()
		if a.env.LSP != nil {
			stopLSP = a.env.LSP.Configure(cfg.LSPSettings(), cfg.LSPOn(), cfg.ReadOnlyAllow, cfg.ProjectWritable)
		}
		a.conv.windowWarned = false
		a.conv.paused, a.conv.thrashAt, a.conv.compactBase = false, 0, 0
	})
	if stopLSP != nil {
		stopLSP()
	}
}

func (a *Agent) ReplaceFunction(f *tools.Function) {
	a.busy.Lock()
	defer a.busy.Unlock()
	if a.conv.tool != nil {
		a.conv.tool.Replace(f)
	}
}

func (a *Agent) resetVM(hadCells bool) {
	if a.conv.tool != nil {
		a.conv.tool.Reset(hadCells)
	}
}

func (a *Agent) toolDefs() []llm.ToolDef {
	if a.conv.tool == nil {
		return nil
	}
	return []llm.ToolDef{a.conv.tool.Def}
}

func (a *Agent) execute(ctx context.Context, calls []llm.Block) []llm.Block {
	if a.conv.tool != nil {
		return a.conv.tool.Execute(ctx, a.env, calls, a.ui)
	}
	out := make([]llm.Block, len(calls))
	for i, c := range calls {
		text := fmt.Sprintf("unknown tool %q", c.Name)
		if c.Name == "subagent" {
			text = "subagents are not available in this process. -no-tools has no tools at all; answer from the prompt and input alone."
		}
		out[i] = llm.Block{Type: llm.BlockToolResult, ToolUseID: c.ID, Text: text, IsError: true}
	}
	return out
}

func (a *Agent) Spill(out string) (string, error) {
	return a.env.Spill(out)
}

func (a *Agent) SetHooks(pre tools.Hook, post tools.PostHook, stop StopHook) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.env.PreHook, a.env.PostHook = pre, post
	a.conv.onStop = stop
}

func (a *Agent) SetSystem(sp SystemPrompt) {
	a.update(func(l *live) { l.system = sp })
}

func (a *Agent) EditConfig(edit func(*config.Config)) {
	a.update(func(l *live) { edit(&l.cfg) })
}

func (a *Agent) ContextTokens() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.live.ctxTokens
}

func (a *Agent) SetContextTokens(n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.live.ctxTokens = n
}

func (a *Agent) Queue(blocks []llm.Block) {
	a.mu.Lock()
	a.live.steer = append(a.live.steer, blocks...)
	a.mu.Unlock()
}

func (a *Agent) Jobs() *tools.Jobs { return a.env.Jobs }

func (a *Agent) Subagents() *tools.Subagents { return a.env.Subagents }

func (a *Agent) LSPManager() *tools.LSPManager { return a.env.LSP }

func (a *Agent) jobBlocks() []llm.Block {
	var out []llm.Block
	for _, n := range a.env.Jobs.TakeNotices() {
		a.ui.Info(fmt.Sprintf("background job %d finished: %s", n.ID, n.Status))
		out = append(out, llm.Block{Type: llm.BlockText, Text: n.Text})
	}
	return out
}

func (a *Agent) subagentBlocks() []llm.Block {
	var out []llm.Block
	for _, n := range a.env.Subagents.TakeNotices() {
		a.ui.Info(fmt.Sprintf("background subagent %d finished: %s", n.ID, n.Status))
		out = append(out, llm.Block{Type: llm.BlockText, Text: n.Text})
	}
	return out
}

func (a *Agent) awaitJobs(ctx context.Context) bool {
	announced := false
	for {
		if !a.headless {
			return a.env.Jobs.HasNotices()
		}
		ids := a.env.Jobs.Waiting()
		if a.env.Jobs.HasNotices() {
			return true
		}
		if len(ids) == 0 {
			return false
		}
		if !announced {
			announced = true
			a.ui.Info(fmt.Sprintf("waiting for background %s to finish before the run ends", jobList(ids)))
		}
		select {
		case <-ctx.Done():
			return false
		case <-a.env.Jobs.Changed():
		}
	}
}

func (a *Agent) awaitSubagents(ctx context.Context) bool {
	announced := false
	for {
		if !a.headless {
			return a.env.Subagents.HasNotices()
		}
		ids := a.env.Subagents.Waiting()
		if a.env.Subagents.HasNotices() {
			return true
		}
		if len(ids) == 0 {
			return false
		}
		if !announced {
			announced = true
			a.ui.Info(fmt.Sprintf("waiting for background subagent %s to finish before the run ends", taskList(ids)))
		}
		select {
		case <-ctx.Done():
			return false
		case <-a.env.Subagents.Changed():
		}
	}
}

func (a *Agent) jobsNudge(nudged *bool) ([]llm.Block, bool) {
	if !a.headless || *nudged || a.env.Jobs.HasNotices() {
		return nil, false
	}
	ids := a.env.Jobs.Waiting()
	if len(ids) == 0 {
		return nil, false
	}
	*nudged = true
	verb := "is"
	if len(ids) > 1 {
		verb = "are"
	}
	text := fmt.Sprintf("<background-jobs>Background %s %s still running, and this run waits for running jobs before it ends. Kill servers and anything else you no longer need with jobs({kill: N}). Then reply with your complete final answer again: only your last reply is returned. To wait for the rest, reply with it now.</background-jobs>", jobList(ids), verb)
	return []llm.Block{{Type: llm.BlockText, Text: text}}, true
}

func (a *Agent) subagentNudge(nudged *bool) ([]llm.Block, bool) {
	if !a.headless || *nudged || a.env.Subagents.HasNotices() {
		return nil, false
	}
	ids := a.env.Subagents.Waiting()
	if len(ids) == 0 {
		return nil, false
	}
	*nudged = true
	verb := "is"
	if len(ids) > 1 {
		verb = "are"
	}
	text := fmt.Sprintf("<background-subagents>Background subagent %s %s still running, and this run waits for them before it ends. Query one with subagent_status(N) and stop any you no longer need with subagent_cancel(N). Then reply with your complete final answer again: only your last reply is returned.</background-subagents>", taskList(ids), verb)
	return []llm.Block{{Type: llm.BlockText, Text: text}}, true
}

func taskList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	if len(ids) == 1 {
		return "task " + parts[0]
	}
	return "tasks " + strings.Join(parts, ", ")
}

func jobList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	if len(ids) == 1 {
		return "job " + parts[0]
	}
	return "jobs " + strings.Join(parts, ", ")
}

func (a *Agent) DrainQueue() []llm.Block {
	a.mu.Lock()
	defer a.mu.Unlock()
	q := a.live.steer
	a.live.steer = nil
	return q
}

func lastModeNote(msgs []llm.Message) (config.Mode, bool) {
	for _, msg := range slices.Backward(msgs) {
		for _, b := range msg.Blocks {
			if b.Text == legacyYoloNote {
				return config.ModeYolo, true
			}
			for m, note := range modeNotes {
				if b.Text == note {
					return m, true
				}
			}
		}
	}
	return config.ModeYolo, false
}

func (a *Agent) restoreMode() {
	if m, ok := lastModeNote(a.conv.messages); ok {
		a.conv.announced = m
	}
}

func (a *Agent) restoreModeAfter(hadNote bool) {
	m, ok := lastModeNote(a.conv.messages)
	switch {
	case ok:
		a.conv.announced = m
	case hadNote:
		a.conv.announced = modeUnknown
	default:
		a.conv.announced = config.ModeYolo
	}
}

func (a *Agent) lastMessage() llm.Message {
	if len(a.conv.messages) == 0 {
		return llm.Message{}
	}
	return a.conv.messages[len(a.conv.messages)-1]
}

func (a *Agent) delegationEnabled() bool {
	if a.conv.tool == nil || !a.conv.tool.Has("subagent") {
		return false
	}
	cfg := a.Config()
	return cfg.SubagentPolicy == "proactive" && len(cfg.SubagentChoices()) > 0
}

func userTurnWantsDelegation(blocks []llm.Block) bool {
	for _, b := range blocks {
		if b.Type == llm.BlockText && wantsDelegation(b.Text) {
			return true
		}
	}
	return false
}

func (a *Agent) changesBlock() (llm.Block, bool) {
	text, paths := a.env.FileChanges()
	if text == "" {
		return llm.Block{}, false
	}
	a.ui.Info("changed on disk, sent to the model: " + strings.Join(paths, ", "))
	return llm.Block{Type: llm.BlockText, Text: text}, true
}

func (a *Agent) modeBlock() (llm.Block, bool) {
	m := a.Mode()
	if m == a.conv.announced {
		return llm.Block{}, false
	}
	a.conv.announced = m
	return llm.Block{Type: llm.BlockText, Text: modeNotes[m]}, true
}

func (a *Agent) appendMsg(m llm.Message, u *llm.Usage) {
	a.conv.messages = append(a.conv.messages, m)
	l := a.snapshot()
	if l.session != nil {
		if err := l.session.Message(m, l.cfg.Model, u); err != nil {
			a.ui.Error("session: " + err.Error())
		}
	}
}

func (a *Agent) request(l live, msgs []llm.Message) llm.Request {
	sid := ""
	if l.session != nil {
		sid = l.session.ID
	}
	return llm.Request{
		Model:           l.cfg.Model,
		System:          l.system.Text,
		StaticSystem:    l.system.Static,
		SessionSystem:   l.system.Session,
		Messages:        msgs,
		Tools:           a.toolDefs(),
		MaxTokens:       l.cfg.MaxTokens,
		ReasoningEffort: l.cfg.ReasoningEffort,
		SessionID:       sid,
		CacheTTL:        l.cfg.CacheTTL,
	}
}

func (a *Agent) onDelta(d llm.Delta, showReasoning bool) bool {
	switch {
	case d.Text == "":
	case d.Kind == llm.DeltaText && !a.headless:
		a.ui.Text(d.Text)
		return true
	case d.Kind == llm.DeltaReasoning && showReasoning:
		a.ui.Reasoning(d.Text)
		return !a.headless
	}
	return false
}

func (a *Agent) Turn(ctx context.Context, blocks []llm.Block) (string, TurnStats, error) {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.env.NewTurn()
	var stats TurnStats
	t := &turnState{}
	t.compactAtStart(ctx, a)
	a.conv.delegated = false
	blocks, undo := a.addTurnNotes(blocks)
	a.appendMsg(llm.Message{Role: llm.RoleUser, Blocks: blocks}, nil)
	maxRounds := a.Config().MaxRounds
	for round := 0; ; round++ {
		if maxRounds > 0 && round >= maxRounds {
			return "", stats, fmt.Errorf("stopped after %d model requests (max_rounds)", maxRounds)
		}
		t.compactMidTurn(ctx, a)
		a.evictImages()
		msg, usage, err := a.stream(ctx, t.afterOverflow)
		t.afterOverflow = false
		a.ui.EndBlock()
		if err != nil {
			a.recordUsage(usage)
			if t.retryOverflow(ctx, a, err) {
				continue
			}
			if ctx.Err() != nil {
				a.appendMsg(llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: llm.Interrupted}}}, nil)
				return "", stats, context.Canceled
			}
			if round == 0 && rejected(err) {
				a.dropLast()
				a.dropInterrupted()
				undo()
			}
			return "", stats, err
		}
		stats.Requests++
		a.recordReply(msg, usage)
		calls := msg.ToolUses()
		if a.headless && len(calls) > 0 && strings.TrimSpace(msg.Text()) != "" {
			a.ui.Info(strings.TrimSpace(msg.Text()))
		}
		next, done, text, err := t.afterReply(ctx, a, msg, calls)
		if done {
			return text, stats, err
		}
		a.appendNext(next)
	}
}

// turnState carries the per-turn flags that the main loop and its helpers share.
type turnState struct {
	compactFailed   bool
	overflowRetried bool
	afterOverflow   bool
	nudged          bool
	subNudged       bool
	stopActive      bool
}

// compactAtStart compacts before the user blocks are added, when the context is
// already too large. A failure is reported once and does not stop the turn.
func (t *turnState) compactAtStart(ctx context.Context, a *Agent) {
	if !a.needsCompaction() {
		return
	}
	if err := a.compact(ctx, compactOpts{auto: true}); err != nil {
		t.compactFailed = true
		a.ui.Error("compaction failed: " + err.Error())
	}
}

// compactMidTurn compacts between rounds while tool results keep growing the
// context.
func (t *turnState) compactMidTurn(ctx context.Context, a *Agent) {
	if t.compactFailed || a.conv.tool == nil || !a.needsCompaction() {
		return
	}
	if err := a.compact(ctx, compactOpts{auto: true, midTurn: true}); err != nil {
		t.compactFailed = true
		a.ui.Error("compaction failed: " + err.Error())
	}
}

// retryOverflow compacts and reports whether the stream must be retried after a
// context-too-long error. It retries at most once per turn.
func (t *turnState) retryOverflow(ctx context.Context, a *Agent, err error) bool {
	if err == nil || t.overflowRetried || ctx.Err() != nil || !contextTooLong(err) || a.conv.tool == nil {
		return false
	}
	t.overflowRetried = true
	a.ui.Info("context too long for the model; compacting and retrying")
	cerr := a.compact(ctx, compactOpts{midTurn: true, overflow: true})
	if cerr == nil {
		t.afterOverflow = true
		return true
	}
	a.ui.Error("compaction failed: " + cerr.Error())
	return false
}

// afterReply decides how the turn continues once a reply arrived: run its tool
// calls, wait for background jobs, or apply the stop hook. done means Turn
// should return with text and err.
func (t *turnState) afterReply(ctx context.Context, a *Agent, msg llm.Message, calls []llm.Block) (next []llm.Block, done bool, text string, err error) {
	if len(calls) > 0 {
		if slices.ContainsFunc(calls, func(b llm.Block) bool { return b.Name == "subagent" }) || slices.ContainsFunc(msg.ToolUses(), func(b llm.Block) bool {
			return b.Name == tools.RunName && strings.Contains(string(b.Input), "subagent")
		}) {
			a.conv.delegated = true
		}
		next = a.execute(ctx, calls)
		if ctx.Err() != nil {
			a.appendMsg(llm.Message{Role: llm.RoleUser, Blocks: next}, nil)
			return nil, true, "", context.Canceled
		}
		if cb, ok := a.changesBlock(); ok {
			next = append(next, cb)
		}
		return next, false, "", nil
	}
	if nudge, ok := a.jobsNudge(&t.nudged); ok {
		return nudge, false, "", nil
	}
	if nudge, ok := a.subagentNudge(&t.subNudged); ok {
		return nudge, false, "", nil
	}
	if !a.awaitJobs(ctx) && !a.awaitSubagents(ctx) {
		if ctx.Err() != nil && a.headless {
			return nil, true, msg.Text(), nil
		}
		if ctx.Err() != nil {
			return nil, true, "", context.Canceled
		}
		next = a.stopHookBlocks(ctx, msg.Text(), &t.stopActive)
		if len(next) == 0 {
			return nil, true, msg.Text(), nil
		}
	}
	return next, false, "", nil
}

func (a *Agent) addTurnNotes(blocks []llm.Block) ([]llm.Block, func()) {
	n := len(blocks)
	blocks = append(blocks, a.conv.carry...)
	a.conv.carry = nil
	if a.delegationEnabled() && !a.conv.delegated && !hasDelegationHint(blocks) && !usedSubagent(a.lastMessage().Blocks) && !userTurnWantsDelegation(blocks[:n]) {
		blocks = append(blocks, llm.Block{Type: llm.BlockText, Text: delegationHint})
	}
	if cb, ok := a.changesBlock(); ok {
		blocks = append(blocks, cb)
	}
	blocks = append(blocks, a.jobBlocks()...)
	blocks = append(blocks, a.subagentBlocks()...)
	carry := slices.Clone(blocks[n:])
	announced := a.conv.announced
	if mb, ok := a.modeBlock(); ok {
		blocks = append(blocks, mb)
	}
	return blocks, func() { a.conv.carry, a.conv.announced = carry, announced }
}

func (a *Agent) recordUsage(u llm.Usage) {
	l := a.snapshot()
	if l.session == nil || (u.Input == 0 && u.Output == 0 && u.Cost == nil && u.Request == nil) {
		return
	}
	if err := l.session.Usage(l.cfg.Model, &u); err != nil {
		a.ui.Error("session: " + err.Error())
	}
}

func (a *Agent) recordReply(msg llm.Message, usage llm.Usage) {
	a.appendMsg(msg, &usage)
	if usage.Input > 0 {
		a.SetContextTokens(usage.Input + usage.Output)
		a.pauseIfOver(usage.Input)
		a.conv.thrashAt = 0
		return
	}
	a.SetContextTokens(a.estimateTokens())
}

func (a *Agent) stopHookBlocks(ctx context.Context, answer string, active *bool) []llm.Block {
	if a.conv.onStop == nil {
		return nil
	}
	cont, reason := a.conv.onStop(ctx, answer, *active)
	if !cont {
		return nil
	}
	*active = true
	if strings.TrimSpace(reason) == "" {
		reason = "A Stop hook asked you to continue working."
	}
	a.ui.Info("stop hook: " + tools.OneLine(reason, 120))
	return []llm.Block{{Type: llm.BlockText, Text: reason}}
}

func (a *Agent) appendNext(next []llm.Block) {
	next = append(next, a.jobBlocks()...)
	next = append(next, a.subagentBlocks()...)
	if q := a.DrainQueue(); len(q) > 0 {
		next = append(next, llm.Block{Type: llm.BlockText, Text: llm.QueuedLead})
		next = append(next, q...)
	}
	if mb, ok := a.modeBlock(); ok {
		next = append(next, mb)
	}
	a.appendMsg(llm.Message{Role: llm.RoleUser, Blocks: next}, nil)
	a.SetContextTokens(a.ContextTokens() + blockChars(next)/4)
}

func blockChars(blocks []llm.Block) int {
	n := 0
	for _, b := range blocks {
		n += len(b.Text)
		if b.Type == llm.BlockImage {
			n += 4 * llm.ImageTokens(b)
		}
		for _, img := range b.Images {
			n += 4 * llm.ImageTokens(img)
		}
	}
	return n
}

func rejected(err error) bool {
	var apiErr *llm.APIError
	return errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && !apiErr.Throttled() && apiErr.Status != http.StatusRequestTimeout
}

func (a *Agent) dropLast() {
	if len(a.conv.messages) == 0 {
		return
	}
	a.conv.messages = a.conv.messages[:len(a.conv.messages)-1]
	if s := a.Session(); s != nil {
		if err := s.Drop(); err != nil {
			a.ui.Error("session: " + err.Error())
		}
	}
}

func (a *Agent) dropInterrupted() {
	n := len(a.conv.messages)
	if n < 2 || a.conv.messages[n-1].Text() != llm.Interrupted || hasToolResults(a.conv.messages[n-2]) {
		return
	}
	a.dropLast()
	a.dropLast()
}

func hasToolResults(m llm.Message) bool {
	return slices.ContainsFunc(m.Blocks, func(b llm.Block) bool { return b.Type == llm.BlockToolResult })
}

func (a *Agent) EstimateTokens() int {
	a.busy.Lock()
	defer a.busy.Unlock()
	return a.estimateTokens()
}

func (a *Agent) estimateTokens() int {
	n := len(a.System())
	for _, d := range a.toolDefs() {
		n += len(d.Description) + len(d.Schema)
	}
	n /= 4
	for _, m := range a.conv.messages {
		n += msgTokens(m)
	}
	return n
}

const streamAttempts = 4

func streamBackoff(attempt int) time.Duration {
	return time.Duration(2<<attempt) * time.Second
}

func (a *Agent) stream(ctx context.Context, afterOverflow bool) (llm.Message, llm.Usage, error) {
	return a.withRetries(ctx, func(attempt int) (llm.Message, llm.Usage, error, bool) {
		shown := false
		l := a.snapshot()
		show := l.cfg.ShowReasoningOn()
		msg, usage, err := a.requestStream(ctx, l, a.request(l, a.conv.messages), requestTurn, attempt, afterOverflow, nil, func(d llm.Delta) {
			shown = a.onDelta(d, show) || shown
		})
		return msg, usage, err, shown
	})
}

func (a *Agent) withRetries(ctx context.Context, call func(int) (llm.Message, llm.Usage, error, bool)) (llm.Message, llm.Usage, error) {
	for attempt := 0; ; attempt++ {
		msg, usage, err, shown := call(attempt + 1)
		if err == nil || attempt == streamAttempts-1 || ctx.Err() != nil || !llm.Retryable(err) || contextTooLong(err) {
			return msg, usage, err
		}
		a.recordUsage(usage)
		note := ""
		if shown {
			a.ui.EndBlock()
			note = " (the output above is discarded)"
		}
		a.ui.Info("↻ retrying: " + tools.OneLine(err.Error(), 100) + note)
		if err := llm.Sleep(ctx, streamBackoff(attempt)); err != nil {
			return msg, llm.Usage{}, err
		}
	}
}
