package jsvm

func compoundOp(op string) func(vm *VM, a, b Value) Value {
	switch op {
	case "+=":
		return func(vm *VM, a, b Value) Value {
			if a.r == nil && b.r == nil {
				return Value{n: a.n + b.n}
			}
			return vm.add(a, b)
		}
	case "-=":
		return func(vm *VM, a, b Value) Value { return num(vm.toNumeric(a) - vm.toNumeric(b)) }
	case "*=":
		return func(vm *VM, a, b Value) Value { return num(vm.toNumeric(a) * vm.toNumeric(b)) }
	case "/=":
		return func(vm *VM, a, b Value) Value { return num(vm.toNumeric(a) / vm.toNumeric(b)) }
	case "%=":
		return func(vm *VM, a, b Value) Value { return num(jsMod(vm.toNumeric(a), vm.toNumeric(b))) }
	case "**=":
		return func(vm *VM, a, b Value) Value { return num(jsPow(vm.toNumeric(a), vm.toNumeric(b))) }
	}
	iop := intOp(op[:len(op)-1])
	return func(vm *VM, a, b Value) Value { return num(iop(vm.toNumeric(a), vm.toNumeric(b))) }
}

func (c *compiler) assign(t *assignNode) expr {
	switch t.op {
	case "=":
		val := c.namedExpr(t.value, t.target)
		switch tg := t.target.(type) {
		case *identNode:
			st := c.store(tg.ref, tg.pos)
			return func(f *frame) Value {
				v := val(f)
				st(f, v)
				return v
			}
		case *memberNode:
			return c.memberAssign(tg, val)
		}
		pat := c.pattern(t.target, false)
		return func(f *frame) Value {
			v := val(f)
			pat(f, v)
			return v
		}
	case "&&=", "||=", "??=":
		return c.logicalAssign(t)
	}
	val := c.expr(t.value)
	op := compoundOp(t.op)
	if id, ok := t.target.(*identNode); ok {
		if idx, ok := c.slotOperand(id); ok && t.op == "+=" && id.ref.b.kind != bConst {
			return func(f *frame) Value {
				a := f.slots[idx]
				b := val(f)
				if a.r == nil && b.r == nil {
					nv := Value{n: a.n + b.n}
					f.slots[idx] = nv
					return nv
				}
				nv := f.vm.add(a, b)
				f.slots[idx] = nv
				return nv
			}
		}
		if id.ref.b == nil || id.ref.b.global {
			if t.op == "+=" {
				gb := c.vm.globals.bind(id.ref.name)
				load, store := c.load(id.ref, id.pos), c.store(id.ref, id.pos)
				return func(f *frame) Value {
					var a Value
					if gb.present {
						a = gb.v
					} else {
						a = load(f)
					}
					b := val(f)
					if a.r == nil && b.r == nil && gb.present && !gb.konst {
						gb.v = Value{n: a.n + b.n}
						return gb.v
					}
					nv := f.vm.add(a, b)
					store(f, nv)
					return nv
				}
			}
		}
		load, store := c.load(id.ref, id.pos), c.store(id.ref, id.pos)
		return func(f *frame) Value {
			a := load(f)
			nv := op(f.vm, a, val(f))
			store(f, nv)
			return nv
		}
	}
	m := t.target.(*memberNode)
	obj := c.expr(m.obj)
	key := c.memberKey(m)
	p := int32(m.pos)
	return func(f *frame) Value {
		ov := obj(f)
		k := key(f)
		vm := f.vm
		f.pos = p
		a := vm.getV(ov, k)
		nv := op(vm, a, val(f))
		f.pos = p
		vm.setV(ov, k, nv)
		return nv
	}
}

func (c *compiler) logicalAssign(t *assignNode) expr {
	val := c.namedExpr(t.value, t.target)
	test := func(v Value) bool { return toBool(v) }
	switch t.op {
	case "&&=":
		test = func(v Value) bool { return !toBool(v) }
	case "??=":
		test = func(v Value) bool { return !v.isNullish() }
	}
	if id, ok := t.target.(*identNode); ok {
		load, store := c.load(id.ref, id.pos), c.store(id.ref, id.pos)
		return func(f *frame) Value {
			a := load(f)
			if test(a) {
				return a
			}
			v := val(f)
			store(f, v)
			return v
		}
	}
	m := t.target.(*memberNode)
	obj := c.expr(m.obj)
	key := c.memberKey(m)
	p := int32(m.pos)
	return func(f *frame) Value {
		ov := obj(f)
		k := key(f)
		f.pos = p
		a := f.vm.getV(ov, k)
		if test(a) {
			return a
		}
		v := val(f)
		f.pos = p
		f.vm.setV(ov, k, v)
		return v
	}
}

func (c *compiler) memberAssign(m *memberNode, val expr) expr {
	obj := c.expr(m.obj)
	p := int32(m.pos)
	if m.prop == nil {
		key := strKey(m.name)
		ic := &setIC{}
		return func(f *frame) Value {
			ov := obj(f)
			v := val(f)
			if o, ok := ov.r.(*object); ok {
				if o.shape == ic.shape {
					o.slots[ic.idx] = v
					return v
				}
				if o.shape == ic.from && !o.noExt && o.class == classObject {
					f.pos = p
					f.vm.checkInheritedGetter(o, key)
					o.shape = ic.to
					o.slots = append(o.slots, v)
					return v
				}
				f.pos = p
				f.vm.setCached(o, key, v, ic)
				return v
			}
			f.pos = p
			f.vm.setV(ov, key, v)
			return v
		}
	}
	prop := c.expr(m.prop)
	return func(f *frame) Value {
		ov := obj(f)
		kv := prop(f)
		v := val(f)
		if o, ok := ov.r.(*object); ok && o.class == classArray && kv.r == nil {
			i := int(kv.n)
			if float64(i) == kv.n && i >= 0 && !o.noExt {
				if i < len(o.arr) {
					o.arr[i] = v
					return v
				}
				if i == len(o.arr) {
					o.arr = append(o.arr, v)
					f.vm.track(24)
					return v
				}
			}
		}
		f.pos = p
		f.vm.setV(ov, f.vm.toPropertyKey(kv), v)
		return v
	}
}
