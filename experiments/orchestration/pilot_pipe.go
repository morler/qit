package orchestration

import (
	"bufio"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os/exec"
	"time"
)

type pilotPipe struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	output  *bufio.Scanner
	waited  bool
	cancel  context.CancelFunc
	timeout time.Duration
}

func openPilotPipe(ctx context.Context, sample drySample) (*pilotPipe, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd, err := pilotCommand(ctx, sample)
	if err != nil {
		cancel()
		return nil, err
	}
	return startPilotPipe(ctx, cancel, cmd)
}

func startPilotPipe(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd) (*pilotPipe, error) {
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	scan := bufio.NewScanner(output)
	scan.Buffer(make([]byte, 4096), dryWireLimit)
	scan.Split(dryLogLine)
	context.AfterFunc(ctx, func() {
		input.Close()
		output.Close()
	})
	pipe := &pilotPipe{cmd: cmd, input: input, output: scan, cancel: cancel, timeout: dryWorkerTimeout}
	var ready string
	if err := pipe.exchange(nil, &ready); err != nil || ready != "ready" {
		pipe.close()
		if err == nil {
			err = errors.New("invalid pilot worker handshake")
		}
		return nil, err
	}
	return pipe, nil
}

func (p *pilotPipe) close() {
	p.cancel()
	p.input.Close()
	if !p.waited {
		_ = p.cmd.Wait()
	}
}

func (p *pilotPipe) finish() error {
	return p.timed(func() error {
		if err := p.input.Close(); err != nil {
			return err
		}
		if p.output.Scan() {
			return errors.New("unexpected pilot worker record")
		}
		if err := p.output.Err(); err != nil {
			return err
		}
		p.waited = true
		return p.cmd.Wait()
	})
}

func (p *pilotPipe) exchange(source *string, reply any) error {
	return p.timed(func() error { return p.transfer(source, reply) })
}

func (p *pilotPipe) timed(op func() error) error {
	expired := make(chan struct{})
	timer := time.AfterFunc(p.timeout, func() { p.cancel(); close(expired) })
	err := op()
	if !timer.Stop() {
		<-expired
		return context.DeadlineExceeded
	}
	return err
}

func (p *pilotPipe) transfer(source *string, reply any) error {
	if source != nil {
		if err := json.NewEncoder(p.input).Encode(*source); err != nil {
			return err
		}
	}
	if !p.output.Scan() {
		if err := p.output.Err(); err != nil {
			return err
		}
		return io.ErrUnexpectedEOF
	}
	return jsonv2.Unmarshal(p.output.Bytes(), reply, jsonv2.RejectUnknownMembers(true))
}
