package jsvm

import (
	"errors"
	"strings"
	"testing"
)

func evalTypeCell(t *testing.T, src string) (string, error) {
	t.Helper()
	vm := New(Options{TypeAnnotations: true})
	defer vm.Close()
	v, err := vm.RunCell("cell.js", src)
	if err != nil {
		return "", err
	}
	if err := vm.RunJobs(); err != nil {
		return "", err
	}
	state, v := vm.PromiseResult(v)
	if state != PromiseFulfilled {
		t.Fatalf("%q: top-level await returned promise state %v", src, state)
	}
	if v.Kind() == KindUndefined {
		return "undefined", nil
	}
	return vm.JSONStringify(v)
}

func TestTypeEraseGrammar(t *testing.T) {
	t.Parallel()
	cases := []struct{ src, want string }{
		{
			"interface Base<T> { value: T }\n" +
				"type Project<T> = { -readonly [K in keyof T as `get${Capitalize<K & string>}`]-?: T[K] extends infer U ? U : never };\n" +
				"interface Derived<T> extends Base<T> { [k: string]: T; read<R>(x: R): R; }\n" +
				"const result: Project<Derived<number>> & {done: boolean} = {done: true}; result.done",
			"true",
		},
		{`type Data = readonly [head: number, tail?: string, ...rest: boolean[]]; const data: Data = [7]; data[0]`, "7"},
		{`let v: typeof import("ignored").Example; v = 2; v`, "2"},
		{`type New = abstract new <T>(x: T) => { value: T }; 1`, "1"},
		{`function isNum(v: unknown): v is number { return typeof v === "number" } isNum(1)`, "true"},
		{`function assert(v: unknown): asserts v {} assert(1); typeof v`, `"undefined"`},
		{`const o = { id<T>(v: T): T { return v } }; o.id?.<number>(5)`, "5"},
		{`const m = new Map<string, number>(); m.set("x", 9); m.get("x")`, "9"},
		{`const f = async <T>(x: T): Promise<T> => x; await f<number>(2)`, "2"},
		{`const v = <number>({n: 7})!.n; v`, "7"},
		{`declare function id<T>(v: T): T; declare const x: number; [typeof id, typeof x]`, `["undefined","undefined"]`},
		{`42; interface Foo {} type X = number;`, "42"},
		{`let n = 0; type Shape = { [(n++, /x/.source)]: number }; n`, "0"},
		{`type Guard = (v: unknown) => v is number; type Assert = (v: unknown) => asserts v; 1`, "1"},
		{`function f(this: { x: number }, y: number) { return this.x + y } f.call({x: 2}, 3)`, "5"},
		{`let x!: number; x = 7; x`, "7"},
		{"let x\n!x", "true"},
	}
	for _, c := range cases {
		got, err := evalTypeCell(t, c.src)
		if err != nil || got != c.want {
			t.Errorf("%q: got %q with error %v, want %q", c.src, got, err, c.want)
		}
	}
}

