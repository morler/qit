package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/luthersystems/elps/elpsutil"
	"github.com/luthersystems/elps/lisp"
)

func newSession(t *testing.T, maxSteps int64) *Session {
	t.Helper()
	s, err := NewSession(maxSteps)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func eval(t *testing.T, s *Session, src string) *lisp.LVal {
	t.Helper()
	v, err := s.Eval(context.Background(), src)
	if err != nil {
		t.Fatalf("Eval(%q): %v", src, err)
	}
	return v
}

func evalErr(t *testing.T, s *Session, ctx context.Context, src string) *lisp.ErrorVal {
	t.Helper()
	_, err := s.Eval(ctx, src)
	if err == nil {
		t.Fatalf("Eval(%q): expected an error", src)
	}
	var ev *lisp.ErrorVal
	if !errors.As(err, &ev) {
		t.Fatalf("Eval(%q): error %v is not a lisp condition", src, err)
	}
	return ev
}

func mustInt(t *testing.T, v *lisp.LVal, want int) {
	t.Helper()
	if v.Type != lisp.LInt || v.Int != want {
		t.Fatalf("want %d, got %v", want, v)
	}
}

func TestPersistentGlobalsAcrossCells(t *testing.T) {
	t.Parallel()
	s := newSession(t, 100000)
	eval(t, s, "(set 'counter 1)")
	eval(t, s, "(set! counter (+ counter 41))")
	mustInt(t, eval(t, s, "counter"), 42)
}

func TestClosureCapturesAcrossCells(t *testing.T) {
	t.Parallel()
	s := newSession(t, 100000)
	eval(t, s, "(set 'adder (let ((offset 10)) (lambda (x) (+ x offset))))")
	eval(t, s, "(set 'offset 20)")
	mustInt(t, eval(t, s, "(adder 5)"), 15)
}

func TestSameNameRedeclarationKeepsSessionState(t *testing.T) {
	t.Parallel()
	s := newSession(t, 100000)
	eval(t, s, "(set 'counter 1)")
	eval(t, s, "(set 'counter 7)")
	mustInt(t, eval(t, s, "counter"), 7)
}

func TestNewSessionIsIsolated(t *testing.T) {
	t.Parallel()
	a := newSession(t, 100000)
	b := newSession(t, 100000)
	eval(t, a, "(set 'shared 'from-a)")
	eval(t, b, "(set 'shared 'from-b)")
	if v := eval(t, a, "shared"); v.Type != lisp.LSymbol || v.Str != "from-a" {
		t.Fatalf("session a sees %v, want from-a", v)
	}
	if v := eval(t, b, "shared"); v.Type != lisp.LSymbol || v.Str != "from-b" {
		t.Fatalf("session b sees %v, want from-b", v)
	}
}

func TestWritesBeforeErrorAreKept(t *testing.T) {
	t.Parallel()
	s := newSession(t, 100000)
	evalErr(t, s, context.Background(), "(set 'kept 1) (error 'boom)")
	mustInt(t, eval(t, s, "kept"), 1)
}

func TestStepLimitExhaustionThenNewCell(t *testing.T) {
	t.Parallel()
	s := newSession(t, 50)
	ev := evalErr(t, s, context.Background(), "(dotimes (i 2000000000))")
	if ev.Condition() != lisp.CondStepLimitExceeded {
		t.Fatalf("condition %q, want %q", ev.Condition(), lisp.CondStepLimitExceeded)
	}
	mustInt(t, eval(t, s, "(+ 1 2)"), 3)
}

func TestCancellationThenNewCell(t *testing.T) {
	t.Parallel()
	s := newSession(t, 100000)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	s.env.AddBuiltins(true, elpsutil.Function("wait", lisp.Formals(), func(env *lisp.LEnv, _ *lisp.LVal) *lisp.LVal {
		close(entered)
		<-release
		if err := env.ChargeSteps(1); err != nil {
			return lisp.Error(err)
		}
		return lisp.Nil()
	}))
	done := make(chan error, 1)
	go func() {
		_, err := s.Eval(ctx, "(wait)")
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("cell exited before reaching synchronization point: %v", err)
	}
	cancel()
	close(release)
	var ev *lisp.ErrorVal
	if err := <-done; !errors.As(err, &ev) || ev.Condition() != lisp.CondContextCancelled {
		t.Fatalf("expected %s, got %v", lisp.CondContextCancelled, err)
	}
	mustInt(t, eval(t, s, "(+ 3 4)"), 7)
}
