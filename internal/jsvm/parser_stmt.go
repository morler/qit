package jsvm

func (p *parser) appendStatement(body []node) []node {
	if p.typeErase && p.eraseTypeDeclaration() {
		return body
	}
	return append(body, p.parseStatement())
}

func (p *parser) parseStatement() node {
	p.enter()
	n := p.parseStatementInner()
	p.depth--
	return n
}

func (p *parser) parseStatementInner() node {
	t := p.tok
	switch t.t {
	case tPunct:
		switch t.s {
		case "{":
			return p.parseBlock()
		case ";":
			p.next()
			return &emptyStmt{nodePos{t.pos}}
		}
	case tKeyword:
		switch t.s {
		case "var", "const", "let":
			if p.typeErase && t.s == "const" {
				nt := p.peek()
				if nt.t == tKeyword && nt.s == "enum" {
					p.unsupported(t.pos, "TypeScript const enum declarations")
				}
			}
			d := p.parseVarDecl(false)
			p.semicolon()
			return d
		case "function":
			return p.parseFunction(true, false, t.pos)
		case "class":
			p.unsupported(t.pos, "classes")
		case "enum":
			if p.typeErase {
				p.unsupported(t.pos, "TypeScript enum declarations")
			}
		case "if":
			return p.parseIf()
		case "for":
			return p.parseFor()
		case "while":
			p.next()
			p.expect("(")
			test := p.parseExpression(false)
			p.expect(")")
			body := p.parseLoopBody()
			return &whileStmt{nodePos{t.pos}, test, body}
		case "do":
			p.next()
			body := p.parseLoopBody()
			if !p.isKw("while") {
				p.unexpected()
			}
			p.next()
			p.expect("(")
			test := p.parseExpression(false)
			p.expect(")")
			p.eat(";")
			return &doWhileStmt{nodePos{t.pos}, body, test}
		case "return":
			if !p.fn.inFunc && !p.fn.topLevel {
				p.fail(t.pos, "Illegal return statement")
			}
			p.next()
			var arg node
			if !p.is(";") && !p.is("}") && p.tok.t != tEOF && !p.tok.nl {
				arg = p.parseExpression(false)
			}
			p.semicolon()
			return &returnStmt{nodePos{t.pos}, arg}
		case "break", "continue":
			p.next()
			if p.tok.t == tIdent && !p.tok.nl {
				p.unsupported(p.tok.pos, "labels")
			}
			p.semicolon()
			if t.s == "break" {
				if p.loops == 0 && p.switches == 0 {
					p.fail(t.pos, "Illegal break statement")
				}
				return &breakStmt{nodePos{t.pos}}
			}
			if p.loops == 0 {
				p.fail(t.pos, "Illegal continue statement: no surrounding iteration statement")
			}
			return &continueStmt{nodePos{t.pos}}
		case "throw":
			p.next()
			if p.tok.nl {
				p.fail(t.pos, "Illegal newline after throw")
			}
			arg := p.parseExpression(false)
			p.semicolon()
			return &throwStmt{nodePos{t.pos}, arg}
		case "try":
			return p.parseTry()
		case "switch":
			return p.parseSwitch()
		case "debugger":
			p.next()
			p.semicolon()
			return &emptyStmt{nodePos{t.pos}}
		case "with":
			p.unsupported(t.pos, "with")
		case "import", "export":
			p.unsupported(t.pos, "modules ("+t.s+")")
		}
	case tIdent:
		if t.s == "async" && !t.escaped {
			nt := p.peek()
			if nt.t == tKeyword && nt.s == "function" && !nt.nl {
				p.next()
				return p.parseFunction(true, true, t.pos)
			}
		}
		if p.isAwaitUsing() {
			p.unsupported(t.pos, "await using declarations")
		}
		if p.isUsing(false) {
			d := p.parseVarDecl(false)
			p.semicolon()
			return d
		}
		nt := p.peek()
		if nt.t == tPunct && nt.s == ":" {
			p.unsupported(t.pos, "labels")
		}
	}
	e := p.parseExpression(false)
	p.semicolon()
	return &exprStmt{nodePos{t.pos}, e}
}

func (p *parser) parseLoopBody() node {
	p.loops++
	b := p.parseSubStatement()
	p.loops--
	return b
}

func (p *parser) parseBlock() *blockStmt {
	pos := p.tok.pos
	p.expect("{")
	var body []node
	for !p.is("}") {
		if p.tok.t == tEOF {
			p.unexpected()
		}
		body = p.appendStatement(body)
	}
	p.next()
	return &blockStmt{nodePos: nodePos{pos}, body: body}
}

