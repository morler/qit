package orchestration

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/paul-nameless/qit/internal/tools"
)

type pairedTask struct {
	ID    string       `json:"id"`
	Cells []pairedCell `json:"cells"`
	Marks []string     `json:"marks"`
}

type pairedCell struct {
	ID            string          `json:"id"`
	Prompt        string          `json:"prompt"`
	Status        string          `json:"status"`
	Output        json.RawMessage `json:"output"`
	Waves         [][]pairedCall  `json:"waves"`
	CancelOnStart bool            `json:"cancelOnStart"`
}

type pairedCall struct {
	Tool   string          `json:"tool"`
	Args   map[string]any  `json:"args"`
	Status string          `json:"status"`
	Value  json.RawMessage `json:"value"`
}

type pairedOutcome struct {
	Cell   string
	Status string
	Value  any
}

type pairedScore struct {
	OutputOK bool
	TraceOK  bool
}

func (s pairedScore) passed() bool { return s.OutputOK && s.TraceOK }

func pairedJSON(b []byte) (any, error) {
	var v any
	if err := jsonv2.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return copyValue(v, make(map[container]bool))
}

func pairedOutput(group string, value any, failures []string) (any, error) {
	if group != "A" {
		return copyValue(value, make(map[container]bool))
	}
	text, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("expected native run text")
	}
	lines := strings.Split(text, "\n")
	if len(failures) == 0 && len(lines) == 1 {
		return pairedJSON([]byte(lines[0]))
	}
	if len(failures) > 0 && len(lines) == len(failures)+2 && lines[1] == "Failed calls:" {
		want := make([]string, len(failures))
		for i, reason := range failures {
			want[i] = "✗ fail: " + tools.OneLine("tool-failure: "+reason, 200)
		}
		slices.Sort(want)
		slices.Sort(lines[2:])
		if slices.Equal(want, lines[2:]) {
			return pairedJSON([]byte(lines[0]))
		}
	}
	return nil, fmt.Errorf("unexpected native run output lines")
}

func scorePaired(task pairedTask, group, session string, outcomes []pairedOutcome, trace []TraceEvent, marks []string) pairedScore {
	score := pairedScore{
		OutputOK: len(outcomes) == len(task.Cells) && slices.Contains([]string{"A", "B", "C"}, group),
		TraceOK:  session != "" && slices.Equal(marks, task.Marks),
	}
	seen := make(map[uint64]*pairedTrace)
	byCell := make(map[string][]*pairedTrace)
	active := 0
	for pos, e := range trace {
		if e.Session != session || e.ID == 0 || e.Index < 0 || (group == "A" && e.Index != 0) {
			score.TraceOK = false
			break
		}
		if e.Kind == "submit" {
			if seen[e.ID] != nil || e.Result != nil {
				score.TraceOK = false
				break
			}
			c := &pairedTrace{submit: e, first: pos}
			seen[e.ID] = c
			byCell[e.Cell] = append(byCell[e.Cell], c)
		} else {
			c := seen[e.ID]
			if c == nil || !c.add(e, pos) {
				score.TraceOK = false
				break
			}
			switch e.Kind {
			case "start":
				active++
			case "finish":
				active--
			case "dropped":
				if c.finish == nil {
					active--
				}
			}
			if active > 2 {
				score.TraceOK = false
				break
			}
		}
	}
	previous := 0
	for i, c := range task.Cells {
		if score.OutputOK && !c.outputOK(group, outcomes[i]) {
			score.OutputOK = false
		}
		if score.TraceOK {
			var ok bool
			previous, ok = c.traceOK(byCell[c.ID], previous)
			score.TraceOK = ok
		}
		delete(byCell, c.ID)
	}
	score.TraceOK = score.TraceOK && len(byCell) == 0
	return score
}

func (c pairedCell) outputOK(group string, got pairedOutcome) bool {
	if got.Cell != c.ID || got.Status != c.Status {
		return false
	}
	if c.Status == "cancelled" {
		return got.Value == nil
	}
	var failures []string
	for _, wave := range c.Waves {
		for _, call := range wave {
			if call.Status == "tool-failure" {
				reason, ok := call.Args["reason"].(string)
				if !ok {
					return false
				}
				failures = append(failures, reason)
			}
		}
	}
	want, err := pairedJSON(c.Output)
	if err != nil {
		return false
	}
	v, err := pairedOutput(group, got.Value, failures)
	return err == nil && reflect.DeepEqual(want, v)
}

type pairedTrace struct {
	submit            TraceEvent
	first, start, end int
	finish            *Result
	dropped           bool
}

