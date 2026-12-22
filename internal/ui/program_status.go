package ui

import (
	"bytes"
	"time"
)

const (
	statusProbing = iota + 1
	statusSupported
	statusUnsupported
)

const programStatusQuery = "\x1b]7501;?\x1b\\"

func (t *Terminal) ProbeProgramStatus() bool {
	select {
	case <-t.synced:
	default:
	}
	t.statusProbe.Store(statusProbing)
	if _, err := t.out.WriteString(programStatusQuery + "\x1b[c"); err == nil {
		select {
		case <-t.synced:
		case <-time.After(150 * time.Millisecond):
		}
	}
	return t.statusProbe.Swap(statusUnsupported) == statusSupported
}

func decodeProgramStatus(b []byte) (Key, int) {
	const prefix = "\x1b]7501;?"
	if len(b) < len(prefix) && bytes.HasPrefix([]byte(prefix), b) {
		return Key{}, 0
	}
	if !bytes.HasPrefix(b, []byte(prefix)) {
		return Key{Kind: -1}, 2
	}
	if len(b) > len(prefix) && b[len(prefix)] != ':' && b[len(prefix)] != '\a' && b[len(prefix)] != '\x1b' {
		return Key{Kind: -1}, 2
	}
	for i := len(prefix); i < len(b) && i < 4096; i++ {
		switch b[i] {
		case '\x07':
			return Key{Kind: keyProgramStatus}, i + 1
		case '\x1b':
			if i+1 == len(b) {
				break
			}
			if b[i+1] == '\\' && i+2 <= 4096 {
				return Key{Kind: keyProgramStatus}, i + 2
			}
			return Key{Kind: -1}, i
		}
	}
	if len(b) >= 4096 {
		return Key{Kind: -1}, 4096
	}
	return Key{}, 0
}

type ProgramStatus uint8

const (
	ProgramIdle ProgramStatus = iota
	ProgramWorking
	ProgramDone
	ProgramError
	ProgramClear
)

func (p *Printer) EnableProgramStatus() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.programStatus = p.TTY
	if p.programStatus {
		p.writeProgramStatus(ProgramIdle)
	}
}

func (p *Printer) ReportProgramStatus(state ProgramStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.programStatus || state > ProgramClear {
		return
	}
	p.writeProgramStatus(state)
	if state == ProgramClear {
		p.programStatus = false
	}
}

func (p *Printer) writeProgramStatus(state ProgramStatus) {
	payload := [...]string{"idle:id=qit:app=qit", "working:id=qit:app=qit", "done:id=qit:app=qit", "error:id=qit:app=qit", "clear:id=qit"}[state]
	_, _ = p.out.WriteString("\x1b]7501;state=" + payload + "\x1b\\")
}
