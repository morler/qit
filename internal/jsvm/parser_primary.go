package jsvm

func isStringRaw(e node) bool {
	m, ok := e.(*memberNode)
	if !ok || m.name != "raw" || m.prop != nil {
		return false
	}
	id, ok := m.obj.(*identNode)
	return ok && id.name == "String"
}

func (p *parser) parseTemplate() *tmplNode {
	p.enter()
	n := p.parseTemplateInner()
	p.depth--
	return n
}

func (p *parser) parseTemplateInner() *tmplNode {
	t := p.tok
	tm := &tmplNode{nodePos: nodePos{t.pos}}
	for {
		tm.quasis = append(tm.quasis, t.s)
		tm.raws = append(tm.raws, t.raw)
		if t.bad != "" {
			tm.quasis[len(tm.quasis)-1] = "\x00bad:" + t.bad
		}
		if t.tmplEnd {
			p.next()
			return tm
		}
		p.next()
		tm.exprs = append(tm.exprs, p.parseExpression(false))
		if !p.is("}") {
			p.unexpected()
		}
		p.lex.pos = p.tok.pos + 1
		t = p.lex.scanTemplate(p.tok.pos)
		p.tok = t
	}
}

func (p *parser) parsePrimary() node {
	t := p.tok
	switch t.t {
	case tIdent:
		if t.s == "async" && !t.escaped {
			nt := p.peek()
			if nt.t == tKeyword && nt.s == "function" && !nt.nl {
				p.next()
				return p.parseFunction(false, true, t.pos)
			}
		}
		if t.s == "arguments" {
			p.unsupported(t.pos, "arguments")
		}
		if t.s == "eval" {
			p.unsupported(t.pos, "eval")
		}
		if t.s == "await" && p.fn.async {
			p.unexpected()
		}
		p.next()
		return &identNode{nodePos: nodePos{t.pos}, name: t.s}
	case tNum:
		p.next()
		return &numNode{nodePos{t.pos}, t.n}
	case tStr:
		p.next()
		return &strNode{nodePos{t.pos}, t.s}
	case tTemplate:
		tm := p.parseTemplate()
		for _, q := range tm.quasis {
			if len(q) > 5 && q[:5] == "\x00bad:" {
				p.fail(t.pos, "%s", q[5:])
			}
		}
		return tm
	case tPrivate:
		p.unsupported(t.pos, "classes (private names)")
	case tKeyword:
		switch t.s {
		case "true", "false":
			p.next()
			return &litNode{nodePos{t.pos}, boolV(t.s == "true")}
		case "null":
			p.next()
			return &litNode{nodePos{t.pos}, null}
		case "this":
			p.next()
			return &thisNode{nodePos{t.pos}}
		case "function":
			return p.parseFunction(false, false, t.pos)
		case "class":
			p.unsupported(t.pos, "classes")
		case "super":
			p.unsupported(t.pos, "classes (super)")
		case "import":
			p.unsupported(t.pos, "modules (import)")
		case "new":
			return p.parseNew()
		}
	case tPunct:
		switch t.s {
		case "(":
			p.next()
			e := p.parseExpression(false)
			p.expect(")")
			if l, ok := e.(*logicalNode); ok {
				p.parens[l] = true
			}
			return e
		case "[":
			return p.parseArrayLiteral()
		case "{":
			return p.parseObjectLiteral()
		case "/", "/=":
			rt := p.lex.scanRegex(t.pos)
			p.tok = rt
			p.next()
			return &regexNode{nodePos{t.pos}, rt.s, rt.raw}
		}
	}
	p.unexpected()
	return nil
}

func (p *parser) parseArrayLiteral() node {
	pos := p.tok.pos
	p.next()
	a := &arrayNode{nodePos: nodePos{pos}}
	for !p.is("]") {
		if p.is(",") {
			p.next()
			a.elems = append(a.elems, nil)
			continue
		}
		if p.is("...") {
			sp := p.tok.pos
			p.next()
			a.elems = append(a.elems, &spreadNode{nodePos{sp}, p.parseAssign(false)})
		} else {
			a.elems = append(a.elems, p.parseAssign(false))
		}
		if !p.is("]") {
			p.expect(",")
		}
	}
	p.next()
	return a
}

func (p *parser) parseObjectLiteral() node {
	pos := p.tok.pos
	p.next()
	o := &objectNode{nodePos: nodePos{pos}}
	for !p.is("}") {
		o.props = append(o.props, p.parseObjectProp())
		if !p.is("}") {
			p.expect(",")
		}
	}
	p.next()
	return o
}

func (p *parser) parseObjectProp() *propNode {
	t := p.tok
	if p.is("...") {
		p.next()
		return &propNode{nodePos: nodePos{t.pos}, spread: true, value: p.parseAssign(false)}
	}
	if p.is("*") {
		p.unsupported(t.pos, "generators")
	}
	async := false
	if t.t == tIdent && (t.s == "get" || t.s == "set" || t.s == "async") && !t.escaped {
		nt := p.peek()
		isKey := nt.t == tIdent || nt.t == tKeyword || nt.t == tStr || nt.t == tNum || (nt.t == tPunct && (nt.s == "[" || nt.s == "*"))
		if isKey && !nt.nl {
			if t.s != "async" {
				p.unsupported(t.pos, "getters/setters")
			}
			async = true
			p.next()
			if p.is("*") {
				p.unsupported(p.tok.pos, "async generators")
			}
		}
	}
	kp := p.tok.pos
	key, computed, name := p.parsePropertyKey()
	prop := &propNode{nodePos: nodePos{kp}, key: key, computed: computed}
	switch {
	case p.is("(") || p.typeErase && p.is("<"):
		f := &funcNode{nodePos: nodePos{kp}, async: async, method: true}
		if !computed {
			f.name = key.(*strNode).v
		}
		p.parseFuncRest(f)
		prop.value = f
		prop.method = true
	case async:
		p.unexpected()
	case p.eat(":"):
		prop.value = p.parseAssign(false)
	case name != "" && !computed:
		if name == "arguments" {
			p.unsupported(kp, "arguments")
		}
		prop.shorthand = true
		var v node = &identNode{nodePos: nodePos{kp}, name: name}
		if p.is("=") {
			p.next()
			v = &defaultNode{nodePos{kp}, v, p.parseAssign(false)}
		}
		prop.value = v
	default:
		p.unexpected()
	}
	return prop
}