func (p *parser) isUsing(inFor bool) bool {
	if !p.isIdent("using") {
		return false
	}
	nt := p.peek()
	if nt.t != tIdent || nt.nl {
		return false
	}
	if !inFor || nt.s != "of" || nt.escaped {
		return true
	}
	save := p.lex.pos
	p.lex.next()
	after := p.lex.next()
	p.lex.pos = save
	return after.t == tPunct && (after.s == "=" || (p.typeErase && after.s == ":"))
}

func (p *parser) isAwaitUsing() bool {
	if !p.fn.async || !p.isIdent("await") {
		return false
	}
	save := p.lex.pos
	using := p.lex.next()
	if using.t != tIdent || using.s != "using" || using.escaped || using.nl {
		p.lex.pos = save
		return false
	}
	id := p.lex.next()
	p.lex.pos = save
	return id.t == tIdent && !id.nl
}

func (p *parser) parseVarDecl(noIn bool) *varDecl {
	d := &varDecl{nodePos: nodePos{p.tok.pos}, kind: p.tok.s}
	p.next()
	for {
		pos := p.tok.pos
		if d.kind == "using" && p.tok.t != tIdent {
			p.fail(pos, "Using declarations require an identifier")
		}
		target := p.parseBindingTarget()
		if p.typeErase {
			if _, ident := target.(*identNode); ident && !p.tok.nl && p.eat("!") {
				p.expect(":")
				p.skipType()
			} else {
				p.skipAnnotation()
			}
		}
		var init node
		if p.eat("=") {
			init = p.parseAssign(noIn)
		} else if !noIn {
			p.checkInit(d.kind, target, pos)
		}
		d.decls = append(d.decls, &declarator{nodePos{pos}, target, init})
		if !p.eat(",") {
			break
		}
	}
	return d
}

func (p *parser) checkInit(kind string, target node, pos int) {
	if _, ok := target.(*identNode); !ok {
		p.fail(pos, "Missing initializer in destructuring declaration")
	}
	if kind == "const" || kind == "using" {
		p.fail(pos, "Missing initializer in %s declaration", kind)
	}
}

func (p *parser) parseIf() node {
	pos := p.tok.pos
	p.next()
	p.expect("(")
	test := p.parseExpression(false)
	p.expect(")")
	cons := p.parseSubStatement()
	var alt node
	if p.isKw("else") {
		p.next()
		alt = p.parseSubStatement()
	}
	return &ifStmt{nodePos{pos}, test, cons, alt}
}

func (p *parser) parseSubStatement() node {
	if p.isKw("function") || p.isKw("class") {
		p.fail(p.tok.pos, "In strict mode code, functions can only be declared at top level or inside a block.")
	}
	if p.isKw("let") || p.isKw("const") || p.isUsing(false) {
		p.fail(p.tok.pos, "Lexical declaration cannot appear in a single-statement context")
	}
	return p.parseStatement()
}

func (p *parser) parseFor() node {
	pos := p.tok.pos
	p.next()
	if p.isIdent("await") {
		p.unsupported(p.tok.pos, "for await")
	}
	p.expect("(")
	if p.isAwaitUsing() {
		p.unsupported(p.tok.pos, "await using declarations")
	}
	var init node
	if p.is(";") {
	} else if p.isKw("var") || p.isKw("let") || p.isKw("const") || p.isUsing(true) {
		d := p.parseVarDecl(true)
		if p.isIdent("of") || p.isKw("in") {
			of := p.isIdent("of")
			if d.kind == "using" && !of {
				p.fail(d.pos, "Using declarations are not allowed in for-in loops")
			}
			if len(d.decls) != 1 || d.decls[0].init != nil {
				p.fail(d.pos, "Invalid left-hand side in for-%s loop: Must have a single binding.", map[bool]string{true: "of", false: "in"}[of])
			}
			return p.parseForInOf(pos, d, of)
		}
		for _, dc := range d.decls {
			if dc.init == nil {
				p.checkInit(d.kind, dc.target, dc.pos)
			}
		}
		init = d
	} else {
		e := p.parseExpression(true)
		if p.isIdent("of") || p.isKw("in") {
			return p.parseForInOf(pos, p.toPattern(e), p.isIdent("of"))
		}
		init = &exprStmt{nodePos{e.at()}, e}
	}
	p.expect(";")
	var test, update node
	if !p.is(";") {
		test = p.parseExpression(false)
	}
	p.expect(";")
	if !p.is(")") {
		update = p.parseExpression(false)
	}
	p.expect(")")
	body := p.parseLoopBody()
	return &forStmt{nodePos: nodePos{pos}, init: init, test: test, update: update, body: body}
}

