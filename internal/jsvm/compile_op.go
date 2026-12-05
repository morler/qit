package jsvm

import "math"

func (c *compiler) unary(t *unaryNode) expr {
	if t.op == "typeof" {
		if id, ok := t.arg.(*identNode); ok && (id.ref.b == nil || id.ref.b.global) {
			gb := c.vm.globals.bind(id.ref.name)
			if id.ref.name == "undefined" && id.ref.b == nil {
				return constExpr(strV("undefined"))
			}
			return func(f *frame) Value {
				if !gb.present {
					return strV("undefined")
				}
				return Value{r: typeofStr(gb.v)}
			}
		}
		arg := c.expr(t.arg)
		return func(f *frame) Value { return Value{r: typeofStr(arg(f))} }
	}
	if t.op == "delete" {
		return c.deleteExpr(t)
	}
	if t.op == "!" {
		cnd := c.cond(t.arg)
		return func(f *frame) Value { return boolV(!cnd(f)) }
	}
	arg := c.expr(t.arg)
	switch t.op {
	case "-":
		if n, ok := t.arg.(*numNode); ok {
			return constExpr(num(-n.v))
		}
		return func(f *frame) Value {
			v := arg(f)
			if v.r == nil {
				return Value{n: -v.n}
			}
			return num(-f.vm.toNumber(v))
		}
	case "+":
		return func(f *frame) Value {
			v := arg(f)
			if v.r == nil {
				return v
			}
			return num(f.vm.toNumber(v))
		}
	case "~":
		return func(f *frame) Value { return num(float64(^toInt32(f.vm.toNumber(arg(f))))) }
	case "void":
		return func(f *frame) Value {
			arg(f)
			return undefined
		}
	}
	c.fail(t.pos, "unsupported operator "+t.op)
	return nil
}

var typeofStrs = map[string]*jstr{}

func typeofStr(v Value) *jstr {
	s := typeOf(v)
	if p, ok := typeofStrs[s]; ok {
		return p
	}
	return newASCII(s)
}

func init() {
	for _, s := range []string{"undefined", "object", "boolean", "number", "string", "symbol", "function", "bigint"} {
		typeofStrs[s] = &jstr{s: s, n: int32(len(s)), info: strKnown | strASCII | strShared}
	}
}

func (c *compiler) deleteExpr(t *unaryNode) expr {
	m, ok := t.arg.(*memberNode)
	if !ok {
		arg := c.expr(t.arg)
		return func(f *frame) Value {
			arg(f)
			return vTrue
		}
	}
	obj := c.expr(m.obj)
	key := c.memberKey(m)
	p := int32(m.pos)
	return func(f *frame) Value {
		ov := obj(f)
		k := key(f)
		f.pos = p
		return boolV(f.vm.deleteProp(ov, k))
	}
}

func (c *compiler) memberKey(m *memberNode) func(f *frame) propKey {
	if m.prop == nil {
		k := strKey(m.name)
		return func(*frame) propKey { return k }
	}
	e := c.expr(m.prop)
	return func(f *frame) propKey { return f.vm.toPropertyKey(e(f)) }
}

func (c *compiler) update(t *updateNode) expr {
	delta := 1.0
	if t.op == "--" {
		delta = -1
	}
	prefix := t.prefix
	if id, ok := t.arg.(*identNode); ok {
		r := id.ref
		if r.b != nil && !r.b.global && r.up < 0 && !r.b.captured && r.b.kind != bConst && !r.check {
			idx := r.b.idx
			return func(f *frame) Value {
				s := &f.slots[idx]
				if s.r == nil {
					old := s.n
					s.n += delta
					if prefix {
						return Value{n: s.n}
					}
					return Value{n: old}
				}
				old := f.vm.toNumeric(*s)
				f.slots[idx] = num(old + delta)
				if prefix {
					return num(old + delta)
				}
				return num(old)
			}
		}
		load, store := c.load(r, id.pos), c.store(r, id.pos)
		return func(f *frame) Value {
			v := load(f)
			var old float64
			if v.r == nil {
				old = v.n
			} else {
				old = f.vm.toNumeric(v)
			}
			store(f, num(old+delta))
			if prefix {
				return num(old + delta)
			}
			return num(old)
		}
	}
	m := t.arg.(*memberNode)
	obj := c.expr(m.obj)
	key := c.memberKey(m)
	p := int32(m.pos)
	return func(f *frame) Value {
		ov := obj(f)
		k := key(f)
		f.pos = p
		vm := f.vm
		old := vm.toNumeric(vm.getV(ov, k))
		vm.setV(ov, k, num(old+delta))
		if prefix {
			return num(old + delta)
		}
		return num(old)
	}
}

