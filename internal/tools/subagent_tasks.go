package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxSessionSubagents = 20
	maxSubagentWait     = 86400
)

type subagentState string

const (
	subagentQueued   subagentState = "queued"
	subagentRunning  subagentState = "running"
	subagentDone     subagentState = "completed"
	subagentNoReport subagentState = "no_report"
	subagentCanceled subagentState = "canceled"
	subagentFailed   subagentState = "failed"
	subagentTimedOut subagentState = "timed_out"
)

var errSubagentHardLimit = errors.New("subagent lifecycle hard limit exceeded")

type subagentTaskInfo struct {
	id         int
	callID     string
	profile    string
	child      string
	background bool

	report       subagentReport
	status       subagentState
	running      bool
	settled      bool
	canceled     bool
	cancel       context.CancelFunc
	gone         chan struct{}
	lastActivity time.Time
	progress     string
}

type profileSlots struct {
	ch chan struct{}
}

type subagentNotice struct {
	ID     int
	Status string
	Text   string
	Quiet  bool
}

type Subagents struct {
	mu                sync.Mutex
	used              int
	seq               int
	stopping          bool
	live              map[int]*subagentTaskInfo
	slots             map[string]*profileSlots
	notices           []subagentNotice
	changed           chan struct{}
	backgroundChanged chan struct{}
	now               func() time.Time
	stallAfter        time.Duration
	hardLimit         time.Duration
}

const subagentProgressLen = 160

func NewSubagents() *Subagents {
	return &Subagents{live: map[int]*subagentTaskInfo{}, slots: map[string]*profileSlots{}, changed: make(chan struct{}, 1), backgroundChanged: make(chan struct{}, 1), now: time.Now}
}

func (s *Subagents) SetStallAfter(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stallAfter = d
}

func (s *Subagents) SetHardLimit(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hardLimit = d
}

func (s *Subagents) reserve() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return errors.New("subagent tasks are shutting down")
	}
	if s.used >= maxSessionSubagents {
		return fmt.Errorf("subagent session quota exhausted (limit %d)", maxSessionSubagents)
	}
	s.used++
	return nil
}

