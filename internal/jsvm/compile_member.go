package jsvm

type getIC struct {
	shape  *hclass
	idx    int
	holder *object
	hshape *hclass
}

type setIC struct {
	shape *hclass
	idx   int
	from  *hclass
	to    *hclass
}

func (c *compiler) member(m *memberNode) expr {
	inChain := c.chain > 0
	obj := c.expr(m.obj)
	p := int32(m.pos)
	optional := m.optional
	if m.prop == nil {
		return c.namedGet(obj, m.name, p, inChain, optional)
	}
	prop := c.expr(m.prop)
	return func(f *frame) Value {
		ov := obj(f)
		if inChain {
			if ov.isShort() {
				return shortV
			}
			if optional && ov.isNullish() {
				return shortV
			}
		}
		kv := prop(f)
		if o, ok := ov.r.(*object); ok && o.class == classArray && kv.r == nil {
			i := int(kv.n)
			if float64(i) == kv.n && i >= 0 && i < len(o.arr) {
				if v := o.arr[i]; !o.holes || !v.isHole() {
					return v
				}
			}
		}
		f.pos = p
		return f.vm.getIndex(ov, kv)
	}
}

func (c *compiler) namedGet(obj expr, name string, p int32, inChain, optional bool) expr {
	key := strKey(name)
	ic := &getIC{}
	if name == "length" {
		return func(f *frame) Value {
			ov := obj(f)
			if inChain {
				if ov.isShort() || (optional && ov.isNullish()) {
					return shortV
				}
			}
			switch r := ov.r.(type) {
			case *object:
				if r.class == classArray {
					return Value{n: float64(len(r.arr))}
				}
			case *jstr:
				return Value{n: float64(r.length())}
			}
			f.pos = p
			return f.vm.getV(ov, key)
		}
	}
	return func(f *frame) Value {
		ov := obj(f)
		if inChain {
			if ov.isShort() || (optional && ov.isNullish()) {
				return shortV
			}
		}
		if o, ok := ov.r.(*object); ok {
			if o.shape == ic.shape {
				if ic.holder == nil {
					return o.slots[ic.idx]
				}
				if ic.holder.shape == ic.hshape {
					return ic.holder.slots[ic.idx]
				}
			}
			f.pos = p
			return f.vm.getCached(o, key, ic, ov)
		}
		f.pos = p
		return f.vm.getV(ov, key)
	}
}

func (c *compiler) args(list []node) (func(f *frame) []Value, bool) {
	spread := false
	exprs := make([]expr, len(list))
	isSpread := make([]bool, len(list))
	for i, a := range list {
		if s, ok := a.(*spreadNode); ok {
			spread = true
			isSpread[i] = true
			exprs[i] = c.expr(s.arg)
			continue
		}
		exprs[i] = c.expr(a)
	}
	if !spread {
		n := len(exprs)
		return func(f *frame) []Value {
			argv := f.vm.alloc(n)
			for i, e := range exprs {
				f.vm.checkInterrupt()
				argv[i] = e(f)
			}
			return argv
		}, false
	}
	return func(f *frame) []Value {
		var argv []Value
		vm := f.vm
		for i, e := range exprs {
			vm.checkInterrupt()
			v := e(f)
			if isSpread[i] {
				if o, ok := v.r.(*object); ok && o.class == classArray {
					argv = vm.appendV(argv, dense(o)...)
					continue
				}
				vm.iterate(v, func(x Value) bool {
					vm.checkInterrupt()
					argv = vm.appendV(argv, x)
					return true
				})
				continue
			}
			argv = append(argv, v)
		}
		return argv
	}, true
}

func calleeName(n node) string {
	switch t := n.(type) {
	case *identNode:
		return t.name
	case *memberNode:
		base := calleeName(t.obj)
		if t.prop != nil {
			return base + "[...]"
		}
		if base == "" {
			return t.name
		}
		return base + "." + t.name
	case *thisNode:
		return "this"
	case *callNode:
		return calleeName(t.callee) + "(...)"
	}
	return "expression"
}

func (c *compiler) call(t *callNode) expr {
	inChain := c.chain > 0
	optional := t.optional
	argsF, _ := c.args(t.args)
	p := int32(t.pos)
	name := calleeName(t.callee)
	if m, ok := t.callee.(*memberNode); ok {
		obj := c.expr(m.obj)
		var getter func(f *frame, ov Value) Value
		if m.prop == nil {
			key := strKey(m.name)
			ic := &getIC{}
			getter = func(f *frame, ov Value) Value {
				if o, ok := ov.r.(*object); ok {
					if o.shape == ic.shape {
						if ic.holder == nil {
							return o.slots[ic.idx]
						}
						if ic.holder.shape == ic.hshape {
							return ic.holder.slots[ic.idx]
						}
					}
					return f.vm.getCached(o, key, ic, ov)
				}
				return f.vm.getV(ov, key)
			}
		} else {
			prop := c.expr(m.prop)
			getter = func(f *frame, ov Value) Value { return f.vm.getIndex(ov, prop(f)) }
		}
		mOptional := m.optional
		return func(f *frame) Value {
			ov := obj(f)
			if inChain {
				if ov.isShort() || (mOptional && ov.isNullish()) {
					return shortV
				}
			}
			f.pos = p
			fnV := getter(f, ov)
			if optional && fnV.isNullish() {
				return shortV
			}
			vm := f.vm
			sp := vm.sp
			argv := argsF(f)
			fo, ok := fnV.r.(*object)
			if !ok || fo.class != classFunction {
				f.pos = p
				vm.throwTypeError(name + " is not a function")
			}
			f.pos = p
			r := vm.callObj(fo, ov, argv)
			vm.sp = sp
			return r
		}
	}
	callee := c.expr(t.callee)
	return func(f *frame) Value {
		fnV := callee(f)
		if inChain {
			if fnV.isShort() || (optional && fnV.isNullish()) {
				return shortV
			}
		}
		vm := f.vm
		sp := vm.sp
		argv := argsF(f)
		fo, ok := fnV.r.(*object)
		f.pos = p
		if !ok || fo.class != classFunction {
			vm.throwTypeError(name + " is not a function")
		}
		r := vm.callObj(fo, undefined, argv)
		vm.sp = sp
		return r
	}
}

func (c *compiler) newExpr(t *newNode) expr {
	callee := c.expr(t.callee)
	argsF, _ := c.args(t.args)
	p := int32(t.pos)
	name := calleeName(t.callee)
	return func(f *frame) Value {
		fnV := callee(f)
		vm := f.vm
		sp := vm.sp
		argv := argsF(f)
		f.pos = p
		fo, ok := fnV.r.(*object)
		if !ok || fo.class != classFunction {
			vm.throwTypeError(name + " is not a constructor")
		}
		r := vm.construct(fnV, argv, nil)
		vm.sp = sp
		return r
	}
}