func TestTypeEraseExpressions(t *testing.T) {
	t.Parallel()
	cases := []struct{ src, want string }{
		{"const x: number = 5; x", "5"},
		{"let s: string = \"a\"; s + \"b\"", "\"ab\""},
		{"function f(a: number, b: string): string { return b + String(a) }; f(1, \"x\")", "\"x1\""},
		{"const id = <T>(x: T): T => x; id(42)", "42"},
		{"const add = (a: number, b: number): number => a + b; add(1, 2)", "3"},
		{"let x = 5; const y: number = x < 3 ? 1 : 2; y", "2"},
		{"const f = (x?: number) => x ?? 0; [f(), f(3)]", "[0,3]"},
		{"interface Point { x: number; y: number }\n const p: Point = {x: 1, y: 2}; p.x + p.y", "3"},
		{"type Alias = string; const s: Alias = \"ok\"; s", "\"ok\""},
		{"type Union = string | number; const u: Union = 5; u", "5"},
		{"function f<T>(x: T): T { return x }; f(\"s\")", "\"s\""},
		{"function f<T, U>(a: T, b: U): [T, U] { return [a, b] }; f(1, \"x\")", "[1,\"x\"]"},
		{"function f(a: number[] = [1, 2]): number { return a.length }; f()", "2"},
		{"function f({a, b}: {a: number, b: number}): number { return a + b }; f({a: 1, b: 2})", "3"},
		{"function f(...rest: number[]): number { return rest.length }; f(1, 2, 3)", "3"},
		{"function f(x: string | number): string { return typeof x }; [f(\"a\"), f(1)]", "[\"string\",\"number\"]"},
		{"function f(x: {a?: string}): string { return x.a ?? \"-\" }; f({})", "\"-\""},
		{"function f(x: Array<number>): number { return x.length }; f([1,2,3])", "3"},
		{"function f(x: ReadonlyArray<string>): number { return x.length }; f([\"a\"])", "1"},
		{"function f(): void { }; f()", "undefined"},
		{"function f(x: unknown): string { return typeof x }; f(1)", "\"number\""},
		{"function f(x: object): string { return typeof x }; f({})", "\"object\""},
		{"const t = (x: string): string => x.trim(); t(\" a \")", "\"a\""},
		{"const f = function (x: number): number { return x * 2 }; f(4)", "8"},
		{"const f = async function (x: number): Promise<number> { return x }; await f(1)", "1"},
		{"const f = async (x: number): Promise<number> => x; await f(1)", "1"},
		{"const x = (5 as number) + 1; x", "6"},
		{"const x = \"a\" satisfies string; x", "\"a\""},
		{"function f(x: any) { return x }; f(1) + f(\"a\")", "\"1a\""},
		{"function f(x: string = \"d\"): string { return x }; [f(), f(\"a\")]", "[\"d\",\"a\"]"},
		{"function f(x: number = 1 + 2): number { return x }; f()", "3"},
		{"const f = (x: number, y: number = x * 2) => y; f(2)", "4"},
		{"function f<T>(x: T[]): T { return x[0] }; f([1, 2])", "1"},
		{"function f(x: Map<string, number>): number { return x.size }; f(new Map())", "0"},
		{"function f(x: Promise<number>): Promise<number> { return x }; await f(Promise.resolve(1))", "1"},
		{"function f(x: \"a\" | \"b\"): string { return x }; f(\"a\")", "\"a\""},
		{"function f(x: 5): number { return x }; f(5)", "5"},
		{"function f(x: true): boolean { return x }; f(true)", "true"},
		{"function f(x: null): string { return String(x) }; f(null)", "\"null\""},
		{"function f(x: undefined): string { return String(x) }; f(undefined)", `"undefined"`},
		{"function f(x: number[]): number[] { return x }; f([1])", "[1]"},
		{"function f(x: [number, string]): string { return x[1] }; f([1, \"a\"])", "\"a\""},
		{"function f(x: [number, ...string[]]): number { return x.length }; f([1, \"a\", \"b\"])", "3"},
		{"function f(x: number | null): string { return x === null ? \"n\" : \"v\" }; [f(null), f(1)]", "[\"n\",\"v\"]"},
		{"function f(x: (string | number)[]): string { return String(x.length) }; f([1])", `"1"`},
		{"function f(x: () => void): void { x() }; f(() => {})", "undefined"},
		{"function f(cb: (x: number) => number): number { return cb(1) }; f(x => x + 1)", "2"},
		{"function f(x: string[]): string[] { return x.map(s => s.trim()) }; f([\" a \"])", "[\"a\"]"},
		{"const f = <T,>(x: T) => x; f(1)", "1"},
		{"declare const x: number; 1", "1"},
		{"let x: number; x = 5; x", "5"},
		{"let x: number | undefined; x = 5; x", "5"},
		{"const [a, b]: [number, number] = [1, 2]; a + b", "3"},
		{"const {x, y}: {x: number, y: number} = {x: 1, y: 2}; x + y", "3"},
		{"const {x: {a}}: {x: {a: number}} = {x: {a: 5}}; a", "5"},
		{"for (let i: number = 0; i < 2; i++) {} ; 1", "1"},
		{"let s = 0; for (const x: number of [1, 2]) s += x; s", "3"},
		{"let s = \"\"; for (const k: string in {a: 1}) s += k; s", "\"a\""},
		{"function f(e: unknown): string { try { throw 1 } catch (e: unknown) { return \"caught\" } }; f(1)", "\"caught\""},
		{"const o: {a: number} = {a: 1}; o.a", "1"},
		{"const o = {a: 1} as const; o.a", "1"},
		{"function f(x: number): number { return x }\n interface Cfg { n: number }\n type Handler = (x: number) => number;\n const h: Handler = f;\n h(1)", "1"},
		{"function f(x: number) { return x }\n f<number>(1)", "1"},
		{"const a = [1, 2].map((x: number): number => x * 2); a", "[2,4]"},
		{"function f(x: number): number { return x }\n const y = f(5 as number); y", "5"},
		{"function f(x?: number): number { return x ?? -1 }; [f(), f(2)]", "[-1,2]"},
		{"function f(x: number = 0): number { return x }; f()", "0"},
		{"function f(a: number, b?: string): string { return a + (b ?? \"\") }; f(1)", `"1"`},
		{"type Rec = { name: string; age?: number };\n function f(r: Rec): string { return r.name }; f({name: \"x\"})", `"x"`},
		{"function f(x: number): number { return x }\n const g: (x: number) => number = f; g(2)", "2"},
		{"function f(x: string): string { return x }\n f satisfies (x: string) => string; \"ok\"", "\"ok\""},
		{"const x = 1; const y = x as unknown as number; y", "1"},
		{"function f<T extends object>(x: T): T { return x }; f({a: 1})", "{\"a\":1}"},
		{"function f<T extends string | number>(x: T): T { return x }; f(\"s\")", "\"s\""},
		{"function f(x: number, y?: number): number { return y ?? x }; [f(1), f(1, 2)]", "[1,2]"},
		{"function f(x: number): number { return x }\n const arr: number[] = [f(1), f(2)]; arr", "[1,2]"},
		{"function f(x: number): number { return x }\n const o = { v: f(1) }; o.v", "1"},
	}
	for _, c := range cases {
		got, err := evalTypeCell(t, c.src)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.src, got, c.want)
		}
	}
}

