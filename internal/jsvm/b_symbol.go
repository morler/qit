package jsvm

import "sync/atomic"

var nextSymbolID atomic.Uint64
var disposeSymbol = &symbol{desc: "Symbol.dispose", described: true}
var disposeKey = symKey(disposeSymbol)

func (vm *VM) setupSymbol() {
	ctor := vm.newCtor("Symbol", 0, vm.symbolProto, func(vm *VM, this Value, args []Value) Value {
		s := &symbol{id: nextSymbolID.Add(1)}
		if v := arg(args, 0); !v.isUndef() {
			s.desc, s.described = vm.toString(v), true
		}
		vm.track(32)
		return Value{r: s}
	}, nil)
	ctor.addProp(strKey("dispose"), Value{r: disposeSymbol}, 0)
	vm.method(vm.symbolProto, "toString", 0, func(vm *VM, this Value, args []Value) Value {
		if _, ok := this.r.(*symbol); !ok {
			vm.throwTypeError("Symbol.prototype.toString called on incompatible receiver")
		}
		return strV(ToString(this))
	})
	vm.method(vm.symbolProto, "valueOf", 0, func(vm *VM, this Value, args []Value) Value {
		if _, ok := this.r.(*symbol); !ok {
			vm.throwTypeError("Symbol.prototype.valueOf called on incompatible receiver")
		}
		return this
	})
}
