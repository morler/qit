package jsvm

import "fmt"

type fnCtx struct {
	async    bool
	topLevel bool
	hasAwait bool
	inFunc   bool
}

type arrowStart struct {
	pos           int
	afterQuestion bool
}

type parser struct {
	lex      lexer
	tok      token
	prevEnd  int
	fn       *fnCtx
	notArrow map[arrowStart]bool
	parens   map[node]bool
	loops    int
	switches int
	depth    int

	typeErase bool
}

const maxNesting = 400

func (p *parser) enter() {
	p.depth++
	if p.depth > maxNesting {
		p.fail(p.tok.pos, "too deeply nested (limit %d levels)", maxNesting)
	}
}

func parseProgram(src string, typeErase bool) (fn *funcNode, err error) {
	p := &parser{lex: lexer{src: src}, notArrow: map[arrowStart]bool{}, parens: map[node]bool{}, typeErase: typeErase}
	defer func() {
		if r := recover(); r != nil {
			se, ok := r.(*syntaxErr)
			if !ok {
				panic(r)
			}
			err = se
		}
	}()
	p.fn = &fnCtx{async: true, topLevel: true}
	p.next()
	body := []node{}
	for p.tok.t != tEOF {
		body = p.appendStatement(body)
	}
	return &funcNode{nodePos: nodePos{0}, body: body, async: p.fn.hasAwait, hasAwait: p.fn.hasAwait, end: len(src)}, nil
}

func (e *syntaxErr) Error() string { return "SyntaxError: " + e.msg }

func (p *parser) next() {
	p.prevEnd = p.tok.end
	p.tok = p.lex.next()
}

func (p *parser) fail(pos int, f string, a ...any) {
	p.lex.err = nil
	p.lex.fail(pos, fmt.Sprintf(f, a...))
}

func (p *parser) unexpected() {
	t := p.tok
	switch t.t {
	case tEOF:
		p.fail(t.pos, "Unexpected end of input")
	case tStr:
		p.fail(t.pos, "Unexpected string")
	case tNum:
		p.fail(t.pos, "Unexpected number")
	case tTemplate:
		p.fail(t.pos, "Unexpected template string")
	case tIdent:
		p.fail(t.pos, "Unexpected identifier '%s'", t.s)
	}
	p.fail(t.pos, "Unexpected token '%s'", p.lex.src[t.pos:t.end])
}

func (p *parser) unsupported(pos int, what string) {
	p.fail(pos, "unsupported: %s", what)
}

func (p *parser) is(s string) bool {
	return p.tok.t == tPunct && p.tok.s == s
}

func (p *parser) isKw(s string) bool {
	return p.tok.t == tKeyword && p.tok.s == s
}

func (p *parser) isIdent(s string) bool {
	return p.tok.t == tIdent && p.tok.s == s && !p.tok.escaped
}

func (p *parser) eat(s string) bool {
	if p.is(s) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expect(s string) {
	if !p.is(s) {
		p.unexpected()
	}
	p.next()
}

func (p *parser) peek() token {
	save := p.lex.pos
	t := p.lex.next()
	p.lex.pos = save
	return t
}

func (p *parser) semicolon() {
	if p.eat(";") {
		return
	}
	if p.is("}") || p.tok.t == tEOF || p.tok.nl {
		return
	}
	p.unexpected()
}