func (s *Subagents) newTask(parent context.Context, callID, profile string, background bool) (context.Context, *subagentTaskInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || parent.Err() != nil {
		return nil, nil
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if s.hardLimit > 0 {
		ctx, cancel = context.WithTimeoutCause(parent, s.hardLimit, errSubagentHardLimit)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	s.seq++
	info := &subagentTaskInfo{
		id:         s.seq,
		callID:     callID,
		profile:    profile,
		background: background,
		status:     subagentQueued,
		cancel:     cancel,
		gone:       make(chan struct{}),
	}
	s.live[info.id] = info
	s.signalBackground(info)
	return ctx, info
}

func (s *Subagents) bindChild(info *subagentTaskInfo, childID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live[info.id] == info && !info.settled && info.child == "" {
		info.child = childID
	}
}

func (s *Subagents) slotsFor(profile string, concurrency int) *profileSlots {
	s.mu.Lock()
	defer s.mu.Unlock()
	if concurrency <= 0 || concurrency >= maxSessionSubagents {
		return &profileSlots{}
	}
	if p, ok := s.slots[profile]; ok && p.ch != nil && cap(p.ch) == concurrency {
		return p
	}
	p := &profileSlots{ch: make(chan struct{}, concurrency)}
	s.slots[profile] = p
	return p
}

func (s *Subagents) run(ctx context.Context, run SubagentFunc, info *subagentTaskInfo, task SubagentTask, concurrency int, progress func(string)) (report subagentReport) {
	defer func() {
		if recover() != nil {
			report = reportFor("", errors.New("subagent panicked"))
		}
		report = s.finish(ctx, info, report)
	}()
	p := s.slotsFor(info.profile, concurrency)
	if p.ch != nil {
		select {
		case <-ctx.Done():
			return canceledReport()
		case p.ch <- struct{}{}:
		default:
			if progress != nil {
				progress("queued: waiting for a profile slot")
			}
			select {
			case <-ctx.Done():
				return canceledReport()
			case p.ch <- struct{}{}:
			}
		}
		defer func() { <-p.ch }()
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return canceledReport()
	}
	info.running, info.status = true, subagentRunning
	s.signalBackground(info)
	s.mu.Unlock()
	answer, err := run(ctx, task, s.track(info, progress), func(childID string) { s.bindChild(info, childID) })
	return reportFor(answer, err)
}

func (s *Subagents) waitFor(ctx context.Context, taskCtx context.Context, run SubagentFunc, info *subagentTaskInfo, task SubagentTask, concurrency int, progress func(string), limit time.Duration) (subagentReport, SubagentTaskInfo, bool) {
	gate := &progressGate{}
	done := make(chan subagentReport, 1)
	go func() {
		done <- s.run(taskCtx, run, info, task, concurrency, func(text string) { gate.send(progress, text) })
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case report := <-done:
		return report, SubagentTaskInfo{}, false
	case <-ctx.Done():
		gate.close()
		s.stop(info)
		return <-done, SubagentTaskInfo{}, false
	case <-timer.C:
		gate.close()
		if pending, ok := s.detach(info); ok {
			return subagentReport{}, pending, true
		}
		return <-done, SubagentTaskInfo{}, false
	}
}

func (s *Subagents) track(info *subagentTaskInfo, progress func(string)) func(string) {
	return func(text string) {
		s.mu.Lock()
		if s.live[info.id] == info && !info.settled && info.running {
			info.lastActivity = s.now()
			line := OneLine(text, subagentProgressLen)
			if info.progress != line {
				info.progress = line
				s.signalBackground(info)
			}
		}
		s.mu.Unlock()
		if progress != nil {
			progress(text)
		}
	}
}

func (s *Subagents) stop(info *subagentTaskInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !info.settled {
		info.stop()
	}
}

func (s *Subagents) detach(info *subagentTaskInfo) (SubagentTaskInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info.settled || info.canceled || s.live[info.id] != info {
		return SubagentTaskInfo{}, false
	}
	info.background = true
	s.signalBackground(info)
	return s.info(info), true
}

type progressGate struct {
	mu     sync.Mutex
	closed bool
}

func (g *progressGate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

func (g *progressGate) send(progress func(string), text string) {
	if progress == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		progress(text)
	}
}

func canceledReport() subagentReport {
	return subagentReport{Status: "canceled", Error: "subagent canceled"}
}

func reportFor(answer string, err error) subagentReport {
	switch {
	case errors.Is(err, ErrSubagentNoReport) || err == nil && strings.TrimSpace(answer) == "":
		return subagentReport{Status: "no_report"}
	case err == nil:
		return subagentReport{Status: "completed", Report: answer}
	case errors.Is(err, context.Canceled):
		return subagentReport{Status: "canceled", Error: "subagent canceled"}
	default:
		return subagentReport{Status: "failed", Error: "subagent execution failed; check the child session for details"}
	}
}

func (s *Subagents) finish(ctx context.Context, info *subagentTaskInfo, report subagentReport) subagentReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info.settled {
		return info.report
	}
	switch context.Cause(ctx) {
	case nil:
	case errSubagentHardLimit:
		report = subagentReport{Status: string(subagentTimedOut), Error: errSubagentHardLimit.Error()}
	default:
		report = canceledReport()
	}
	info.settled = true
	info.status = subagentState(report.Status)
	info.report = report
	info.cancel()
	close(info.gone)
	s.signalBackground(info)
	if info.background && (!info.canceled || info.status == subagentTimedOut) {
		s.notices = append(s.notices, subagentNotice{ID: info.id, Status: string(info.status), Text: subagentNoticeText(info.id, info.status)})
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
	return info.report
}

func subagentNoticeText(id int, status subagentState) string {
	follow := "subagent_status(" + strconv.Itoa(id) + ") shows its terminal state"
	if status == subagentDone {
		follow = "read its final report with subagent_status(" + strconv.Itoa(id) + ")"
	}
	return fmt.Sprintf("<background-subagent id=\"%d\" status=%q>Background subagent task %d finished; %s. This notice carries no logs, tool output or partial answer.</background-subagent>", id, status, id, follow)
}

func (s *Subagents) Changed() <-chan struct{} { return s.changed }

func (s *Subagents) BackgroundChanged() <-chan struct{} { return s.backgroundChanged }

func (s *Subagents) signalBackground(info *subagentTaskInfo) {
	if info.background {
		select {
		case s.backgroundChanged <- struct{}{}:
		default:
		}
	}
}

func (s *Subagents) BackgroundProgress() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for id, info := range s.live {
		if info.background && !info.settled {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var rows []string
	for _, id := range ids {
		info := s.live[id]
		text := info.progress
		if text == "" {
			text = string(info.status)
		}
		rows = append(rows, fmt.Sprintf("subagent #%d · %s", id, text))
	}
	return rows
}

func (s *Subagents) HasNotices() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.notices) > 0
}

func (s *Subagents) Exited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.notices {
		if !n.Quiet {
			return true
		}
	}
	return false
}

