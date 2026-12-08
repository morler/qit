package jsvm

func (p *parser) trySyntax(fn func() bool) (ok bool) {
	saved := *p
	defer func() {
		if !ok {
			*p = saved
		}
		if r := recover(); r != nil {
			if _, is := r.(*syntaxErr); !is {
				panic(r)
			}
		}
	}()
	return fn()
}

func (p *parser) skipAnnotation() {
	if p.eat(":") {
		p.skipType()
	}
}

func (p *parser) skipReturnAnnotation() {
	if p.eat(":") {
		p.skipReturnType()
	}
}

func (p *parser) skipReturnType() {
	if p.isIdent("asserts") {
		nt := p.peek()
		if !nt.nl && (nt.t == tIdent || nt.t == tKeyword && nt.s == "this") {
			p.next()
			p.next()
			if p.tok.nl || !p.isIdent("is") {
				return
			}
			p.next()
		}
	} else if p.tok.t == tIdent || p.isKw("this") {
		nt := p.peek()
		if nt.t == tIdent && nt.s == "is" && !nt.escaped && !nt.nl {
			p.next()
			p.next()
		}
	}
	p.skipType()
}

func (p *parser) skipType() { p.skipConditionalType(true) }

func (p *parser) skipConditionalType(conditional bool) {
	p.enter()
	if !p.eat("|") {
		p.eat("&")
	}
	p.skipTypeOperand()
	for p.is("|") || p.is("&") {
		p.next()
		p.skipTypeOperand()
	}
	if conditional && p.isKw("extends") && !p.tok.nl {
		p.next()
		p.skipConditionalType(false)
		p.expect("?")
		p.skipType()
		p.expect(":")
		p.skipType()
	}
	p.depth--
}

func (p *parser) skipTypeOperand() {
	p.enter()
	switch p.tok.s {
	case "keyof", "readonly":
		if p.tok.t == tIdent && !p.tok.escaped {
			p.next()
			p.skipTypeOperand()
			p.depth--
			return
		}
	}
	p.skipTypeAtom()
	for !p.tok.nl && p.eat("[") {
		if !p.is("]") {
			p.skipType()
		}
		p.expect("]")
	}
	p.depth--
}

func (p *parser) skipTypeAtom() {
	switch {
	case p.isIdent("infer"):
		p.next()
		p.skipTypeName()
		if p.isKw("extends") && !p.tok.nl {
			p.trySyntax(func() bool {
				p.next()
				p.skipConditionalType(false)
				return !p.is("?")
			})
		}
	case p.isIdent("unique") && p.peek().s == "symbol":
		p.next()
		p.next()
	case p.isIdent("abstract") && p.peek().t == tKeyword && p.peek().s == "new":
		p.next()
		p.skipConstructorType()
	case p.isKw("new"):
		p.skipConstructorType()
	case p.isKw("typeof"):
		p.next()
		p.skipTypeReference()
	case p.tok.t == tIdent || p.isKw("import"):
		p.skipTypeReference()
	case p.tok.t == tNum || p.tok.t == tStr || p.isKw("true") || p.isKw("false") || p.isKw("null") || p.isKw("void") || p.isKw("this"):
		p.next()
	case p.eat("-"):
		if p.tok.t != tNum {
			p.unexpected()
		}
		p.next()
	case p.tok.t == tTemplate:
		p.skipTemplateType()
	case p.is("<"):
		p.skipTypeParameters()
		p.skipParenType(true)
	case p.is("("):
		p.skipParenType(false)
	case p.is("["):
		p.skipTupleType()
	case p.is("{"):
		p.skipObjectType()
	default:
		p.unexpected()
	}
}

func (p *parser) skipTypeName() {
	if p.tok.t != tIdent {
		p.unexpected()
	}
	p.next()
}

func (p *parser) skipTypeReference() {
	if p.isKw("import") {
		p.next()
		p.expect("(")
		if p.tok.t != tStr {
			p.unexpected()
		}
		p.next()
		if p.eat(",") {
			p.skipObjectType()
			p.eat(",")
		}
		p.expect(")")
	} else if p.isKw("this") {
		p.next()
	} else {
		p.skipTypeName()
	}
	for p.eat(".") {
		if p.tok.t != tIdent && p.tok.t != tKeyword {
			p.unexpected()
		}
		p.next()
	}
	if !p.tok.nl && p.hasTypeAngle('<') {
		p.skipTypeArguments(false)
	}
}

