package jsvm

import (
	"errors"
	"testing"
)

func TestUsing(t *testing.T) {
	t.Parallel()
	const setup = "const log = []; const res = id => ({id, [Symbol.dispose]() { log.push(this.id) }});"
	cases := []struct{ name, src, want string }{
		{"lifo",
			"{ using a = res('a'), b = null, c = res('c'), d = undefined; log.push('body') } log",
			`["body","c","a"]`},
		{"return",
			"function f(x = res('outer')) { using a = x; { using b = res('inner'); return log.length } } [f(), log]",
			`[0,["inner","outer"]]`},
		{"exception",
			"try { using r = res('dispose'); throw 'body' } catch (e) { log.push(e) } finally { log.push('finally') } log",
			`["dispose","body","finally"]`},
		{"suppression",
			"const bad = id => ({[Symbol.dispose]() { log.push(id); throw id }}); try { using a = bad('a'), b = bad('b'), c = res('c'); throw undefined } catch (e) { return [e instanceof SuppressedError, e instanceof Error, e.error, e.suppressed.error, e.suppressed.suppressed === undefined, log] }",
			`[true,true,"a","b",true,["c","b","a"]]`},
		{"failed registration",
			"try { using a = res('a'), b = {dispose() {}}, c = res('c'); log.push('bad') } catch (e) { log.push(e.name) } log",
			`["a","TypeError"]`},
		{"captures disposer",
			"const key = Symbol.dispose; const r = Object.create(res('unused')); r.id = 'old'; { using x = r; r[key] = () => log.push('new'); r.id = 'receiver' } log",
			`["receiver"]`},
		{"for of",
			"let captured = []; for (using r of [res('a'), res('b'), res('c')]) { captured.push(() => r.id); log.push('body'); if (r.id === 'a') continue; break } [log, captured.map(f => f())]",
			`[["body","a","body","b"],["a","b"]]`},
		{"for of TDZ",
			"const r = [null]; try { for (using r of r) {} } catch (e) { log.push(e.name) } log",
			`["ReferenceError"]`},
		{"for",
			"let i = 0; for (using r = res('exit'); i < 3; i++) { if (i === 0) continue; log.push(i); break } log",
			`[1,"exit"]`},
		{"switch block",
			"switch (1) { case 1: { using r = res('case'); break; } } log",
			`["case"]`},
		{"identifier", "let using = 1; using += 1; for (using of [3]) {} using\nlog.push(using); log", "[3]"},
		{"const and TDZ",
			"try { using a = a } catch (e) { log.push(e.name) } { using a = res('a'); try { a = null } catch (e) { log.push(e.name) } } log",
			`["ReferenceError","TypeError","a"]`},
		{"stack as resource",
			"{ using s = new DisposableStack(); s.defer(() => log.push('stack')); } log",
			`["stack"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := evalJSON(t, New(Options{}), setup+tc.src)
			if err != nil || got != tc.want {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestUsingSyntax(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"using r;", "using {r} = null", "using a = null, [b] = []", "if (true) using r = null",
		"switch (true) { case true: using r = null; }", "for (using r in {}) {}", "for (using a, b of []) {}",
		"for (using r = null of []) {}", "{ using x = null; var x; }", "function f(x) { using x = null }",
	} {
		_, err := New(Options{}).RunCell("cell.js", src)
		var ex *Exception
		if !errors.As(err, &ex) || ex.Name != "SyntaxError" {
			t.Errorf("%s: got %v, want SyntaxError", src, err)
		}
	}
	got, err := evalJSON(t, New(Options{TypeAnnotations: true}), "{ using r: unknown = null; } 42")
	if err != nil || got != "42" {
		t.Fatalf("type erasure: got %s, %v", got, err)
	}
}

func TestUsingCell(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	got, err := evalJSON(t, vm, "const log = []; using r = {[Symbol.dispose]() { log.push('disposed') }}; log.length")
	if err != nil || got != "0" {
		t.Fatalf("final expression: got %s, %v", got, err)
	}
	got, err = evalJSON(t, vm, "[typeof r, log]")
	if err != nil || got != `["object",["disposed"]]` {
		t.Fatalf("after cell exit: got %s, %v", got, err)
	}
	_, err = vm.RunCell("cell.js", "using r2 = {[Symbol.dispose]() { log.push('thrown'); throw 'cleanup' }}; return 42")
	var ex *Exception
	if !errors.As(err, &ex) || ToString(ex.Value) != "cleanup" {
		t.Fatalf("return overridden by throw: %v", err)
	}
}

func TestUsingAsync(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"resume", "reject", "abandon", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			vm := New(Options{})
			awaited := "null"
			if mode == "reject" {
				awaited = "Promise.reject('body')"
			}
			p, err := vm.RunCell("cell.js", "const log = []; using r = {[Symbol.dispose]() { log.push('disposed') }}; await "+awaited+"; return log")
			if err != nil {
				t.Fatal(err)
			}
			if st, _ := vm.PromiseResult(p); st != PromisePending {
				t.Fatalf("cell did not suspend: %v", st)
			}
			if got, err := vm.JSONStringify(vm.Get("log")); err != nil || got != "[]" {
				t.Fatalf("before cell exit: got %s, %v", got, err)
			}
			want := `["disposed"]`
			switch mode {
			case "abandon":
				vm.AbandonPending()
				want = "[]"
			case "interrupt":
				vm.Interrupt()
				want = "[]"
			}
			err = vm.RunJobs()
			vm.ClearInterrupt()
			if mode == "interrupt" && !errors.Is(err, ErrInterrupted) || mode != "interrupt" && err != nil {
				t.Fatalf("RunJobs: %v", err)
			}
			if mode == "resume" {
				if st, _ := vm.PromiseResult(p); st != PromiseFulfilled {
					t.Fatalf("cell did not finish: %v", st)
				}
			}
			if mode == "reject" {
				if st, v := vm.PromiseResult(p); st != PromiseRejected || ToString(v) != "body" {
					t.Fatalf("cell did not reject as expected: %v, %s", st, ToString(v))
				}
			}
			if got, err := evalJSON(t, vm, "log"); err != nil || got != want {
				t.Fatalf("got %s, %v; want %s", got, err, want)
			}
		})
	}
}

func TestDisposableStack(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	got, err := evalJSON(t, vm, `
		const log = [], s = new DisposableStack();
		const r = {[Symbol.dispose]() { log.push(this === r) }};
		const results = [s.disposed, s.use(r) === r, s.use(null), s.adopt(42, function (x) { log.push(this === undefined, x) }),
			s.defer(function () { log.push(this === undefined, 'defer'); moved.dispose(); }) === undefined];
		const moved = s.move();
		results.push(s.disposed, moved.disposed, moved instanceof DisposableStack, moved[Symbol.dispose] === moved.dispose);
		s.dispose(); moved[Symbol.dispose](); moved.dispose();
		results.push(moved.disposed);
		for (const f of [() => moved.use(null), () => moved.move(), () => DisposableStack(),
			() => DisposableStack.prototype.disposed, () => { moved.disposed = false; }, () => new DisposableStack().use(1),
			() => new DisposableStack().use({[Symbol.dispose]: 0}), () => new DisposableStack().adopt(1, null)]) {
			try { f(); log.push('bad') } catch (e) { log.push(e.name) }
		}
		[results, log]
	`)
	want := `[[false,true,null,42,true,true,false,true,true,true],[true,"defer",true,42,true,"ReferenceError","ReferenceError","TypeError","TypeError","TypeError","TypeError","TypeError","TypeError"]]`
	if err != nil || got != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
	got, err = evalJSON(t, vm, `
		const s = new DisposableStack();
		s.defer(() => { throw 'first' }); s.defer(() => { throw 'second' });
		try { s.dispose(); } catch (e) {
			const custom = new SuppressedError(1, 2, 'custom');
			return [s.disposed, e.error, e.suppressed, Object.keys(e), custom.error, custom.suppressed, custom.message];
		}
	`)
	want = `[true,"first","second",[],1,2,"custom"]`
	if err != nil || got != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
}

func TestSymbolDisposeKey(t *testing.T) {
	t.Parallel()
	got, err := evalJSON(t, New(Options{}), `
		const a = Symbol('Symbol.dispose'), b = Symbol('Symbol.dispose'), key = Symbol.dispose;
		const o = {a: 0, [a]: 1, [b]: 2, [key]: 3};
		const copy = {...{x: 4}, ...o};
		[typeof key, key.description, Symbol().description === undefined, String(key), a === b, a === key,
			copy[a], copy[b], copy[key], Object.keys(copy), Object.getOwnPropertyDescriptor(Symbol, 'dispose').writable]
	`)
	want := `["symbol","Symbol.dispose",true,"Symbol(Symbol.dispose)",false,false,1,2,3,["x","a"],false]`
	if err != nil || got != want {
		t.Fatalf("got %s, %v; want %s", got, err, want)
	}
}