func (c *compiler) logical(t *logicalNode) expr {
	l, r := c.expr(t.left), c.expr(t.right)
	switch t.op {
	case "&&":
		return func(f *frame) Value {
			v := l(f)
			if !toBool(v) {
				return v
			}
			return r(f)
		}
	case "||":
		return func(f *frame) Value {
			v := l(f)
			if toBool(v) {
				return v
			}
			return r(f)
		}
	}
	return func(f *frame) Value {
		v := l(f)
		if !v.isNullish() {
			return v
		}
		return r(f)
	}
}

func (c *compiler) cond(n node) cond {
	switch t := n.(type) {
	case *binaryNode:
		if cf := c.compareCond(t); cf != nil {
			return cf
		}
	case *logicalNode:
		if t.op != "??" {
			l, r := c.cond(t.left), c.cond(t.right)
			if t.op == "&&" {
				return func(f *frame) bool { return l(f) && r(f) }
			}
			return func(f *frame) bool { return l(f) || r(f) }
		}
	case *unaryNode:
		if t.op == "!" {
			inner := c.cond(t.arg)
			return func(f *frame) bool { return !inner(f) }
		}
	case *litNode:
		b := toBool(t.v)
		return func(*frame) bool { return b }
	}
	e := c.expr(n)
	return func(f *frame) bool {
		v := e(f)
		if _, ok := v.r.(boolT); ok {
			return v.n != 0
		}
		return toBool(v)
	}
}

func (c *compiler) slotOperand(n node) (int, bool) {
	id, ok := n.(*identNode)
	if !ok || id.ref == nil {
		return 0, false
	}
	b := id.ref.b
	if b == nil || b.global || b.captured || id.ref.up >= 0 || id.ref.check {
		return 0, false
	}
	return b.idx, true
}

func (c *compiler) compareCond(t *binaryNode) cond {
	var cmp func(a, b float64) bool
	switch t.op {
	case "<":
		cmp = func(a, b float64) bool { return a < b }
	case "<=":
		cmp = func(a, b float64) bool { return a <= b }
	case ">":
		cmp = func(a, b float64) bool { return a > b }
	case ">=":
		cmp = func(a, b float64) bool { return a >= b }
	case "===", "!==":
		l, r := c.expr(t.left), c.expr(t.right)
		neg := t.op == "!=="
		return func(f *frame) bool { return strictEquals(l(f), r(f)) != neg }
	case "==", "!=":
		l, r := c.expr(t.left), c.expr(t.right)
		neg := t.op == "!="
		return func(f *frame) bool { return f.vm.looseEquals(l(f), r(f)) != neg }
	default:
		return nil
	}
	op := t.op
	if idx, ok := c.slotOperand(t.left); ok {
		if n, ok := t.right.(*numNode); ok {
			k := n.v
			switch op {
			case "<":
				return func(f *frame) bool {
					v := f.slots[idx]
					if v.r == nil {
						return v.n < k
					}
					return f.vm.relational(op, v, num(k))
				}
			case "<=":
				return func(f *frame) bool {
					v := f.slots[idx]
					if v.r == nil {
						return v.n <= k
					}
					return f.vm.relational(op, v, num(k))
				}
			}
		}
	}
	l, r := c.expr(t.left), c.expr(t.right)
	return func(f *frame) bool {
		a, b := l(f), r(f)
		if a.r == nil && b.r == nil {
			return cmp(a.n, b.n)
		}
		return f.vm.relational(op, a, b)
	}
}

func jsMod(a, b float64) float64 {
	if a > 0 && b > 0 && a <= 9007199254740991 && b <= 9007199254740991 {
		ai, bi := int64(a), int64(b)
		if float64(ai) == a && float64(bi) == b {
			return float64(ai % bi)
		}
	}
	if b == 0 || math.IsInf(a, 0) || a != a || b != b {
		return math.NaN()
	}
	if math.IsInf(b, 0) {
		return a
	}
	r := math.Mod(a, b)
	if r == 0 && math.Signbit(a) {
		return math.Copysign(0, -1)
	}
	return r
}

