package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

const maxSessionSubagents = 20

type subagentState string

const (
	subagentQueued   subagentState = "queued"
	subagentRunning  subagentState = "running"
	subagentDone     subagentState = "completed"
	subagentNoReport subagentState = "no_report"
	subagentCanceled subagentState = "canceled"
	subagentFailed   subagentState = "failed"
)

type subagentTaskInfo struct {
	id      int
	callID  string
	profile string
	child   string

	report   subagentReport
	status   subagentState
	running  bool
	settled  bool
	canceled bool
	cancel   context.CancelFunc
	gone     chan struct{}
}

type profileSlots struct {
	ch chan struct{}
}

type Subagents struct {
	mu       sync.Mutex
	used     int
	seq      int
	stopping bool
	live     map[int]*subagentTaskInfo
	slots    map[string]*profileSlots
}

func NewSubagents() *Subagents {
	return &Subagents{live: map[int]*subagentTaskInfo{}, slots: map[string]*profileSlots{}}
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

func (s *Subagents) newTask(parent context.Context, callID, profile string) (context.Context, *subagentTaskInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || parent.Err() != nil {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	s.seq++
	info := &subagentTaskInfo{
		id:      s.seq,
		callID:  callID,
		profile: profile,
		status:  subagentQueued,
		cancel:  cancel,
		gone:    make(chan struct{}),
	}
	s.live[info.id] = info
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
		report = s.finish(info, report)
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
	s.mu.Unlock()
	answer, err := run(ctx, task, progress, func(childID string) { s.bindChild(info, childID) })
	if ctx.Err() != nil {
		return canceledReport()
	}
	return reportFor(answer, err)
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

func (s *Subagents) finish(info *subagentTaskInfo, report subagentReport) subagentReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !info.settled {
		if info.canceled {
			report = canceledReport()
		}
		info.settled = true
		info.status = subagentState(report.Status)
		info.report = report
		info.cancel()
		close(info.gone)
	}
	return info.report
}

func (s *Subagents) Reset(used int) {
	s.KillAll()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = min(used, maxSessionSubagents)
	s.live = map[int]*subagentTaskInfo{}
	s.slots = map[string]*profileSlots{}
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
	return info.info(), true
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
		out = append(out, s.live[id].info())
	}
	return out
}

func (i *subagentTaskInfo) info() SubagentTaskInfo {
	return SubagentTaskInfo{ID: i.id, CallID: i.callID, Profile: i.profile, ChildID: i.child, Status: string(i.status), Running: i.running, Report: i.report.Report, Error: i.report.Error}
}

type SubagentTaskInfo struct {
	ID      int    `json:"id"`
	CallID  string `json:"-"`
	Profile string `json:"-"`
	ChildID string `json:"child_session_id,omitempty"`
	Status  string `json:"status"`
	Running bool   `json:"-"`
	Report  string `json:"report,omitempty"`
	Error   string `json:"error,omitempty"`
}
