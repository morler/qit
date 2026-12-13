package jsvm

import (
	"math"
	"unicode/utf8"
)

const protocolMaxDepth = 400

func (vm *VM) ProtocolValue(v Value) (any, error) {
	var res any
	err := vm.guard(func() { res = vm.protocolValue(v, make(map[*object]bool), 0) })
	return res, err
}

func (vm *VM) protocolValue(v Value, seen map[*object]bool, depth int) any {
	vm.checkInterrupt()
	if depth > protocolMaxDepth {
		vm.throwTypeError("protocol: value is nested too deeply")
	}
	switch r := v.r.(type) {
	case nil:
		n := v.n
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) >= 1<<53 {
			vm.throwTypeError("protocol: number is not finite or safe")
		}
		if n == 0 {
			return float64(0)
		}
		return n
	case boolT:
		return v.n != 0
	case *jstr:
		str := r.flat()
		if !utf8.ValidString(str) {
			vm.throwTypeError("protocol: invalid UTF-8 string")
		}
		return str
	case nullT:
		return nil
	case *object:
		return vm.protocolObject(r, seen, depth)
	}
	vm.throwTypeError("protocol: unsupported value")
	return nil
}

func (vm *VM) protocolObject(o *object, seen map[*object]bool, depth int) any {
	if seen[o] {
		vm.throwTypeError("protocol: cyclic value")
	}
	seen[o] = true
	defer delete(seen, o)
	switch o.class {
	case classObject:
		if o.shape.proto != vm.objectProto && o.shape.proto != nil {
			vm.throwTypeError("protocol: expected a plain object")
		}
		vm.protocolAlloc(len(o.shape.props)*64 + 64)
		out := make(map[string]any, len(o.shape.props))
		for i, p := range o.shape.props {
			if p.flags&fDeleted != 0 {
				continue
			}
			if p.key.isSym() || p.flags&fAccessor != 0 || !utf8.ValidString(p.key.str()) {
				vm.throwTypeError("protocol: expected a UTF-8 string key and data property")
			}
			out[p.key.str()] = vm.protocolValue(o.slots[i], seen, depth+1)
		}
		return out
	case classArray:
		vm.checkProtocolArray(o)
		vm.protocolAlloc(len(o.arr)*16 + 24)
		out := make([]any, len(o.arr))
		for i, v := range o.arr {
			out[i] = vm.protocolValue(v, seen, depth+1)
		}
		return out
	}
	vm.throwTypeError("protocol: unsupported object")
	return nil
}

func (vm *VM) protocolAlloc(n int) {
	vm.reserve(n)
	vm.track(n)
}
