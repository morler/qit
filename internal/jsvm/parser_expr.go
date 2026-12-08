package jsvm

func (p *parser) parseExpression(noIn bool) node {
	e := p.parseAssign(noIn)
	if p.is(",") {
		s := &seqNode{nodePos{e.at()}, []node{e}}
		for p.eat(",") {
			s.list = append(s.list, p.parseAssign(noIn))
		}
		return s
	}
	return e
}

func isAssignOp(s string) bool {
	switch s {
	case "=", "+=", "-=", "*=", "/=", "%=", "**=", "<<=", ">>=", ">>>=", "&=", "|=", "^=", "&&=", "||=", "??=":
		return true
	}
	return false
}

func (p *parser) parseAssign(noIn bool) node {
	return p.parseAssignment(noIn, false)
}

func (p *parser) parseAssignment(noIn, afterQuestion bool) node {
	p.enter()
	n := p.parseAssignInner(noIn, afterQuestion)
	p.depth--
	return n
}

func (p *parser) parseAssignInner(noIn, afterQuestion bool) node {
	if a := p.tryArrow(afterQuestion); a != nil {
		return a
	}
	if p.isKw("yield") {
		p.unsupported(p.tok.pos, "generators")
	}
	start := p.tok.pos
	left := p.parseConditional(noIn)
	if p.tok.t == tPunct && isAssignOp(p.tok.s) {
		op := p.tok.s
		opPos := p.tok.pos
		if op == "=" {
			left = p.toPattern(left)
		} else if !isSimpleTarget(left) {
			p.fail(start, "Invalid left-hand side in assignment")
		}
		p.next()
		value := p.parseAssign(noIn)
		return &assignNode{nodePos{opPos}, op, left, value}
	}
	return left
}

func isSimpleTarget(n node) bool {
	switch t := n.(type) {
	case *identNode:
		return true
	case *memberNode:
		return !t.optional
	}
	return false
}

func (p *parser) toPattern(n node) node {
	switch t := n.(type) {
	case *identNode:
		p.checkBindingName(token{s: t.name, pos: t.pos})
		return t
	case *memberNode:
		if t.optional {
			p.fail(t.pos, "Invalid left-hand side in assignment")
		}
		return t
	case *arrayNode:
		ap := &arrayPattern{nodePos: t.nodePos}
		for i, e := range t.elems {
			if e == nil {
				ap.elems = append(ap.elems, nil)
				continue
			}
			if s, ok := e.(*spreadNode); ok {
				if i != len(t.elems)-1 {
					p.fail(s.pos, "Rest element must be last element")
				}
				ap.elems = append(ap.elems, &restNode{s.nodePos, p.toPattern(s.arg)})
				continue
			}
			ap.elems = append(ap.elems, p.toPattern(e))
		}
		return ap
	case *objectNode:
		op := &objectPattern{nodePos: t.nodePos}
		for i, pr := range t.props {
			if pr.spread {
				if i != len(t.props)-1 {
					p.fail(pr.pos, "Rest element must be last element")
				}
				op.rest = p.toPattern(pr.value)
				continue
			}
			if pr.method {
				p.fail(pr.pos, "Invalid destructuring assignment target")
			}
			np := &propNode{nodePos: pr.nodePos, key: pr.key, computed: pr.computed, shorthand: pr.shorthand}
			np.value = p.toPattern(pr.value)
			op.props = append(op.props, np)
		}
		return op
	case *assignNode:
		if t.op == "=" {
			return &defaultNode{t.nodePos, p.toPattern(t.target), t.value}
		}
	case *defaultNode:
		return &defaultNode{t.nodePos, p.toPattern(t.target), t.value}
	case *arrayPattern, *objectPattern:
		return t
	}
	p.fail(n.at(), "Invalid destructuring assignment target")
	return nil
}

