package jsvm

import (
	"encoding/base64"
	"strings"
	"time"
)

func (vm *VM) setupDOMException() {
	proto := vm.newObjectProto(vm.errorProto)
	vm.errorProtos["DOMException"] = proto
	vm.newCtor("DOMException", 0, proto, nil, func(vm *VM, args []Value, nt *object) Value {
		msg, name := "", "Error"
		if v := arg(args, 0); !v.isUndef() {
			msg = vm.toString(v)
		}
		if v := arg(args, 1); !v.isUndef() {
			name = vm.toString(v)
		}
		return vm.domException(vm.protoFrom(nt, proto), name, msg)
	})
}

func (vm *VM) domException(proto *object, name, msg string) Value {
	o := &object{shape: proto.rootShape(), class: classError}
	o.defineHidden("name", strV(name))
	o.defineHidden("message", strV(msg))
	vm.attachStack(o, name, msg)
	return objV(o)
}

func (vm *VM) throwInvalidCharacter(msg string) {
	vm.throw(vm.domException(vm.errorProtos["DOMException"], "InvalidCharacterError", msg))
}

func (vm *VM) setupPerformance() {
	start := time.Now()
	perf := vm.newObject()
	vm.method(perf, "now", 0, func(vm *VM, this Value, args []Value) Value {
		return num(time.Since(start).Seconds() * 1000)
	})
	vm.setGlobal("performance", objV(perf))
}

func (vm *VM) setupBase64() {
	vm.setGlobal("atob", objV(vm.newNative("atob", 1, jsAtob)))
	vm.setGlobal("btoa", objV(vm.newNative("btoa", 1, jsBtoa)))
}

func base64Input(vm *VM, args []Value) string {
	if len(args) == 0 {
		vm.throwTypeError("The \"input\" argument must be specified")
	}
	return vm.toString(args[0])
}

func jsAtob(vm *VM, this Value, args []Value) Value {
	src := base64Input(vm, args)
	const whitespace = " \t\n\r\f"
	if i := strings.IndexAny(src, whitespace); i >= 0 {
		vm.reserve(len(src))
		var clean strings.Builder
		clean.Grow(len(src))
		clean.WriteString(src[:i])
		for j := i + 1; j < len(src); j++ {
			if strings.IndexByte(whitespace, src[j]) < 0 {
				clean.WriteByte(src[j])
			}
		}
		vm.track(len(src))
		src = clean.String()
	}
	enc := base64.StdEncoding
	if len(src)%4 != 0 {
		enc = base64.RawStdEncoding
	}
	vm.reserve(enc.DecodedLen(len(src)))
	data, err := enc.DecodeString(src)
	vm.track(cap(data))
	if err != nil {
		vm.throwInvalidCharacter("The string to be decoded is not correctly encoded")
	}
	return vm.latin1String(data)
}

func (vm *VM) latin1String(data []byte) Value {
	size := len(data)
	for _, b := range data {
		if b >= 0x80 {
			size++
		}
	}
	vm.reserveBase64Output(size, 1)
	var out strings.Builder
	out.Grow(size)
	for _, b := range data {
		out.WriteRune(rune(b))
	}
	return strV(out.String())
}

func jsBtoa(vm *VM, this Value, args []Value) Value {
	src := base64Input(vm, args)
	n := 0
	for _, r := range src {
		if r > 0xff {
			vm.throwInvalidCharacter("The string to be encoded contains characters outside Latin-1")
		}
		n++
	}
	enc := base64.StdEncoding
	vm.reserve(n)
	data := make([]byte, 0, n)
	for _, r := range src {
		data = append(data, byte(r))
	}
	vm.track(n)
	size := enc.EncodedLen(n)
	vm.reserveBase64Output(size, 2)
	return strV(enc.EncodeToString(data))
}

func (vm *VM) reserveBase64Output(n, copies int) {
	if n > maxStringLen {
		vm.throwError("RangeError", "Invalid string length")
	}
	vm.reserve(n * copies)
	vm.track(n * copies)
}
