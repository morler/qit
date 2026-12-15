package main

import "testing"

func TestGlobalize(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"const", "const x = 1", "var x = 1"},
		{"let destructure", "let {a} = b", "var {a} = b"},
		{"class", "class Foo {}", "var Foo = class Foo {}"},
		{"line comment", "// const x = 1\nconst y = 2", "// const x = 1\nvar y = 2"},
		{"block comment", "/* const x */ const y = 2", "/* const x */ var y = 2"},
		{"string", "\"const x\"\nconst y = 2", "\"const x\"\nvar y = 2"},
		{"division", "const a = b / c\nconst d = 1", "var a = b / c\nvar d = 1"},
		{"regex", "const r = /a\\/b[/]/g\nconst x = 1", "var r = /a\\/b[/]/g\nvar x = 1"},
		{"regex after return", "return /const x/g", "return /const x/g"},
		{"template keeps depth", "`${const x}`", "`${const x}`"},
		{"const before template", "const t = `${x}`", "var t = `${x}`"},
		{"nested template keeps depth", "`a${`b${const x}`}c`", "`a${`b${const x}`}c`"},
		{"property", "obj.const = 1", "obj.const = 1"},
		{"member", "const a = b.const", "var a = b.const"},
	}
	for _, c := range cases {
		if got := globalize(c.in); got != c.want {
			t.Errorf("%s: globalize(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}
