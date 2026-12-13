package orchestration

import (
	"bufio"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"strings"
)

func PilotWorker(in io.Reader, out io.Writer, sample, group string, index int) error {
	fixtures := dryFixtures()
	if index < 0 || index >= len(fixtures) {
		return errors.New("unknown pilot fixture")
	}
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
	fixture := fixtures[index]
	for i, cell := range fixture.task.Cells {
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
		if !strings.HasPrefix(sample, basaltSamplePrefix) && source != fixture.sources[group][i] {
			return errors.New("unexpected pilot fixture source")
		}
		outcome, failure := evalDrySource(context.Background(), frozenDryBudget, ev, cell, source)
		reply := dryReply{Failure: failure}
		if failure == "" {
			reply.Outcomes = []pairedOutcome{outcome}
		}
		if err := enc.Encode(drySnapshot(reply, host)); err != nil {
			return err
		}
		if failure != "" {
			return nil
		}
	}
	return nil
}
