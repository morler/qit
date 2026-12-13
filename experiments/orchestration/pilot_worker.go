package orchestration

import (
	"bufio"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
)

func PilotWorker(in io.Reader, out io.Writer, sample, group string, index int) error {
	fixtures := dryFixtures()
	if index < 0 || index >= len(fixtures) {
		return errors.New("unknown pilot fixture")
	}
	return runFixtureWorker(in, out, sample, group, fixtures[index], isLivePilotSample(sample))
}

func runFixtureWorker(in io.Reader, out io.Writer, sample, group string, fixture dryFixture, live bool) error {
	ev, host, err := newDryEvaluator(frozenDryBudget, sample, group)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	if err := enc.Encode("ready"); err != nil {
		return err
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), frozenDryBudget.sourceBytes*6+3)
	scan.Split(dryLogLine)
	repaired, retry := false, false
	for i := 0; i < len(fixture.task.Cells); {
		cell := fixture.task.Cells[i]
		if retry {
			cell.ID += pilotRepairSuffix
		}
		if !scan.Scan() {
			if err := scan.Err(); err != nil {
				return err
			}
			return io.ErrUnexpectedEOF
		}
		var source string
		if err := jsonv2.Unmarshal(scan.Bytes(), &source); err != nil {
			return err
		}
		if !live && source != fixture.sources[group][i] {
			return errors.New("unexpected pilot fixture source")
		}
		outcome, failure, diagnostic := evalDrySource(context.Background(), frozenDryBudget, ev, cell, source)
		reply := dryReply{Failure: failure, Diagnostic: diagnostic}
		if failure == "" {
			reply.Outcomes = []pairedOutcome{outcome}
		}
		if err := enc.Encode(drySnapshot(reply, host)); err != nil {
			return err
		}
		if failure != "" {
			if live && !repaired && failure == "language-error" {
				repaired, retry = true, true
				continue
			}
			return nil
		}
		retry = false
		i++
	}
	return nil
}