func (p *parser) parseForInOf(pos int, left node, of bool) node {
	p.next()
	var right node
	if of {
		right = p.parseAssign(false)
	} else {
		right = p.parseExpression(false)
	}
	p.expect(")")
	body := p.parseLoopBody()
	return &forInStmt{nodePos: nodePos{pos}, of: of, left: left, right: right, body: body}
}

func (p *parser) parseTry() node {
	pos := p.tok.pos
	p.next()
	t := &tryStmt{nodePos: nodePos{pos}, block: p.parseBlock()}
	if p.isKw("catch") {
		p.next()
		if p.eat("(") {
			t.param = p.parseBindingTarget()
			if p.typeErase {
				p.skipAnnotation()
			}
			p.expect(")")
		}
		t.handler = p.parseBlock()
	}
	if p.isKw("finally") {
		p.next()
		t.finalizer = p.parseBlock()
	}
	if t.handler == nil && t.finalizer == nil {
		p.fail(p.tok.pos, "Missing catch or finally after try")
	}
	return t
}

func (p *parser) parseSwitch() node {
	pos := p.tok.pos
	p.next()
	p.expect("(")
	disc := p.parseExpression(false)
	p.expect(")")
	p.expect("{")
	s := &switchStmt{nodePos: nodePos{pos}, disc: disc}
	p.switches++
	hasDefault := false
	for !p.is("}") {
		c := &switchCase{}
		if p.isKw("case") {
			p.next()
			c.test = p.parseExpression(false)
		} else if p.isKw("default") {
			if hasDefault {
				p.fail(p.tok.pos, "More than one default clause in switch statement")
			}
			hasDefault = true
			p.next()
		} else {
			p.unexpected()
		}
		p.expect(":")
		for !p.is("}") && !p.isKw("case") && !p.isKw("default") {
			if p.tok.t == tEOF {
				p.unexpected()
			}
			if p.isUsing(false) {
				p.fail(p.tok.pos, "Using declarations in switch cases require a block")
			}
			c.body = p.appendStatement(c.body)
		}
		s.cases = append(s.cases, c)
	}
	p.switches--
	p.next()
	return s
}

func (p *parser) parseFunction(decl, async bool, pos int) node {
	p.next()
	if p.is("*") {
		p.unsupported(p.tok.pos, "generators")
	}
	name := ""
	if p.tok.t == tIdent {
		p.checkBindingName(p.tok)
		name = p.tok.s
		p.next()
	} else if decl {
		p.unexpected()
	}
	f := &funcNode{nodePos: nodePos{pos}, name: name, async: async, isDecl: decl}
	p.parseFuncRest(f)
	return f
}

func (p *parser) parseFuncRest(f *funcNode) {
	saved, sl, ss := p.fn, p.loops, p.switches
	p.fn = &fnCtx{async: f.async, inFunc: true}
	p.loops, p.switches = 0, 0
	if p.typeErase && p.is("<") {
		p.skipTypeParameters()
	}
	f.params = p.parseParams(p.typeErase)
	if p.typeErase {
		p.skipReturnAnnotation()
	}
	f.body = p.parseFuncBody()
	f.end = p.prevEnd
	p.fn, p.loops, p.switches = saved, sl, ss
}

func (p *parser) parseParams(allowThis bool) []node {
	p.expect("(")
	if allowThis && p.isKw("this") {
		p.next()
		p.expect(":")
		p.skipType()
		if !p.is(")") {
			p.expect(",")
		}
	}
	var params []node
	for !p.is(")") {
		if p.is("...") {
			rp := p.tok.pos
			p.next()
			target := p.parseBindingTarget()
			if p.typeErase {
				p.skipAnnotation()
			}
			params = append(params, &restNode{nodePos{rp}, target})
			if !p.is(")") {
				p.fail(p.tok.pos, "Rest parameter must be last formal parameter")
			}
			break
		}
		pos := p.tok.pos
		target := p.parseBindingTarget()
		if p.typeErase {
			p.eat("?")
			p.skipAnnotation()
		}
		params = append(params, p.parseBindingDefault(pos, target))
		if !p.is(")") {
			p.expect(",")
		}
	}
	p.next()
	return params
}

func (p *parser) parseFuncBody() []node {
	p.expect("{")
	body := []node{}
	for !p.is("}") {
		if p.tok.t == tEOF {
			p.unexpected()
		}
		body = p.appendStatement(body)
	}
	p.next()
	return body
}
