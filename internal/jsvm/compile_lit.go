package jsvm

func (c *compiler) template(t *tmplNode) expr {
	quasis := t.quasis
	if t.tag != nil {
		quasis = t.raws
	}
	exprs := make([]expr, len(t.exprs))
	for i, e := range t.exprs {
		exprs[i] = c.expr(e)
	}
	if len(exprs) == 0 {
		return constExpr(strV(quasis[0]))
	}
	fixed := 0
	for _, q := range quasis {
		fixed += len(q)
	}
	return func(f *frame) Value {
		var buf [8]string
		parts := buf[:0]
		n := fixed
		for _, e := range exprs {
			f.vm.checkInterrupt()
			s := f.vm.toString(e(f))
			n += len(s)
			parts = append(parts, s)
		}
		b := sbuf{vm: f.vm}
		if n <= maxStringLen {
			b.vm.reserve(n)
			b.Grow(n)
		}
		b.add(quasis[0])
		for i, s := range parts {
			b.add(s)
			b.add(quasis[i+1])
		}
		return b.value()
	}
}

func (c *compiler) regexLit(t *regexNode) expr {
	re, err := compileRegex(t.pattern, t.flags)
	if err != nil {
		c.fail(t.pos, err.Error())
	}
	return func(f *frame) Value { return objV(f.vm.newRegExpObj(re)) }
}

func (c *compiler) arrayLit(t *arrayNode) expr {
	hasSpread, holey := false, false
	elems := make([]expr, len(t.elems))
	spread := make([]bool, len(t.elems))
	for i, e := range t.elems {
		if e == nil {
			elems[i] = constExpr(holeV)
			holey = true
			continue
		}
		if s, ok := e.(*spreadNode); ok {
			hasSpread = true
			spread[i] = true
			elems[i] = c.expr(s.arg)
			continue
		}
		elems[i] = c.expr(e)
	}
	if !hasSpread {
		return func(f *frame) Value {
			vals := make([]Value, len(elems))
			for i, e := range elems {
				f.vm.checkInterrupt()
				vals[i] = e(f)
			}
			a := f.vm.newArray(vals)
			a.holes = holey
			return objV(a)
		}
	}
	return func(f *frame) Value {
		vals := make([]Value, 0, len(elems))
		vm := f.vm
		for i, e := range elems {
			vm.checkInterrupt()
			v := e(f)
			if spread[i] {
				if o, ok := v.r.(*object); ok && o.class == classArray {
					vals = vm.appendV(vals, dense(o)...)
					continue
				}
				vm.iterate(v, func(x Value) bool {
					vm.checkInterrupt()
					vals = vm.appendV(vals, x)
					return true
				})
				continue
			}
			vals = append(vals, v)
		}
		a := vm.newArray(vals)
		a.holes = holey
		return objV(a)
	}
}

func (c *compiler) propKeyName(p *propNode) string {
	if s, ok := p.key.(*strNode); ok {
		return s.v
	}
	return ""
}

func (c *compiler) objectLit(t *objectNode) expr {
	static := true
	seen := map[string]bool{}
	for _, p := range t.props {
		if p.spread || p.computed {
			static = false
			break
		}
		k := c.propKeyName(p)
		if seen[k] || k == "__proto__" {
			static = false
			break
		}
		seen[k] = true
	}
	if static {
		return c.staticObject(t)
	}
	type part struct {
		key    expr
		name   propKey
		value  expr
		spread bool
		proto  bool
	}
	parts := make([]part, len(t.props))
	for i, p := range t.props {
		switch {
		case p.spread:
			parts[i] = part{spread: true, value: c.expr(p.value)}
		case p.computed:
			parts[i] = part{key: c.expr(p.key), value: c.expr(p.value)}
		default:
			name := c.propKeyName(p)
			parts[i] = part{name: strKey(name), value: c.propValue(p, name), proto: name == "__proto__" && !p.shorthand && !p.method}
		}
	}
	return func(f *frame) Value {
		vm := f.vm
		o := vm.newObject()
		vm.track(80 + 32*len(parts))
		for _, p := range parts {
			vm.checkInterrupt()
			switch {
			case p.spread:
				vm.copyDataProps(o, p.value(f), nil)
			case p.key != nil:
				k := vm.toPropertyKey(p.key(f))
				vm.defineOwn(o, k, p.value(f))
			case p.proto:
				v := p.value(f)
				if po, ok := v.r.(*object); ok {
					o.setProto(po)
				} else if v.isNull() {
					o.setProto(nil)
				}
			default:
				vm.defineOwn(o, p.name, p.value(f))
			}
		}
		return objV(o)
	}
}

func (c *compiler) propValue(p *propNode, name string) expr {
	if fn, ok := p.value.(*funcNode); ok && fn.name == "" {
		fn.name = name
		e := c.expr(fn)
		fn.name = ""
		return e
	}
	return c.expr(p.value)
}

func (c *compiler) staticObject(t *objectNode) expr {
	shape := c.vm.objectRoot
	vals := make([]expr, len(t.props))
	for i, p := range t.props {
		name := c.propKeyName(p)
		shape = shape.withProp(strKey(name), fDefault)
		vals[i] = c.propValue(p, name)
	}
	if len(t.props) > dictMax {
		shape = nil
	}
	n := len(vals)
	if shape == nil {
		keys := make([]propKey, n)
		for i, p := range t.props {
			keys[i] = strKey(c.propKeyName(p))
		}
		return func(f *frame) Value {
			o := f.vm.newObject()
			for i, e := range vals {
				f.vm.checkInterrupt()
				o.setOwn(keys[i], e(f))
			}
			return objV(o)
		}
	}
	size := 80 + 24*n
	return func(f *frame) Value {
		slots := make([]Value, n)
		for i, e := range vals {
			f.vm.checkInterrupt()
			slots[i] = e(f)
		}
		f.vm.track(size)
		return objV(&object{shape: shape, slots: slots})
	}
}
