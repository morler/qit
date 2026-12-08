package jsvm

import "testing"

func TestSteps(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	t.Cleanup(vm.Close)
	if got := vm.Steps(); got != 0 {
		t.Fatalf("new VM: Steps = %d, want 0", got)
	}
	for _, test := range []struct {
		src  string
		want uint64
	}{
		{"let i = 0; while (i++ < 3) { continue }", 4},
		{"do {} while (false)", 2},
		{"for (let j = 0; j < 3; j++) { if (j === 1) break }", 2},
		{"for (const x of [0, 1]) {}", 3},
		{"for (const k in {a: 1, b: 2}) {}", 3},
		{"function f() {} f(); Math.abs(-1); new Object()", 4},
	} {
		for range 2 {
			before := vm.Steps()
			if _, err := vm.RunCell("cell.js", test.src); err != nil {
				t.Fatal(err)
			}
			if got := vm.Steps() - before; got != test.want {
				t.Errorf("%s: Steps delta = %d, want %d", test.src, got, test.want)
			}
		}
	}
	before := vm.Steps()
	if _, err := vm.RunCell("cell.js", "await 0; for (let j = 0; j < 2; j++) {}"); err != nil {
		t.Fatal(err)
	}
	if got := vm.Steps() - before; got != 1 {
		t.Fatalf("before await resumes: Steps delta = %d, want 1", got)
	}
	if err := vm.RunJobs(); err != nil {
		t.Fatal(err)
	}
	if got := vm.Steps() - before; got != 4 {
		t.Fatalf("after await resumes: Steps delta = %d, want 4", got)
	}
	vm.Interrupt()
	if _, err := vm.RunCell("cell.js", "0"); err != ErrInterrupted {
		t.Fatalf("interrupted entry: got %v, want ErrInterrupted", err)
	}
	vm.ClearInterrupt()
	if got := vm.Steps() - before; got != 4 {
		t.Fatalf("after interrupted entry and clear: Steps delta = %d, want 4", got)
	}
}

func TestInterruptBetweenJobs(t *testing.T) {
	t.Parallel()
	vm := New(Options{})
	t.Cleanup(vm.Close)
	ran := false
	vm.enqueue(job{fn: vm.Interrupt})
	vm.enqueue(job{fn: func() { ran = true }})
	if err := vm.RunJobs(); err != ErrInterrupted || ran || vm.Steps() != 1 || vm.PendingJobs() != 1 {
		t.Fatalf("first drain: err = %v, ran = %t, Steps = %d, pending = %d", err, ran, vm.Steps(), vm.PendingJobs())
	}
	vm.ClearInterrupt()
	if err := vm.RunJobs(); err != nil || !ran || vm.Steps() != 2 || vm.PendingJobs() != 0 {
		t.Fatalf("second drain: err = %v, ran = %t, Steps = %d, pending = %d", err, ran, vm.Steps(), vm.PendingJobs())
	}
}

func TestInterruptBetweenEvaluations(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, src string }{
		{"statements", "try { stop(); ran = true } catch (e) { ran = true }"},
		{"cell result", "stop(); ran = true"},
		{"comma expression", "(stop(), ran = true)"},
		{"array literal", "[stop(), ran = true]"},
		{"switch cases", "switch (1) { case stop(): break; case (ran = true): break }"},
		{"argument list", "Math.max(stop(), ran = true)"},
		{"native dispatch", "mark(stop())"},
		{"cell exit", "stop()"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			vm := New(Options{})
			t.Cleanup(vm.Close)
			vm.SetFunc("stop", func(vm *VM, _ []Value) (Value, error) {
				vm.Interrupt()
				return Number(0), nil
			})
			vm.SetFunc("mark", func(vm *VM, _ []Value) (Value, error) {
				vm.Set("ran", Bool(true))
				return Undefined(), nil
			})
			vm.Set("ran", Bool(false))
			if _, err := vm.RunCell("cell.js", test.src); err != ErrInterrupted {
				t.Fatalf("got %v, want ErrInterrupted", err)
			}
			vm.ClearInterrupt()
			if got := ToString(vm.Get("ran")); got != "false" {
				t.Errorf("evaluation continued after interrupt: ran = %s", got)
			}
		})
	}
}
