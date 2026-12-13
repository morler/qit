package jsvm

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestProtocolValue(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	defer vm.Close()
	source := `
  const obj = Object.create(null);
  obj["你好🧪"] = [null, true, [], {}, -0, 9007199254740991, 1.25];
  Object.defineProperty(obj, "hidden", {value: "data"});
  obj.deleted = 1; delete obj.deleted;
  const dense = [,]; dense[0] = obj;
  return [dense[0], obj];
 `
	v, err := vm.RunCell("protocol.js", source)
	if err != nil {
		t.Fatal(err)
	}
	out, err := vm.ProtocolValue(v)
	want := map[string]any{"你好🧪": []any{nil, true, []any{}, map[string]any{}, float64(0), float64(9007199254740991), 1.25}, "hidden": "data"}
	if err != nil || !reflect.DeepEqual(out, []any{want, want}) {
		t.Fatalf("result = %#v, %v", out, err)
	}
	list := out.([]any)
	a, b := list[0].(map[string]any), list[1].(map[string]any)
	if math.Signbit(a["你好🧪"].([]any)[4].(float64)) {
		t.Fatal("negative zero survived")
	}
	a["hidden"] = "changed"
	if b["hidden"] != "data" {
		t.Fatal("DAG copies share a map")
	}
}

func TestProtocolValueRejectsNonData(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	defer vm.Close()
	for _, src := range []string{
		`undefined`, `NaN`, `Infinity`, `2**53`, `Symbol()`, `(() => 1)`, `Promise.resolve(1)`,
		`new Date()`, `/a/`, `new Map()`, `new Set()`, `new Error()`, `new Number(1)`,
		`globalThis`, `Object.create({a:1})`, `[,]`, `[undefined]`, `({[Symbol()]: 1})`,
		`let a = [1]; a.extra = 1; a`, `let a = []; a.push(a); a`,
		`let a = {}; a.self = a; a`,
		`let a = {}; for (let i = 0; i < 500; i++) a = {a}; a`,
	} {
		v, err := vm.RunCell("invalid.js", src)
		if err != nil {
			t.Fatalf("source %s: %v", src, err)
		}
		if out, err := vm.ProtocolValue(v); err == nil {
			t.Errorf("source %s: accepted %#v", src, out)
		}
	}
}

func TestProtocolValueDoesNotRunJS(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	defer vm.Close()
	v, err := vm.RunCell("protocol.js", `let invoked = 0; ({toJSON(){ invoked++; return 1 }})`)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := vm.ProtocolValue(v); err == nil {
		t.Errorf("accepted toJSON function: %#v", out)
	}
	o := vm.newObject()
	getter := objV(vm.newNative("getter", 0, func(*VM, Value, []Value) Value { t.Error("getter ran"); return undefined }))
	o.addProp(strKey("value"), getter, fAccessor)
	if out, err := vm.ProtocolValue(objV(o)); err == nil {
		t.Errorf("accepted accessor: %#v", out)
	}
	if n := vm.Get("invoked"); n.n != 0 {
		t.Fatal("toJSON ran")
	}
	o = vm.newObject()
	o.addProp(strKey("\xed\xa0\x80"), undefined, fDefault)
	if _, err := vm.ProtocolValue(objV(o)); err == nil {
		t.Fatal("accepted invalid UTF-8 key")
	}
	if _, err := vm.ProtocolValue(strV("\xed\xa0\x80")); err == nil {
		t.Fatal("accepted invalid UTF-8 string")
	}
	vm.Interrupt()
	if _, err := vm.ProtocolValue(v); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("interrupt = %v", err)
	}
	vm.ClearInterrupt()
	if out, err := vm.ProtocolValue(Number(1)); err != nil || out != float64(1) {
		t.Fatalf("after interrupt = %#v, %v", out, err)
	}
}

func TestProtocolValueObservesVMStringAndKeySemantics(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	defer vm.Close()
	v, err := vm.RunCell("unicode.js", `return ["\uD800", {["\uDC00"]: "key"}, JSON.parse('{"key":1,"key":2}')];`)
	if err != nil {
		t.Fatal(err)
	}
	want := []any{"\uFFFD", map[string]any{"\uFFFD": "key"}, map[string]any{"key": float64(2)}}
	if got, err := vm.ProtocolValue(v); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("VM representation = %#v, %v; want %#v", got, err, want)
	}
}

func TestProtocolHandlesAndSequence(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	defer vm.Close()
	handle := vm.NewProtocolHandle("host")
	vm.Set("opaque", handle)
	v, err := vm.RunCell("handle.js", `
  try { opaque.tool = "forged" } catch (_) {}
  return Object.isFrozen(opaque) && Object.getPrototypeOf(opaque) === null && Object.keys(opaque).length === 0;
 `)
	if err != nil || v != Bool(true) {
		t.Fatalf("handle = %#v, %v", v, err)
	}
	if out, ok := handle.ProtocolHandle(); !ok || out != "host" {
		t.Fatalf("payload = %v, %t", out, ok)
	}
	if _, ok := vm.NewObject().ProtocolHandle(); ok {
		t.Fatal("ordinary object accepted as handle")
	}
	if _, err := vm.ProtocolValue(handle); err == nil {
		t.Fatal("handle accepted as data")
	}
	a := vm.NewArray(handle)
	seq, err := vm.ProtocolSequence(a)
	if err != nil || len(seq) != 1 || seq[0] != handle {
		t.Fatalf("sequence = %v, %v", seq, err)
	}
	seq[0] = undefined
	if a.obj().arr[0] != handle {
		t.Fatal("copy mutated the VM array")
	}
}