func (p *parser) skipTemplateType() {
	for {
		if p.tok.bad != "" {
			p.fail(p.tok.pos, "%s", p.tok.bad)
		}
		if p.tok.tmplEnd {
			p.next()
			return
		}
		p.next()
		p.skipType()
		if !p.is("}") {
			p.unexpected()
		}
		p.tok = p.lex.scanTemplate(p.tok.pos)
	}
}

func (p *parser) hasTypeAngle(c byte) bool {
	return p.tok.t == tPunct && p.tok.s[0] == c
}

func (p *parser) expectTypeAngle(c byte) {
	if !p.hasTypeAngle(c) {
		p.unexpected()
	}
	p.tok.end = p.tok.pos + 1
	p.lex.pos = p.tok.end
	p.next()
}

func (p *parser) skipTypeArguments(inExpr bool) {
	p.expectTypeAngle('<')
	for {
		p.skipType()
		if !p.eat(",") || p.hasTypeAngle('>') {
			break
		}
	}
	if inExpr {
		p.expect(">")
	} else {
		p.expectTypeAngle('>')
	}
}

func (p *parser) tryTypeArguments() bool {
	return p.trySyntax(func() bool {
		p.skipTypeArguments(true)
		t := p.tok
		if t.t == tPunct {
			switch t.s {
			case "<", ">", ">=", ">>", ">>>", ">>=", ">>>=", "+", "-":
				return false
			case "[", "{", "!", "~", "++", "--", "/=", "@":
				return t.nl
			}
		}
		if t.nl || binPrec(t, false) != 0 || isTypeAssertion(t) {
			return true
		}
		switch t.t {
		case tIdent, tNum, tStr, tPrivate:
			return false
		case tKeyword:
			switch t.s {
			case "this", "super", "null", "true", "false", "function", "class", "new", "import", "delete", "typeof", "void":
				return false
			}
		}
		return true
	})
}

func (p *parser) skipTypeParameters() {
	p.expect("<")
	for {
		for p.isKw("const") || p.isKw("in") || p.isIdent("out") && !p.hasTypeParameterEnd(p.peek()) {
			p.next()
		}
		p.skipTypeName()
		if p.isKw("extends") {
			p.next()
			p.skipType()
		}
		if p.eat("=") {
			p.skipType()
		}
		if !p.eat(",") || p.hasTypeAngle('>') {
			break
		}
	}
	p.expectTypeAngle('>')
}

func (p *parser) hasTypeParameterEnd(t token) bool {
	return t.t == tPunct && (t.s == "," || t.s == "=" || t.s[0] == '>') || t.t == tKeyword && t.s == "extends"
}

func (p *parser) skipConstructorType() {
	p.next()
	if p.is("<") {
		p.skipTypeParameters()
	}
	p.skipParenType(true)
}

func (p *parser) skipParenType(function bool) {
	p.expect("(")
	if p.is(")") {
		function = true
	} else {
		for {
			if p.eat("...") {
				function = true
			}
			p.skipType()
			if p.eat("?") {
				function = true
			}
			if p.eat(":") {
				p.skipType()
				function = true
			}
			if !p.eat(",") {
				break
			}
			function = true
			if p.is(")") {
				break
			}
		}
	}
	p.expect(")")
	if function || p.is("=>") {
		p.expect("=>")
		p.skipReturnType()
	}
}

func (p *parser) skipTupleType() {
	p.expect("[")
	for !p.is("]") {
		p.eat("...")
		p.skipType()
		p.eat("?")
		if p.eat(":") {
			p.skipType()
		}
		if !p.eat(",") {
			break
		}
	}
	p.expect("]")
}

func (p *parser) skipObjectType() {
	p.expect("{")
	for !p.is("}") {
		p.skipTypeMember()
		if !p.eat(";") && !p.eat(",") && !p.is("}") && !p.tok.nl {
			p.unexpected()
		}
	}
	p.next()
}

