package orchestration

import (
	"flag"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/luthersystems/elps/lisp"
	"github.com/luthersystems/elps/parser"
)

var elpsLoadProbe = flag.Bool("elps-load-probe", false, "run fixed ELPS loader probes inside process isolation")

type probeLibrary struct{ calls int }

func (p *probeLibrary) LoadSource(_ lisp.SourceContext, loc string) (string, string, []byte, error) {
	p.calls++
	if loc != "probe.lisp" {
		return "", "", nil, fmt.Errorf("unknown synthetic source: %s", loc)
	}
	return loc, loc, []byte("(+ 19 23)"), nil
}

func probeMinimalSession(t *testing.T) *Session {
	t.Helper()
	env := lisp.NewEnv(nil)
	env.Runtime.Reader = parser.NewReader()
	if err := lisp.GoError(lisp.WithMaxSteps(10000)(env)); err != nil {
		t.Fatal(err)
	}
	registry := env.Runtime.Registry
	registry.DefinePackage(lisp.DefaultLangPackage)
	registry.Lang = lisp.DefaultLangPackage
	if err := lisp.GoError(env.InPackage(lisp.Symbol(lisp.DefaultLangPackage))); err != nil {
		t.Fatal(err)
	}
	pick := func(defs []lisp.LBuiltinDef, names ...string) []lisp.LBuiltinDef {
		var out []lisp.LBuiltinDef
		for _, def := range defs {
			if slices.Contains(names, def.Name()) {
				out = append(out, def)
			}
		}
		if len(out) != len(names) {
			t.Fatalf("missing or duplicated definitions for %v", names)
		}
		return out
	}
	env.AddBuiltins(true, pick(lisp.DefaultBuiltins(), "+", "set", "to-bytes", "funcall")...)
	env.AddSpecialOps(true, pick(lisp.DefaultSpecialOps(), "quote", "lambda")...)
	registry.DefinePackage(lisp.DefaultUserPackage)
	if err := lisp.GoError(env.InPackage(lisp.Symbol(lisp.DefaultUserPackage))); err != nil {
		t.Fatal(err)
	}
	if err := lisp.GoError(env.UsePackage(lisp.Symbol(lisp.DefaultLangPackage))); err != nil {
		t.Fatal(err)
	}
	return &Session{env: env}
}

func TestELPSLoadSurface(t *testing.T) {
	if !*elpsLoadProbe {
		t.Skip("run with sandbox-check.sh --elps")
	}
	base := newSession(t, 10000)
	if base.env.Runtime.Library != nil {
		t.Fatal("default adapter must not mount a source library")
	}
	if err := evalErr(t, base, t.Context(), "(load-file \"probe.lisp\")"); !strings.Contains(err.Error(), "no source library") {
		t.Fatal(err)
	}
	lib := &probeLibrary{}
	base.env.Runtime.Library = lib
	minimal := probeMinimalSession(t)
	mustInt(t, eval(t, minimal, "(funcall (lambda (x) (+ x 1)) 41)"), 42)
	for _, probe := range []struct{ name, arg string }{
		{"eval", "'(+ 19 23)"},
		{"load-string", "\"(+ 19 23)\""},
		{"load-bytes", "(to-bytes \"(+ 19 23)\")"},
		{"load-file", "\"probe.lisp\""},
	} {
		t.Run(probe.name, func(t *testing.T) {
			for _, name := range []string{probe.name, "lisp:" + probe.name} {
				for _, src := range []string{
					fmt.Sprintf("(%s %s)", name, probe.arg),
					fmt.Sprintf("(funcall %s %s)", name, probe.arg),
					fmt.Sprintf("(set 'probe-alias %s)", name),
				} {
					v := eval(t, base, src)
					if strings.HasPrefix(src, "(set ") {
						v = eval(t, base, fmt.Sprintf("(probe-alias %s)", probe.arg))
					}
					mustInt(t, v, 42)
					if err := evalErr(t, minimal, t.Context(), src); !strings.Contains(err.Error(), "unbound symbol") {
						t.Fatalf("%s: expected missing binding, got %v", src, err)
					}
				}
			}
		})
	}
	if lib.calls != 6 {
		t.Fatalf("synthetic source loads = %d, want 6", lib.calls)
	}
	for _, name := range []string{"load", "load-module"} {
		if err := evalErr(t, base, t.Context(), fmt.Sprintf("(lisp:%s \"probe.lisp\")", name)); !strings.Contains(err.Error(), "unbound symbol") {
			t.Fatal(err)
		}
	}
	eval(t, base, "(in-package 'probe-pkg) (lisp:use-package 'lisp) (export 'probe-member) (set 'probe-member 42)")
	eval(t, base, "(use-package 'probe-pkg)")
	mustInt(t, eval(t, base, "probe-member"), 42)
	for _, name := range []string{"use-package", "in-package", "export"} {
		for _, qualifier := range []string{"", "lisp:"} {
			if err := evalErr(t, minimal, t.Context(), qualifier+name); !strings.Contains(err.Error(), "unbound symbol") {
				t.Fatal(err)
			}
		}
	}
}

func TestELPSRetainedCellValues(t *testing.T) {
	const cells, size, limit = 16, 64 << 10, 96 << 10
	s := newSession(t, 10000)
	if err := lisp.GoError(lisp.WithMaxAlloc(limit)(s.env)); err != nil {
		t.Fatal(err)
	}
	if err := evalErr(t, s, t.Context(), fmt.Sprintf("(concat 'string %[1]q %[1]q)", strings.Repeat("a", size))); !strings.Contains(err.Error(), "allocation") {
		t.Fatalf("expected allocation error, got %v", err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range cells {
		half := strings.Repeat(string(rune('a'+i)), size/2)
		eval(t, s, fmt.Sprintf("(set 'probe-value-%d (concat 'string %[2]q %[2]q))", i, half))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	for i := range cells {
		v := eval(t, s, fmt.Sprintf("probe-value-%d", i))
		want := strings.Repeat(string(rune('a'+i)), size)
		if v.Type != lisp.LString || v.Str != want {
			t.Fatalf("cell %d did not retain its payload", i)
		}
	}
	t.Logf("single allocation limit=%d bytes, retained payload=%d bytes, process heap delta after GC=%d bytes", limit, cells*size, int64(after.HeapAlloc)-int64(before.HeapAlloc))
}