func (c *pairedTrace) add(e TraceEvent, pos int) bool {
	if e.Cell != c.submit.Cell || e.Tool != c.submit.Tool || e.Index != c.submit.Index ||
		!reflect.DeepEqual(e.Args, c.submit.Args) || c.dropped {
		return false
	}
	switch e.Kind {
	case "start":
		if c.start != 0 || e.Result != nil {
			return false
		}
		c.start = pos
	case "finish":
		if c.start == 0 || c.finish != nil || e.Result == nil {
			return false
		}
		c.finish, c.end = e.Result, pos
	case "dropped":
		if c.start == 0 || e.Result != nil {
			return false
		}
		c.dropped, c.end = true, pos
	default:
		return false
	}
	return true
}

func (c pairedCell) traceOK(calls []*pairedTrace, previous int) (int, bool) {
	for _, got := range calls {
		if got.first < previous || got.start == 0 || got.end == 0 {
			return 0, false
		}
	}
	slices.SortFunc(calls, func(a, b *pairedTrace) int { return a.start - b.start })
	for _, wave := range c.Waves {
		if len(calls) < len(wave) || (len(wave) > 0 && calls[0].start < previous) {
			return 0, false
		}
		matched := make([]bool, len(wave))
		for _, got := range calls[:len(wave)] {
			i := -1
			for j, want := range wave {
				if !matched[j] && got.matches(want) {
					i = j
					break
				}
			}
			if i < 0 {
				return 0, false
			}
			matched[i] = true
			previous = max(previous, got.end+1)
		}
		calls = calls[len(wave):]
	}
	return previous, len(calls) == 0
}

func (c pairedTrace) matches(want pairedCall) bool {
	if c.submit.Tool != want.Tool || !reflect.DeepEqual(c.submit.Args, want.Args) {
		return false
	}
	if want.Status == "dropped" {
		return c.dropped && c.finish == nil
	}
	if c.dropped || c.finish == nil {
		return false
	}
	if e := c.finish.Error; e != nil {
		return want.Status == "tool-failure" && e.Code == want.Status && e.Message == want.Args["reason"]
	}
	v, err := pairedJSON(want.Value)
	return want.Status == "ok" && err == nil && reflect.DeepEqual(c.finish.Value, v)
}

func loadPairedTasks(data []byte) ([]pairedTask, error) {
	var tasks []pairedTask
	if err := jsonv2.Unmarshal(data, &tasks, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("empty task set")
	}
	ids := make(map[string]bool)
	for _, t := range tasks {
		if t.ID == "" || ids[t.ID] || len(t.Cells) == 0 {
			return nil, fmt.Errorf("invalid or duplicate task %q", t.ID)
		}
		ids[t.ID] = true
		cells := make(map[string]bool)
		var marks []string
		for _, c := range t.Cells {
			if c.ID == "" || cells[c.ID] || strings.TrimSpace(c.Prompt) == "" || !c.valid() {
				return nil, fmt.Errorf("invalid or duplicate cell %q in task %q", c.ID, t.ID)
			}
			cells[c.ID] = true
			for _, wave := range c.Waves {
				var mark string
				for _, call := range wave {
					if call.Tool != "mark" {
						continue
					}
					if mark != "" {
						return nil, fmt.Errorf("ambiguous mark order in %s/%s", t.ID, c.ID)
					}
					mark = call.Args["id"].(string)
					marks = append(marks, mark)
				}
			}
		}
		if !slices.Equal(marks, t.Marks) {
			return nil, fmt.Errorf("inconsistent mark ledger for task %q", t.ID)
		}
	}
	return tasks, nil
}

func (c pairedCell) valid() bool {
	if c.CancelOnStart {
		return c.Status == "cancelled" && len(c.Output) == 0 && len(c.Waves) == 1 && len(c.Waves[0]) == 1 &&
			c.Waves[0][0].Tool == "echo" && c.Waves[0][0].Status == "dropped" && c.Waves[0][0].valid()
	}
	if _, err := pairedJSON(c.Output); c.Status != "ok" || err != nil || c.Waves == nil {
		return false
	}
	for _, wave := range c.Waves {
		if len(wave) == 0 {
			return false
		}
		for _, call := range wave {
			if call.Status == "dropped" || !call.valid() {
				return false
			}
		}
	}
	return true
}

func (c pairedCall) valid() bool {
	if len(c.Args) != 1 {
		return false
	}
	var want any
	switch c.Tool {
	case "echo":
		v, ok := c.Args["value"]
		if !ok {
			return false
		}
		if _, err := copyValue(v, make(map[container]bool)); err != nil {
			return false
		}
		if c.Status == "dropped" {
			return len(c.Value) == 0
		}
		want = v
	case "mark":
		v, ok := c.Args["id"].(string)
		if !ok || v == "" {
			return false
		}
		want = v
	case "fail":
		_, ok := c.Args["reason"].(string)
		return ok && c.Status == "tool-failure" && len(c.Value) == 0
	default:
		return false
	}
	v, err := pairedJSON(c.Value)
	return c.Status == "ok" && err == nil && reflect.DeepEqual(v, want)
}
