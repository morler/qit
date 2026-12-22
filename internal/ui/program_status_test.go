package ui

import (
	"os"
	"testing"
	"testing/synctest"
)

func TestProbeProgramStatus(t *testing.T) {
	t.Parallel()
	const da = "\x1b[?62;22c"
	for _, tc := range []struct {
		name   string
		chunks []string
		want   bool
	}{
		{"split ST", []string{"\x1b]75", "01;?\x1b", "\\" + da}, true},
		{"extended BEL", []string{"\x1b]7501;?:states=idle,working\a" + da}, true},
		{"unsupported", []string{da}, false},
		{"DA first", []string{da + programStatusQuery}, false},
		{"no reply", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				out, err := os.CreateTemp(t.TempDir(), "probe")
				if err != nil {
					t.Fatal(err)
				}
				defer out.Close()
				term := &Terminal{out: out, raw: make(chan []byte, 8), Keys: make(chan Key, 8), synced: make(chan struct{}, 1)}
				defer close(term.raw)
				go term.decodeLoop()
				result := make(chan bool, 1)
				go func() { result <- term.ProbeProgramStatus() }()
				synctest.Wait()
				for _, chunk := range tc.chunks {
					term.raw <- []byte(chunk)
				}
				term.raw <- []byte("x")
				if key := <-term.Keys; key.Kind != KeyRune || key.Rune != 'x' {
					t.Fatalf("first key = %+v, want x", key)
				}
				if got := <-result; got != tc.want {
					t.Errorf("supported = %v, want %v", got, tc.want)
				}
				const query = programStatusQuery + "\x1b[c"
				got := make([]byte, len(query))
				if _, err := out.ReadAt(got, 0); err != nil {
					t.Fatal(err)
				}
				if string(got) != query {
					t.Errorf("query %q, want %q", got, query)
				}
			})
		})
	}
}

func TestPrinterProgramStatus(t *testing.T) {
	t.Parallel()
	p, out := testPrinter(t, true)
	p.ReportProgramStatus(ProgramWorking)
	p.EnableProgramStatus()
	p.ReportProgramStatus(ProgramWorking)
	p.ReportProgramStatus(ProgramDone)
	p.ReportProgramStatus(ProgramError)
	p.ReportProgramStatus(ProgramClear)
	p.ReportProgramStatus(ProgramDone)
	want := "\x1b]7501;state=idle:id=qit:app=qit\x1b\\" +
		"\x1b]7501;state=working:id=qit:app=qit\x1b\\" +
		"\x1b]7501;state=done:id=qit:app=qit\x1b\\" +
		"\x1b]7501;state=error:id=qit:app=qit\x1b\\" +
		"\x1b]7501;state=clear:id=qit\x1b\\"
	if got := out(); got != want {
		t.Errorf("output %q, want %q", got, want)
	}
	plain, plainOut := testPrinter(t, false)
	plain.EnableProgramStatus()
	plain.ReportProgramStatus(ProgramWorking)
	if got := plainOut(); got != "" {
		t.Errorf("non-TTY output %q", got)
	}
}
