package jsvm

type disposable struct {
	fn, value Value
	adopt     bool
}

type disposableStack struct {
	items    []disposable
	disposed bool
}

func disposalScope(s *scope, body stmt) stmt {
	if s == nil || !s.using {
		return body
	}
	return func(f *frame) ctl { return runDisposalScope(f, body) }
}

func runDisposalScope(f *frame, body stmt) ctl {
	var items []disposable
	outer := f.resources
	f.resources = &items
	defer func() { f.resources = outer }()
	r, exc := runTry(f, body)
	saved := f.ret
	f.vm.dispose(items, exc)
	f.ret = saved
	return r
}

func addDisposable(f *frame, v Value, pos int) {
	f.pos = int32(pos)
	f.vm.registerDisposable(f.resources, v)
}

func (vm *VM) registerDisposable(items *[]disposable, v Value) {
	if v.isNullish() {
		return
	}
	o, ok := v.r.(*object)
	if !ok {
		vm.throwTypeError("Disposable resource must be an object")
	}
	fn := vm.getProp(o, disposeKey, v)
	vm.requireDisposer(fn)
	vm.pushDisposable(items, disposable{fn: fn, value: v})
}

func (vm *VM) requireDisposer(fn Value) {
	if o, ok := fn.r.(*object); !ok || !o.isCallable() {
		vm.throwTypeError("Disposer must be a function")
	}
}

func (vm *VM) pushDisposable(items *[]disposable, d disposable) {
	const size = 56
	if len(*items) == cap(*items) {
		vm.reserve((len(*items) + 1) * size * 2)
	}
	vm.track(size)
	*items = append(*items, d)
}

func (vm *VM) dispose(items []disposable, exc *jsThrow) {
	for i := len(items) - 1; i >= 0; i-- {
		vm.checkInterrupt()
		d := items[i]
		items[i] = disposable{}
		err := vm.protect(func() {
			if d.adopt {
				vm.call(d.fn, undefined, []Value{d.value})
			} else {
				vm.call(d.fn, d.value, nil)
			}
		})
		if err != nil {
			if exc != nil {
				const msg = "An error was suppressed during disposal"
				o := vm.makeError("SuppressedError", msg)
				setSuppressed(o, err.v, exc.v)
				err = &jsThrow{objV(o)}
			}
			exc = err
		}
	}
	if exc != nil {
		panic(exc)
	}
}

func (vm *VM) stackState(this Value) *disposableStack {
	if o, ok := this.r.(*object); ok && o.class == classDisposableStack {
		return o.inner.(*disposableStack)
	}
	vm.throwTypeError("DisposableStack method called on incompatible receiver")
	return nil
}

func (vm *VM) activeStack(this Value) *disposableStack {
	s := vm.stackState(this)
	if s.disposed {
		vm.throwError("ReferenceError", "DisposableStack is already disposed")
	}
	return s
}

func (vm *VM) setupDisposableStack() {
	proto := vm.newObject()
	makeStack := func(proto *object, items []disposable) Value {
		return objV(&object{shape: proto.rootShape(), class: classDisposableStack, inner: &disposableStack{items: items}})
	}
	vm.newCtor("DisposableStack", 0, proto, nil, func(vm *VM, args []Value, nt *object) Value {
		vm.track(128)
		return makeStack(vm.protoFrom(nt, proto), nil)
	})
	vm.method(proto, "use", 1, func(vm *VM, this Value, args []Value) Value {
		s := vm.activeStack(this)
		v := arg(args, 0)
		vm.registerDisposable(&s.items, v)
		return v
	})
	vm.method(proto, "adopt", 2, func(vm *VM, this Value, args []Value) Value {
		s := vm.activeStack(this)
		v, fn := arg(args, 0), arg(args, 1)
		vm.requireDisposer(fn)
		vm.pushDisposable(&s.items, disposable{fn: fn, value: v, adopt: true})
		return v
	})
	vm.method(proto, "defer", 1, func(vm *VM, this Value, args []Value) Value {
		s := vm.activeStack(this)
		fn := arg(args, 0)
		vm.requireDisposer(fn)
		vm.pushDisposable(&s.items, disposable{fn: fn, value: undefined})
		return undefined
	})
	vm.method(proto, "move", 0, func(vm *VM, this Value, args []Value) Value {
		s := vm.activeStack(this)
		vm.track(128)
		moved := makeStack(proto, s.items)
		s.items, s.disposed = nil, true
		return moved
	})
	fn := vm.method(proto, "dispose", 0, func(vm *VM, this Value, args []Value) Value {
		s := vm.stackState(this)
		if !s.disposed {
			items := s.items
			s.items, s.disposed = nil, true
			vm.dispose(items, nil)
		}
		return undefined
	})
	proto.addProp(disposeKey, objV(fn), fHidden)
	getter := vm.newNative("get disposed", 0, func(vm *VM, this Value, args []Value) Value {
		return boolV(vm.stackState(this).disposed)
	})
	proto.addProp(strKey("disposed"), objV(getter), fAccessor|fConfigurable)
}