func (p *parser) tryArrow(afterQuestion bool) node {
	t := p.tok
	async := false
	if p.isIdent("async") {
		nt := p.peek()
		async = !nt.nl && (nt.t == tIdent || nt.t == tPunct && (nt.s == "(" || p.typeErase && nt.s == "<"))
	}
	if t.t == tIdent && !async {
		nt := p.peek()
		if nt.t != tPunct || nt.s != "=>" || nt.nl {
			return nil
		}
		p.checkBindingName(t)
		p.next()
		p.next()
		f := &funcNode{nodePos: nodePos{t.pos}, arrow: true, params: []node{&identNode{nodePos: nodePos{t.pos}, name: t.s}}}
		p.parseArrowBody(f)
		return f
	}
	if !async && !p.is("(") && !(p.typeErase && p.is("<")) {
		return nil
	}
	key := arrowStart{pos: t.pos, afterQuestion: p.typeErase && afterQuestion}
	if p.notArrow[key] {
		return nil
	}
	f := &funcNode{nodePos: nodePos{t.pos}, arrow: true, async: async}
	parsedBody := false
	if !p.trySyntax(func() bool {
		annotated := p.parseArrowParams(f)
		if !p.is("=>") || p.tok.nl {
			return false
		}
		p.next()
		if afterQuestion && annotated {
			p.parseArrowBody(f)
			parsedBody = p.is(":")
			return parsedBody
		}
		return true
	}) {
		p.notArrow[key] = true
		return nil
	}
	if !parsedBody {
		p.parseArrowBody(f)
	}
	return f
}

func (p *parser) parseArrowParams(f *funcNode) (annotated bool) {
	if f.async {
		p.next()
		if p.tok.t == tIdent {
			t := p.tok
			p.checkBindingName(t)
			p.next()
			f.params = []node{&identNode{nodePos: nodePos{t.pos}, name: t.s}}
			return false
		}
	}
	if p.typeErase && p.is("<") {
		p.skipTypeParameters()
	}
	saved := p.fn
	p.fn = &fnCtx{async: f.async, inFunc: true}
	f.params = p.parseParams(false)
	p.fn = saved
	if p.typeErase && p.is(":") {
		p.skipReturnAnnotation()
		return true
	}
	return false
}

func (p *parser) parseArrowBody(f *funcNode) {
	saved, sl, ss := p.fn, p.loops, p.switches
	p.fn = &fnCtx{async: f.async, inFunc: true}
	p.loops, p.switches = 0, 0
	if p.is("{") {
		f.body = p.parseFuncBody()
	} else {
		f.exprBody = p.parseAssign(false)
	}
	f.end = p.prevEnd
	p.fn, p.loops, p.switches = saved, sl, ss
}

func (p *parser) parseConditional(noIn bool) node {
	test := p.parseBinary(0, noIn)
	if !p.is("?") {
		return test
	}
	pos := p.tok.pos
	p.next()
	cons := p.parseAssignment(false, true)
	p.expect(":")
	alt := p.parseAssign(noIn)
	return &condNode{nodePos{pos}, test, cons, alt}
}

const relationalPrec = 8

func binPrec(t token, noIn bool) int {
	if t.t == tKeyword {
		switch t.s {
		case "instanceof":
			return relationalPrec
		case "in":
			if noIn {
				return 0
			}
			return relationalPrec
		}
		return 0
	}
	if t.t != tPunct {
		return 0
	}
	switch t.s {
	case "??":
		return 1
	case "||":
		return 2
	case "&&":
		return 3
	case "|":
		return 4
	case "^":
		return 5
	case "&":
		return 6
	case "==", "!=", "===", "!==":
		return 7
	case "<", ">", "<=", ">=":
		return relationalPrec
	case "<<", ">>", ">>>":
		return 9
	case "+", "-":
		return 10
	case "*", "/", "%":
		return 11
	case "**":
		return 12
	}
	return 0
}

func (p *parser) parseBinary(minPrec int, noIn bool) node {
	saved := p.depth
	n := p.parseBinaryChain(minPrec, noIn)
	p.depth = saved
	return n
}