func (c *compiler) binary(t *binaryNode) expr {
	switch t.op {
	case "<", "<=", ">", ">=", "===", "!==", "==", "!=":
		cf := c.compareCond(t)
		return func(f *frame) Value { return boolV(cf(f)) }
	}
	if idx, ok := c.slotOperand(t.left); ok {
		if n, ok := t.right.(*numNode); ok {
			if e := c.slotConstOp(t.op, idx, n.v); e != nil {
				return e
			}
		}
	}
	l, r := c.expr(t.left), c.expr(t.right)
	p := int32(t.pos)
	switch t.op {
	case "+":
		return c.add(l, r)
	case "-":
		return c.arith(l, r, func(a, b float64) float64 { return a - b })
	case "*":
		return c.arith(l, r, func(a, b float64) float64 { return a * b })
	case "/":
		return c.arith(l, r, func(a, b float64) float64 { return a / b })
	case "%":
		return c.arith(l, r, jsMod)
	case "**":
		return c.arith(l, r, nil)
	case "&", "|", "^", "<<", ">>", ">>>":
		return c.arith(l, r, intOp(t.op))
	case "instanceof":
		return func(f *frame) Value {
			a, b := l(f), r(f)
			f.pos = p
			return boolV(f.vm.instanceOf(a, b))
		}
	case "in":
		return func(f *frame) Value {
			a, b := l(f), r(f)
			o, ok := b.r.(*object)
			if !ok {
				f.pos = p
				f.vm.throwTypeError("Cannot use 'in' operator to search for '" + f.vm.toString(a) + "' in " + ToString(b))
			}
			return boolV(f.vm.hasProperty(o, f.vm.toPropertyKey(a)))
		}
	}
	c.fail(t.pos, "unsupported operator "+t.op)
	return nil
}

// arith builds a numeric binary expression. When both operands are already
// numbers it applies op directly; otherwise it converts both with toNumeric.
// A nil op (only **) always converts, like the original code.

func (c *compiler) arith(l, r expr, op func(a, b float64) float64) expr {
	return func(f *frame) Value {
		a, b := l(f), r(f)
		if op != nil && a.r == nil && b.r == nil {
			return Value{n: op(a.n, b.n)}
		}
		return Value{n: opOf(op, f.vm.toNumeric(a), f.vm.toNumeric(b))}
	}
}

func opOf(op func(a, b float64) float64, a, b float64) float64 {
	if op == nil {
		return jsPow(a, b)
	}
	return op(a, b)
}

// add is + : numbers add directly, anything else may concatenate strings.

func (c *compiler) add(l, r expr) expr {
	return func(f *frame) Value {
		a, b := l(f), r(f)
		if a.r == nil && b.r == nil {
			return Value{n: a.n + b.n}
		}
		return f.vm.add(a, b)
	}
}

func (c *compiler) slotConstOp(op string, idx int, k float64) expr {
	switch op {
	case "+":
		return func(f *frame) Value {
			v := f.slots[idx]
			if v.r == nil {
				return Value{n: v.n + k}
			}
			return f.vm.add(v, num(k))
		}
	case "-":
		return func(f *frame) Value {
			v := f.slots[idx]
			if v.r == nil {
				return Value{n: v.n - k}
			}
			return Value{n: f.vm.toNumeric(v) - k}
		}
	case "*":
		return func(f *frame) Value {
			v := f.slots[idx]
			if v.r == nil {
				return Value{n: v.n * k}
			}
			return Value{n: f.vm.toNumeric(v) * k}
		}
	case "%":
		return func(f *frame) Value {
			v := f.slots[idx]
			if v.r == nil {
				return Value{n: jsMod(v.n, k)}
			}
			return Value{n: jsMod(f.vm.toNumeric(v), k)}
		}
	}
	return nil
}

func intOp(op string) func(a, b float64) float64 {
	switch op {
	case "&":
		return func(a, b float64) float64 { return float64(toInt32(a) & toInt32(b)) }
	case "|":
		return func(a, b float64) float64 { return float64(toInt32(a) | toInt32(b)) }
	case "^":
		return func(a, b float64) float64 { return float64(toInt32(a) ^ toInt32(b)) }
	case "<<":
		return func(a, b float64) float64 { return float64(toInt32(a) << (toUint32(b) & 31)) }
	case ">>":
		return func(a, b float64) float64 { return float64(toInt32(a) >> (toUint32(b) & 31)) }
	}
	return func(a, b float64) float64 { return float64(toUint32(a) >> (toUint32(b) & 31)) }
}

func jsPow(a, b float64) float64 {
	if b != b {
		return math.NaN()
	}
	if b == 0 {
		return 1
	}
	if (a == 1 || a == -1) && math.IsInf(b, 0) {
		return math.NaN()
	}
	return math.Pow(a, b)
}
