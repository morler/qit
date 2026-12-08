package jsvm

type shortT struct{}

var shortV = Value{r: shortT{}}

func (v Value) isShort() bool { _, ok := v.r.(shortT); return ok }

func constExpr(v Value) expr { return func(*frame) Value { return v } }

func (c *compiler) exprDiscard(n node) expr {
	if u, ok := n.(*updateNode); ok && !u.prefix {
		cp := *u
		cp.prefix = true
		return c.expr(&cp)
	}
	return c.expr(n)
}

func (c *compiler) expr(n node) expr {
	switch t := n.(type) {
	case *identNode:
		return c.load(t.ref, t.pos)
	case *numNode:
		return constExpr(num(t.v))
	case *strNode:
		return constExpr(strV(t.v))
	case *litNode:
		return constExpr(t.v)
	case *thisNode:
		return func(f *frame) Value { return f.this }
	case *tmplNode:
		return c.template(t)
	case *regexNode:
		return c.regexLit(t)
	case *arrayNode:
		return c.arrayLit(t)
	case *objectNode:
		return c.objectLit(t)
	case *funcNode:
		return c.funcExpr(t)
	case *unaryNode:
		return c.unary(t)
	case *updateNode:
		return c.update(t)
	case *binaryNode:
		return c.binary(t)
	case *logicalNode:
		return c.logical(t)
	case *assignNode:
		return c.assign(t)
	case *condNode:
		test, cons, alt := c.cond(t.test), c.expr(t.cons), c.expr(t.alt)
		return func(f *frame) Value {
			if test(f) {
				return cons(f)
			}
			return alt(f)
		}
	case *callNode:
		return c.call(t)
	case *newNode:
		return c.newExpr(t)
	case *memberNode:
		return c.member(t)
	case *chainNode:
		c.chain++
		inner := c.expr(t.expr)
		c.chain--
		return func(f *frame) Value {
			v := inner(f)
			if v.isShort() {
				return undefined
			}
			return v
		}
	case *seqNode:
		list := make([]expr, len(t.list))
		for i, e := range t.list {
			list[i] = c.expr(e)
		}
		return func(f *frame) Value {
			var v Value
			for _, e := range list {
				f.vm.checkInterrupt()
				v = e(f)
			}
			return v
		}
	case *awaitNode:
		arg := c.expr(t.arg)
		p := int32(t.pos)
		return func(f *frame) Value {
			v := arg(f)
			f.pos = p
			return f.vm.await(f, v)
		}
	case *spreadNode:
		c.fail(t.pos, "Unexpected token '...'")
	}
	c.fail(n.at(), "unsupported expression")
	return nil
}