func (p *parser) parseBinaryChain(minPrec int, noIn bool) node {
	bare := p.startsUnary()
	left := p.parseUnary()
	for {
		p.enter()
		if p.typeErase && minPrec < relationalPrec && !p.tok.nl && isTypeAssertion(p.tok) {
			assertion := p.isIdent("as")
			p.next()
			if assertion && p.isKw("const") {
				p.next()
			} else {
				p.skipType()
			}
			bare = false
			continue
		}
		prec := binPrec(p.tok, noIn)
		if prec == 0 || prec <= minPrec && !(prec == 12 && minPrec == 12) {
			return left
		}
		op := p.tok.s
		pos := p.tok.pos
		if op == "**" && bare {
			switch left.(type) {
			case *unaryNode, *awaitNode:
				p.fail(left.at(), "Unary operator used immediately before exponentiation expression. Parenthesis must be used to disambiguate operator precedence")
			}
		}
		bare = false
		p.next()
		var right node
		if op == "**" {
			right = p.parseBinary(11, noIn)
		} else {
			right = p.parseBinary(prec, noIn)
		}
		switch op {
		case "&&", "||", "??":
			p.checkNullishMix(op, pos, left, right)
			left = &logicalNode{nodePos{pos}, op, left, right}
		default:
			left = &binaryNode{nodePos{pos}, op, left, right}
		}
	}
}

func (p *parser) startsUnary() bool {
	t := p.tok
	switch t.t {
	case tPunct:
		switch t.s {
		case "!", "~", "+", "-":
			return true
		}
	case tKeyword:
		switch t.s {
		case "typeof", "void", "delete":
			return true
		}
	case tIdent:
		return t.s == "await" && p.fn.async
	}
	return false
}

func (p *parser) checkNullishMix(op string, pos int, operands ...node) {
	for _, n := range operands {
		l, ok := n.(*logicalNode)
		if !ok || p.parens[l] {
			continue
		}
		if (op == "??") != (l.op == "??") {
			p.fail(pos, "Unexpected token '%s'", op)
		}
	}
}

func (p *parser) parseUnary() node {
	p.enter()
	n := p.parseUnaryInner()
	p.depth--
	return n
}

func (p *parser) parseUnaryInner() node {
	t := p.tok
	if t.t == tPunct {
		switch t.s {
		case "<":
			if p.typeErase {
				p.next()
				p.skipType()
				p.expectTypeAngle('>')
				return p.parseUnary()
			}
		case "!", "~", "+", "-":
			p.next()
			return &unaryNode{nodePos{t.pos}, t.s, p.parseUnary()}
		case "++", "--":
			p.next()
			arg := p.parseUnary()
			if !isSimpleTarget(arg) {
				p.fail(arg.at(), "Invalid left-hand side expression in prefix operation")
			}
			return &updateNode{nodePos{t.pos}, t.s, true, arg}
		}
	}
	if t.t == tKeyword {
		switch t.s {
		case "typeof", "void", "delete":
			p.next()
			arg := p.parseUnary()
			if t.s == "delete" {
				if _, ok := arg.(*identNode); ok {
					p.fail(t.pos, "Delete of an unqualified identifier in strict mode.")
				}
			}
			return &unaryNode{nodePos{t.pos}, t.s, arg}
		}
	}
	if t.t == tIdent && t.s == "await" && !t.escaped && p.fn.async {
		p.next()
		p.fn.hasAwait = true
		return &awaitNode{nodePos{t.pos}, p.parseUnary()}
	}
	e := p.parsePostfix()
	return e
}

func (p *parser) parsePostfix() node {
	e := p.parseLHS()
	if p.tok.t == tPunct && (p.tok.s == "++" || p.tok.s == "--") && !p.tok.nl {
		if !isSimpleTarget(e) {
			p.fail(e.at(), "Invalid left-hand side expression in postfix operation")
		}
		op := p.tok.s
		p.next()
		return &updateNode{nodePos{e.at()}, op, false, e}
	}
	return e
}

