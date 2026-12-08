package jsvm

func (p *parser) parseBindingTarget() node {
	p.enter()
	n := p.parseBindingTargetInner()
	p.depth--
	return n
}

func (p *parser) parseBindingTargetInner() node {
	t := p.tok
	switch {
	case p.is("["):
		return p.parseArrayPattern()
	case p.is("{"):
		return p.parseObjectPattern()
	case t.t == tIdent:
		p.checkBindingName(t)
		p.next()
		return &identNode{nodePos: nodePos{t.pos}, name: t.s}
	}
	p.unexpected()
	return nil
}

func (p *parser) checkBindingName(t token) {
	switch t.s {
	case "arguments":
		p.unsupported(t.pos, "arguments")
	case "eval":
		p.unsupported(t.pos, "eval")
	case "await":
		if p.fn.async {
			p.fail(t.pos, "Unexpected reserved word")
		}
	}
}

func (p *parser) parseBindingElement() node {
	pos := p.tok.pos
	target := p.parseBindingTarget()
	return p.parseBindingDefault(pos, target)
}

func (p *parser) parseBindingDefault(pos int, target node) node {
	if p.eat("=") {
		return &defaultNode{nodePos{pos}, target, p.parseAssign(false)}
	}
	return target
}

func (p *parser) parseArrayPattern() node {
	pos := p.tok.pos
	p.expect("[")
	var elems []node
	for !p.is("]") {
		if p.is(",") {
			p.next()
			elems = append(elems, nil)
			continue
		}
		if p.is("...") {
			rp := p.tok.pos
			p.next()
			elems = append(elems, &restNode{nodePos{rp}, p.parseBindingTarget()})
			if !p.is("]") {
				p.fail(p.tok.pos, "Rest element must be last element")
			}
			break
		}
		elems = append(elems, p.parseBindingElement())
		if !p.is("]") {
			p.expect(",")
		}
	}
	p.next()
	return &arrayPattern{nodePos{pos}, elems}
}

func (p *parser) parseObjectPattern() node {
	pos := p.tok.pos
	p.expect("{")
	op := &objectPattern{nodePos: nodePos{pos}}
	for !p.is("}") {
		if p.is("...") {
			p.next()
			op.rest = p.parseBindingTarget()
			if !p.is("}") {
				p.fail(p.tok.pos, "Rest element must be last element")
			}
			break
		}
		kp := p.tok.pos
		key, computed, name := p.parsePropertyKey()
		prop := &propNode{nodePos: nodePos{kp}, key: key, computed: computed}
		if p.eat(":") {
			prop.value = p.parseBindingElement()
		} else {
			if name == "" || computed {
				p.unexpected()
			}
			p.checkBindingName(token{s: name, pos: kp})
			prop.shorthand = true
			var v node = &identNode{nodePos: nodePos{kp}, name: name}
			if p.eat("=") {
				v = &defaultNode{nodePos{kp}, v, p.parseAssign(false)}
			}
			prop.value = v
		}
		op.props = append(op.props, prop)
		if !p.is("}") {
			p.expect(",")
		}
	}
	p.next()
	return op
}

func (p *parser) parsePropertyKey() (node, bool, string) {
	t := p.tok
	switch t.t {
	case tIdent, tKeyword:
		p.next()
		return &strNode{nodePos{t.pos}, t.s}, false, identName(t)
	case tStr:
		p.next()
		return &strNode{nodePos{t.pos}, t.s}, false, ""
	case tNum:
		p.next()
		return &strNode{nodePos{t.pos}, numberToString(t.n)}, false, ""
	case tPrivate:
		p.unsupported(t.pos, "classes (private names)")
	case tPunct:
		if t.s == "[" {
			p.next()
			k := p.parseAssign(false)
			p.expect("]")
			return k, true, ""
		}
	}
	p.unexpected()
	return nil, false, ""
}

func identName(t token) string {
	if t.t == tIdent {
		return t.s
	}
	switch t.s {
	case "true", "false", "null", "this", "typeof", "void", "delete", "new", "in", "instanceof", "function", "class", "super", "import", "export", "enum":
		return ""
	}
	if t.t == tKeyword {
		return ""
	}
	return t.s
}
