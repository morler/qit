package orchestration

import (
	"context"

	"github.com/luthersystems/elps/lisp"
	"github.com/luthersystems/elps/parser"
)

type Session struct {
	env *lisp.LEnv
}

func NewSession(maxSteps int64) (*Session, error) {
	env := lisp.NewEnv(nil)
	env.Runtime.Reader = parser.NewReader()
	if err := lisp.GoError(lisp.InitializeUserEnv(env, lisp.WithMaxSteps(maxSteps))); err != nil {
		return nil, err
	}
	return &Session{env: env}, nil
}

func (s *Session) Eval(ctx context.Context, src string) (*lisp.LVal, error) {
	v := s.env.LoadStringContext(ctx, "cell", src)
	if err := lisp.GoError(v); err != nil {
		return nil, err
	}
	return v, nil
}