func (p *parser) parseLHS() node {
	var e node
	if p.isKw("new") {
		e = p.parseNew()
	} else {
		e = p.parsePrimary()
	}
	return p.parseCallTail(e, false)
}

func (p *parser) parseNew() node {
	p.enter()
	n := p.parseNewInner()
	p.depth--
	return n
}

func (p *parser) parseNewInner() node {
	pos := p.tok.pos
	p.next()
	if p.is(".") {
		p.unsupported(pos, "new.target")
	}
	var callee node
	if p.isKw("new") {
		callee = p.parseNew()
	} else {
		callee = p.parsePrimary()
	}
	callee = p.parseCallTail(callee, true)
	var args []node
	if p.is("(") {
		args = p.parseArgs()
	}
	return &newNode{nodePos{pos}, callee, args}
}

func (p *parser) parseArgs() []node {
	p.expect("(")
	args := []node{}
	for !p.is(")") {
		if p.is("...") {
			sp := p.tok.pos
			p.next()
			args = append(args, &spreadNode{nodePos{sp}, p.parseAssign(false)})
		} else {
			args = append(args, p.parseAssign(false))
		}
		if !p.is(")") {
			p.expect(",")
		}
	}
	p.next()
	return args
}

func callPos(callee node) int {
	if m, ok := callee.(*memberNode); ok {
		return m.pos
	}
	return callee.at()
}

func (p *parser) parseCallTail(e node, noCall bool) node {
	saved := p.depth
	n := p.parseCallChain(e, noCall)
	p.depth = saved
	return n
}

func (p *parser) parseCallChain(e node, noCall bool) node {
	inChain := false
	for {
		p.enter()
		t := p.tok
		switch {
		case p.typeErase && !t.nl && p.eat("!"):
		case p.typeErase && p.hasTypeAngle('<') && p.tryTypeArguments():
		case p.is("."):
			p.next()
			if p.tok.t == tPrivate {
				p.unsupported(p.tok.pos, "classes (private names)")
			}
			if p.tok.t != tIdent && p.tok.t != tKeyword {
				p.unexpected()
			}
			e = &memberNode{nodePos: nodePos{p.tok.pos}, obj: e, name: p.tok.s}
			p.next()
		case p.is("?."):
			if noCall {
				p.fail(t.pos, "Invalid optional chain from new expression")
			}
			inChain = true
			p.next()
			if p.typeErase && p.hasTypeAngle('<') {
				p.skipTypeArguments(true)
				if !p.is("(") {
					p.unexpected()
				}
			}
			switch {
			case p.is("("):
				e = &callNode{nodePos{callPos(e)}, e, p.parseArgs(), true}
			case p.is("["):
				p.next()
				prop := p.parseExpression(false)
				p.expect("]")
				e = &memberNode{nodePos: nodePos{t.pos}, obj: e, prop: prop, optional: true}
			case p.tok.t == tIdent || p.tok.t == tKeyword:
				e = &memberNode{nodePos: nodePos{p.tok.pos}, obj: e, name: p.tok.s, optional: true}
				p.next()
			case p.tok.t == tPrivate:
				p.unsupported(p.tok.pos, "classes (private names)")
			default:
				p.unexpected()
			}
		case p.is("["):
			p.next()
			prop := p.parseExpression(false)
			p.expect("]")
			e = &memberNode{nodePos: nodePos{t.pos}, obj: e, prop: prop}
		case p.is("(") && !noCall:
			e = &callNode{nodePos{callPos(e)}, e, p.parseArgs(), false}
		case t.t == tTemplate:
			if inChain {
				p.fail(t.pos, "Invalid tagged template on optional chain")
			}
			if !isStringRaw(e) {
				p.unsupported(t.pos, "tagged templates other than String.raw")
			}
			tm := p.parseTemplate()
			tm.tag = e
			e = tm
		default:
			if inChain {
				return &chainNode{nodePos{e.at()}, e}
			}
			return e
		}
	}
}
