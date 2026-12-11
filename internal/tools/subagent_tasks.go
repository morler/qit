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
	mu    sync.Mutex
	used  int32
	seq   int
	live  map[int]*subagentTaskInfo
	slots map[string]*profileSlots
}

func NewSubagents() *Subagents {
	return &Subagents{live: map[int]*subagentTaskInfo{}, slots: map[string]*profileSlots{}}
}

const subagentInfoKey ctxKey = 2

func (s *Subagents) reserve(callID string) (*subagentTaskInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used >= maxSessionSubagents {
		return nil, fmt.Errorf("subagent session quota exhausted (limit %d)", maxSessionSubagents)
	}
	s.used++
	s.seq++
	info := &subagentTaskInfo{
		id:     s.seq,
		callID: callID,
		status: subagentQueued,
		gone:   make(chan struct{}),
	}
	s.live[info.id] = info
	return info, nil
}

func subagentInfo(ctx context.Context) *subagentTaskInfo {
	info, _ := ctx.Value(subagentInfoKey).(*subagentTaskInfo)
	return info
}

func (s *Subagents) bindChild(callID, childID string) {
	if childID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, info := range s.live {
		if info.callID == callID && info.child == "" {
			info.child = childID
			return
		}
	}
}

func (s *Subagents) slotsFor(profile string, concurrency int) *profileSlots {
	s.mu.Lock()
	defer s.mu.Unlock()
	if concurrency <= 0 || concurrency >= cellParallel {
		return &profileSlots{}
	}
	if p, ok := s.slots[profile]; ok && p.ch != nil && cap(p.ch) == concurrency {
		return p
	}
	p := &profileSlots{ch: make(chan struct{}, concurrency)}
	s.slots[profile] = p
	return p
}

func (s *Subagents) run(ctx context.Context, env *Env, info *subagentTaskInfo, task SubagentTask, profile string, concurrency int, progress func(string)) Result {
	s.mu.Lock()
	if info.canceled || info.settled {
		s.mu.Unlock()
		return s.finish(info, canceledReport())
	}
	if _, ok := s.live[info.id]; !ok {
		s.mu.Unlock()
		return s.finish(info, canceledReport())
	}
	info.profile = profile
	s.mu.Unlock()
	p := s.slotsFor(profile, concurrency)
	if p.ch != nil {
		select {
		case <-ctx.Done():
			return s.finish(info, canceledReport())
		case p.ch <- struct{}{}:
		default:
			progress("queued: waiting for a profile slot")
			select {
			case <-ctx.Done():
				return s.finish(info, canceledReport())
			case p.ch <- struct{}{}:
			}
		}
		defer func() { <-p.ch }()
	}
	cctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if info.canceled || ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		return s.finish(info, canceledReport())
	}
	info.running, info.status, info.cancel = true, subagentRunning, cancel
	s.mu.Unlock()
	defer cancel()
	answer, err := env.Subagent(cctx, task, progress, func(childID string) { s.bindChild(info.callID, childID) })
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return s.finish(info, reportFor(answer, err))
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

func (s *Subagents) finish(info *subagentTaskInfo, report subagentReport) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !info.settled {
		info.settled = true
		info.status = subagentState(report.Status)
		close(info.gone)
	}
	return structuredResult(report, info.callID)
}

func (s *Subagents) Reset(used int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = int32(min(used, maxSessionSubagents))
	s.live = map[int]*subagentTaskInfo{}
	s.slots = map[string]*profileSlots{}
}

func (s *Subagents) KillAll() {
	s.mu.Lock()
	var targets []*subagentTaskInfo
	for _, info := range s.live {
		if !info.settled {
			info.canceled = true
			if info.cancel != nil {
				info.cancel()
			}
			targets = append(targets, info)
		}
	}
	s.mu.Unlock()
	for _, info := range targets {
		<-info.gone
	}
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
	return SubagentTaskInfo{ID: i.id, CallID: i.callID, Profile: i.profile, ChildID: i.child, Status: string(i.status), Running: i.running}
}

type SubagentTaskInfo struct {
	ID      int
	CallID  string
	Profile string
	ChildID string
	Status  string
	Running bool
}