func (s *Subagents) Hold() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.notices {
		s.notices[i].Quiet = true
	}
}

func (s *Subagents) TakeNotices() []subagentNotice {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.notices
	s.notices = nil
	return n
}

func (s *Subagents) Waiting() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]int, 0, len(s.live))
	for id, info := range s.live {
		if info.background && !info.settled {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *Subagents) Reset(used int) {
	s.KillAll()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = min(used, maxSessionSubagents)
	s.live = map[int]*subagentTaskInfo{}
	s.slots = map[string]*profileSlots{}
	s.notices = nil
	s.stopping = false
}

func (s *Subagents) KillAll() {
	s.mu.Lock()
	s.stopping = true
	var targets []*subagentTaskInfo
	for _, info := range s.live {
		if !info.settled {
			info.stop()
			targets = append(targets, info)
		}
	}
	s.mu.Unlock()
	for _, info := range targets {
		<-info.gone
	}
	s.TakeNotices()
}

func (i *subagentTaskInfo) stop() {
	i.canceled = true
	i.cancel()
}

func (s *Subagents) Cancel(ctx context.Context, id int) (SubagentTaskInfo, error) {
	s.mu.Lock()
	info := s.live[id]
	if info == nil {
		s.mu.Unlock()
		return SubagentTaskInfo{}, fmt.Errorf("unknown subagent task %d", id)
	}
	if !info.settled {
		info.stop()
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return SubagentTaskInfo{}, ctx.Err()
	case <-info.gone:
		return s.lookup(id)
	}
}

func (s *Subagents) lookup(id int) (SubagentTaskInfo, error) {
	info, ok := s.Task(id)
	if !ok {
		return SubagentTaskInfo{}, fmt.Errorf("unknown subagent task %d", id)
	}
	return info, nil
}

func (s *Subagents) Task(id int) (SubagentTaskInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, ok := s.live[id]
	if !ok {
		return SubagentTaskInfo{}, false
	}
	return s.info(info), true
}

func (s *Subagents) Tasks() []SubagentTaskInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]int, 0, len(s.live))
	for id := range s.live {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]SubagentTaskInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.info(s.live[id]))
	}
	return out
}

func (s *Subagents) info(i *subagentTaskInfo) SubagentTaskInfo {
	out := SubagentTaskInfo{ID: i.id, CallID: i.callID, Profile: i.profile, ChildID: i.child, Status: string(i.status), Running: i.running, Report: i.report.Report, Error: i.report.Error}
	if !i.lastActivity.IsZero() {
		out.LastActivity = i.lastActivity.UTC().Format(time.RFC3339)
		out.Progress = i.progress
	}
	if i.running && !i.settled && s.stallAfter > 0 && !i.lastActivity.IsZero() && s.now().Sub(i.lastActivity) >= s.stallAfter {
		out.Stalled = true
	}
	return out
}

type SubagentTaskInfo struct {
	ID           int    `json:"id"`
	CallID       string `json:"-"`
	Profile      string `json:"-"`
	ChildID      string `json:"child_session_id,omitempty"`
	Status       string `json:"status"`
	Running      bool   `json:"-"`
	Stalled      bool   `json:"stalled,omitempty"`
	LastActivity string `json:"last_activity,omitempty"`
	Progress     string `json:"progress,omitempty"`
	Report       string `json:"report,omitempty"`
	Error        string `json:"error,omitempty"`
}