func (p *parser) skipTypeMember() {
	if p.eat("+") || p.eat("-") {
		if !p.isIdent("readonly") {
			p.unexpected()
		}
		p.next()
	} else if p.isIdent("readonly") || p.isIdent("get") || p.isIdent("set") || p.isKw("new") {
		nt := p.peek()
		if nt.t != tPunct || nt.s == "[" || p.isKw("new") && (nt.s == "(" || nt.s == "<") {
			p.next()
		}
	}
	if p.eat("[") {
		p.skipTypeMemberKey()
	} else if !p.is("(") && !p.is("<") {
		t := p.tok.t
		if t != tIdent && t != tKeyword && t != tStr && t != tNum {
			p.unexpected()
		}
		p.next()
	}
	p.eat("?")
	if p.is("<") {
		p.skipTypeParameters()
		if !p.is("(") {
			p.unexpected()
		}
	}
	if p.is("(") {
		p.skipTypeMemberParams()
		p.skipReturnAnnotation()
		return
	}
	p.skipAnnotation()
}

func (p *parser) skipTypeMemberKey() {
	if p.tok.t == tIdent {
		nt := p.peek()
		switch {
		case nt.t == tPunct && nt.s == ":":
			p.next()
			p.next()
			p.skipType()
			p.expect("]")
			return
		case nt.t == tKeyword && nt.s == "in":
			p.next()
			p.next()
			p.skipType()
			if p.isIdent("as") {
				p.next()
				p.skipType()
			}
			p.expect("]")
			if p.eat("+") || p.eat("-") {
				p.expect("?")
			}
			return
		}
	}
	saved := p.fn
	p.fn = &fnCtx{async: saved.async}
	p.parseExpression(false)
	p.fn = saved
	p.expect("]")
}

func (p *parser) skipTypeMemberParams() {
	p.expect("(")
	for !p.is(")") {
		p.eat("...")
		p.skipType()
		p.eat("?")
		p.skipAnnotation()
		if !p.eat(",") {
			break
		}
	}
	p.expect(")")
}

func isTypeAssertion(t token) bool {
	return t.t == tIdent && !t.escaped && (t.s == "as" || t.s == "satisfies")
}

func (p *parser) eraseTypeDeclaration() bool {
	if p.tok.t != tIdent || p.tok.escaped {
		return false
	}
	switch p.tok.s {
	case "type", "interface", "namespace", "module":
		nt := p.peek()
		if nt.nl || nt.t != tIdent && !(p.isIdent("module") && nt.t == tStr) {
			return false
		}
		kind := p.tok.s
		if kind == "namespace" || kind == "module" {
			if isTypeAssertion(nt) {
				return false
			}
			p.unsupported(p.tok.pos, "TypeScript "+kind+" declarations")
		}
		p.next()
		p.skipTypeName()
		if p.is("<") {
			p.skipTypeParameters()
		}
		if kind == "type" {
			p.expect("=")
			p.skipType()
			p.semicolon()
		} else {
			if p.isKw("extends") {
				p.next()
				p.skipTypeReference()
				for p.eat(",") {
					p.skipTypeReference()
				}
			}
			p.skipObjectType()
		}
		return true
	case "declare":
		nt := p.peek()
		if nt.nl || nt.t != tKeyword && nt.t != tIdent || isTypeAssertion(nt) ||
			nt.t == tKeyword && (nt.s == "in" || nt.s == "instanceof") {
			return false
		}
		p.next()
		p.skipDeclare()
		return true
	}
	return false
}

func (p *parser) skipDeclare() {
	switch {
	case p.isKw("var"), p.isKw("let"), p.isKw("const"):
		p.next()
		for {
			p.skipTypeName()
			p.skipAnnotation()
			if p.is("=") {
				p.fail(p.tok.pos, "declare cannot have an initializer")
			}
			if !p.eat(",") {
				break
			}
		}
	case p.isKw("function"):
		p.next()
		p.skipTypeName()
		if p.is("<") {
			p.skipTypeParameters()
		}
		p.skipTypeMemberParams()
		p.skipReturnAnnotation()
		if p.is("{") {
			p.fail(p.tok.pos, "declare function cannot have a body")
		}
	default:
		p.unsupported(p.tok.pos, "this TypeScript declare statement")
	}
	p.semicolon()
}
