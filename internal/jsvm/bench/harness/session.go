package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

type result struct {
	id, ok, val string
}

type Answer struct {
	OK    bool
	Val   string
	Delay int
}

type Resolver func(name, args string) Answer

type queued struct {
	id   string
	seq  int
	due  int
	resp Answer
}

type Session struct {
	vm      VM
	out     strings.Builder
	done    bool
	doneOK  bool
	doneVal string
	pending int
	calls   int
	names   []string
	results chan result
	tools   func(name string, args []json.RawMessage) (any, error)
	Mode    string
	epoch   int
	Off     int
	Det     Resolver
	queue   []queued
	seq     int
	clock   int
	lastOut string
	lastVal string
}

func NewSession(vm VM) (*Session, error) {
	s := &Session{vm: vm, results: make(chan result, 1024), tools: fakeTools, Mode: "iife"}
	err := vm.Register("__host", func(op, a, b, c string) {
		switch op {
		case "out":
			s.out.WriteString(a + "\n")
		case "done":
			s.done, s.doneOK, s.doneVal = true, a == "1", b
		case "call":
			s.pending++
			s.calls++
			s.names = append(s.names, b)
			if s.Det != nil {
				s.enqueue(a, b, c)
				return
			}
			ep := s.epoch
			go func() {
				var args []json.RawMessage
				_ = json.Unmarshal([]byte(c), &args)
				v, err := s.tools(b, args)
				if err != nil {
					s.results <- result{fmt.Sprint(ep, ":", a), "0", err.Error()}
					return
				}
				j, _ := json.Marshal(v)
				s.results <- result{fmt.Sprint(ep, ":", a), "1", string(j)}
			}()
		}
	})
	if err != nil {
		return nil, err
	}
	if err := vm.Eval(prelude, false); err != nil {
		return nil, fmt.Errorf("prelude: %w", err)
	}
	return s, nil
}

func (s *Session) VM() VM                      { return s.vm }
func (s *Session) Calls() int                  { return s.calls }
func (s *Session) Names() []string             { return s.names }
func (s *Session) ResetNames()                 { s.names = nil }
func (s *Session) LastParts() (string, string) { return s.lastOut, s.lastVal }

func (s *Session) enqueue(id, name, args string) {
	resp := s.Det(name, args)
	s.seq++
	s.queue = append(s.queue, queued{id: id, seq: s.seq, due: s.clock + resp.Delay, resp: resp})
}

func (s *Session) nextQueued() queued {
	sort.SliceStable(s.queue, func(i, j int) bool {
		if s.queue[i].due != s.queue[j].due {
			return s.queue[i].due < s.queue[j].due
		}
		return s.queue[i].seq < s.queue[j].seq
	})
	q := s.queue[0]
	s.queue = s.queue[1:]
	if q.due > s.clock {
		s.clock = q.due
	}
	return q
}

var errTimeout = errors.New("timed out")

func (s *Session) Run(ctx context.Context, code string) (string, error) {
	if s.Mode == "repl" {
		src, async, fallback := s.vm.Prepare(code)
		s.Off = 1
		if async {
			s.Off = 0
		}
		out, err := s.exec(ctx, code, src, async)
		if err != nil && fallback != "" && strings.Contains(err.Error(), "return not in a function") {
			s.Off = 1
			return s.exec(ctx, code, fallback, false)
		}
		return out, err
	}
	s.Off = 0
	src, async := Wrap(code, s.Mode)
	return s.exec(ctx, code, src, async)
}

func (s *Session) exec(ctx context.Context, code, src string, async bool) (string, error) {
	s.out.Reset()
	s.done, s.pending = false, 0
	s.doneVal, s.lastOut, s.lastVal = "", "", ""
	s.queue = nil
	s.epoch++
	watch := newInterruptWatch(ctx, s.vm)
	defer func() {
		watch.finish()
		s.vm.Reset()
		s.lastOut = s.out.String()
	}()
	if s.Mode == "native" && !s.vm.NativeAsync() {
		if strings.Contains(code, "await") {
			return "", errors.New("top-level await is not supported in a script")
		}
		async = false
	}
	if err := s.vm.Eval(src, async); err != nil {
		if watch.interrupted() {
			return s.out.String(), errTimeout
		}
		return s.out.String(), err
	}
	if s.Mode == "native" && !async {
		return s.out.String(), nil
	}
	if err := s.settle(ctx, watch); err != nil {
		return s.out.String(), err
	}
	text := s.out.String() + s.doneVal
	if !s.doneOK {
		return s.out.String(), errors.New(s.doneVal)
	}
	s.lastVal = s.doneVal
	return text, nil
}

// interruptWatch resets the VM once if the context is cancelled before exec
// finishes. finish stops the watcher and reports the outcome.
type interruptWatch struct {
	stop     chan struct{}
	mu       sync.Mutex
	wasCut   bool
	finished bool
}

func newInterruptWatch(ctx context.Context, vm VM) *interruptWatch {
	w := &interruptWatch{stop: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
			w.mu.Lock()
			if !w.finished {
				w.wasCut = true
				vm.Interrupt()
			}
			w.mu.Unlock()
		case <-w.stop:
		}
	}()
	return w
}

func (w *interruptWatch) finish() {
	w.mu.Lock()
	w.finished = true
	w.mu.Unlock()
	close(w.stop)
}

func (w *interruptWatch) interrupted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wasCut
}

// settle drains the VM and delivers tool results until the script finishes.
func (s *Session) settle(ctx context.Context, watch *interruptWatch) error {
	for {
		if err := s.vm.Drain(); err != nil && !s.done {
			if watch.interrupted() {
				return errTimeout
			}
			return err
		}
		if s.done {
			return nil
		}
		if s.pending == 0 {
			return errors.New("the script is waiting on a promise that can never settle")
		}
		if s.Det != nil {
			if err := s.settleDeterministic(watch); err != nil {
				return err
			}
			continue
		}
		select {
		case r := <-s.results:
			if err := s.settleResult(r, watch); err != nil {
				return err
			}
		case <-ctx.Done():
			s.vm.Reset()
			_ = s.vm.Call("__abort", "cancelled")
			_ = s.vm.Drain()
			return errTimeout
		}
	}
}

// settleDeterministic answers the next queued tool call from the virtual tools.
func (s *Session) settleDeterministic(watch *interruptWatch) error {
	if watch.interrupted() {
		return errTimeout
	}
	q := s.nextQueued()
	s.pending--
	ok := "0"
	if q.resp.OK {
		ok = "1"
	}
	if err := s.vm.Call("__settle", q.id, ok, q.resp.Val); err != nil {
		if watch.interrupted() {
			return errTimeout
		}
		return err
	}
	return nil
}

// settleResult settles one result that arrived on the shared results channel,
// ignoring answers left over from an earlier exec.
func (s *Session) settleResult(r result, watch *interruptWatch) error {
	ep, id, _ := strings.Cut(r.id, ":")
	if ep != fmt.Sprint(s.epoch) {
		return nil
	}
	s.pending--
	if err := s.vm.Call("__settle", id, r.ok, r.val); err != nil {
		if watch.interrupted() {
			return errTimeout
		}
		return err
	}
	return nil
}
