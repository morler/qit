package jsvm

func (vm *VM) NewProtocolHandle(payload any) Value {
	vm.track(96)
	return objV(&object{shape: vm.nullRoot, inner: payload, class: classProtocolHandle, noExt: true, isFrozen: true})
}

func (v Value) ProtocolHandle() (any, bool) {
	o := v.obj()
	if o == nil || o.class != classProtocolHandle {
		return nil, false
	}
	return o.inner, true
}

func (vm *VM) ProtocolSequence(v Value) ([]Value, error) {
	var out []Value
	err := vm.guard(func() {
		o := v.obj()
		if o == nil || o.class != classArray {
			vm.throwTypeError("expected an array")
		}
		vm.checkProtocolArray(o)
		vm.protocolAlloc(len(o.arr) * 24)
		out = append([]Value(nil), o.arr...)
	})
	return out, err
}

func (vm *VM) checkProtocolArray(o *object) {
	vm.checkInterrupt()
	for _, p := range o.shape.props {
		if p.flags&fDeleted == 0 {
			vm.throwTypeError("protocol: array has extra properties")
		}
	}
	if o.holes {
		for i, v := range o.arr {
			if i%1024 == 0 {
				vm.checkInterrupt()
			}
			if v.isHole() {
				vm.throwTypeError("protocol: array has holes")
			}
		}
	}
}

func (vm *VM) NewProtocolPromise() (Value, func(Value, bool) error) {
	p := vm.newPromise()
	return objV(p), func(v Value, ok bool) error {
		return vm.guard(func() {
			vm.checkInterrupt()
			state := rejected
			if ok {
				state = fulfilled
			}
			vm.settle(p, state, v)
		})
	}
}