func TestTypeEraseAmbiguity(t *testing.T) {
	t.Parallel()
	cases := []struct{ src, want string }{
		{"let a = 1, b = 2, c = 3; a < b > c", "false"},
		{`let a = 1, b = 2; [a < b >= 1, a << b, a < b > +0, (a < b) > /x/.test("x")]`, "[true,4,true,false]"},
		{`const f = (x) => x + 1; [f<Array<Array<number>>>(6), f<number> === f, f<number>(/x/.test("x") ? 1 : 0)]`, "[7,true,2]"},
		{`const b = 5; [true ? b : c => c, (false ? (b) : (c) => c + 1)(6)]`, "[5,7]"},
		{`const f = true ? (b): number => /[):]/.test(b) ? 7 : 6 : () => 0; f(":")`, "7"},
		{`const f = true ? (b: number): number => { return b / 2 } : () => 0; f(8)`, "4"},
		{`const b = 5; (false ? (b) : (c: number): number => c + 1)(6)`, "7"},
		{"const f = true ? (x): string => `value: ${x}` : () => \"\"; f(7)", `"value: 7"`},
		{`const interface = 1, type = 2, declare = 3, namespace = 4, as = 5; [interface + type, declare in {}, namespace + as]`, "[3,false,9]"},
		{`const namespace = 4, declare = 5; namespace as number; declare satisfies number`, "5"},
		{"let x = 1, as = 2; x\nas + 3", "5"},
		{"type A = number\n[7, 8][0]", "7"},
		{"function f(x) { return x }; f(1) < 2 > 0", "true"},
		{"let x = 1; x < 2 ? \"a\" : \"b\"", `"a"`},
		{"const f = (x) => x; (f(1) as number) + 1", "2"},
		{"let a = {x: 1}; a.x < 2 ? \"y\" : \"n\"", `"y"`},
		{"function f<T>(x: T): T { return x }; f<Number>(5)", "5"},
		{"const o = {}; o[\"a\"]", "undefined"},
		{"let x = 5; const y = x as number; y", "5"},
		{"const arr = [1, 2, 3]; arr.filter((x: number) => x > 1)", "[2,3]"},
		{"function f(x: number): number { return x }\n const g = f; g(1)", "1"},
	}
	for _, c := range cases {
		got, err := evalTypeCell(t, c.src)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.src, got, c.want)
		}
	}
}

func TestTypeEraseOff(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	for _, src := range []string{
		"const x: number = 5",
		"function f(a: number) { return a }",
		"interface X { a: number }",
	} {
		_, err := vm.RunCell("cell.js", src)
		var ex *Exception
		if !errors.As(err, &ex) || ex.Name != "SyntaxError" {
			t.Errorf("%q: got %v, want SyntaxError with typeErase off", src, err)
		}
	}
}

func TestTypeEraseErrors(t *testing.T) {
	t.Parallel()
	cases := []struct{ src, msg string }{
		{"const x: = 5", "Unexpected"},
		{"function f(: number) {}", "Unexpected"},
		{"const x: < >", "Unexpected"},
		{"type Nested = " + strings.Repeat("(", maxNesting) + "number" + strings.Repeat(")", maxNesting), "too deeply nested"},
		{"interface Shape { x: }", "Unexpected"},
		{"const n = 1 satisfies const", "Unexpected"},
	}
	for _, c := range cases {
		vm := New(Options{TypeAnnotations: true})
		_, err := vm.RunCell("cell.js", c.src)
		var ex *Exception
		if !errors.As(err, &ex) || ex.Name != "SyntaxError" || !strings.Contains(ex.Message, c.msg) {
			t.Errorf("%q: got %v, want error containing %q", c.src, err, c.msg)
		}
	}
}

func TestTypeEraseValueLevelUnsupported(t *testing.T) {
	t.Parallel()
	vm := New(Options{TypeAnnotations: true})
	for _, src := range []string{
		"enum E { A }",
		"namespace N { }",
		"class A {}",
		"import x from 'y'",
	} {
		_, err := vm.RunCell("cell.js", src)
		var ex *Exception
		if !errors.As(err, &ex) || ex.Name != "SyntaxError" {
			t.Errorf("%q: got %v, want SyntaxError", src, err)
		}
	}
}
