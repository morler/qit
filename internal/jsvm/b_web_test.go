package jsvm

import (
	"errors"
	"testing"
)

func TestBase64(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	for _, tc := range []struct{ src, want string }{
		{
			`[atob(''), btoa(''), atob(' Y \tW\rJ\nj\f '), atob(' \t\n')]`,
			`["","","abc",""]`,
		},
		{
			`[atob('YQ=='), atob('YQ'), atob('YR=='), atob('YWI'), atob('YWI=')]`,
			`["a","a","a","ab","ab"]`,
		},
		{
			`[btoa(123), btoa(undefined), atob({toString: () => 'MTIz'})]`,
			`["MTIz","dW5kZWZpbmVk","123"]`,
		},
		{
			`const s = Array.from({length: 256}, (_, i) => String.fromCharCode(i)).join(''); [atob(btoa(s)) === s, btoa('\x00\x7f\xff'), atob('AH//').charCodeAt(2)]`,
			`[true,"AH//",255]`,
		},
	} {
		if got, err := evalJSON(t, vm, tc.src); err != nil || got != tc.want {
			t.Errorf("%s = %s (%v), want %s", tc.src, got, err, tc.want)
		}
	}
}

func TestWebGlobalErrors(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	for _, src := range []string{
		`atob('A')`, `atob('YQ=')`, `atob('YQ===')`, `atob('=AAA')`, `atob('YQ==AAAA')`,
		`atob('-_==')`, `atob('YQ\x00==')`, `atob('YQ\v==')`, `atob('YQ\u00a0==')`,
		`btoa('\u0100')`, `btoa('😀')`, `btoa('\ud800')`,
	} {
		_, err := vm.RunCell("cell.js", src)
		var exc *Exception
		if !errors.As(err, &exc) || exc.Name != "InvalidCharacterError" || exc.Message == "" || exc.Line != 1 {
			t.Errorf("%s: want a located InvalidCharacterError, got %v", src, err)
		}
	}
	for _, src := range []string{"atob()", "btoa()", "btoa(Symbol())", "DOMException()", "queueMicrotask()", "queueMicrotask({})"} {
		_, err := vm.RunCell("cell.js", src)
		var exc *Exception
		if !errors.As(err, &exc) || exc.Name != "TypeError" {
			t.Errorf("%s: want TypeError, got %v", src, err)
		}
	}
}

func TestDOMException(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	src := `
		const e = new DOMException('denied', 'SecurityError');
		const def = new DOMException();
		let bad;
		try { atob('Y!') } catch (e) { bad = e }
		[e.name, e.message, String(e), e instanceof Error, e instanceof DOMException,
		 def.name, def.message, bad.name, bad instanceof DOMException, bad instanceof Error]
	`
	want := `["SecurityError","denied","SecurityError: denied",true,true,"Error","","InvalidCharacterError",true,true]`
	if got, err := evalJSON(t, vm, src); err != nil || got != want {
		t.Errorf("got %s (%v), want %s", got, err, want)
	}
}

func TestPerformanceNow(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	if _, err := vm.RunCell("cell.js", "const start = performance.now(); let later; queueMicrotask(() => { later = performance.now() })"); err != nil {
		t.Fatal(err)
	}
	if err := vm.RunJobs(); err != nil {
		t.Fatal(err)
	}
	src := "Number.isFinite(start) && Number.isFinite(later) && start >= 0 && later >= start && performance.now() >= later"
	if got, err := evalJSON(t, vm, src); err != nil || got != "true" {
		t.Errorf("want finite, nondecreasing readings across cells and jobs, got %s (%v)", got, err)
	}
}
