package orchestration

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestPairedScorer(t *testing.T) {
	t.Parallel()
	args := func(s string) map[string]any { return map[string]any{"value": s} }
	task := pairedTask{ID: "task", Cells: []pairedCell{{ID: "first", Status: "ok", Output: []byte("[\"x\",\"y\"]"), Waves: [][]pairedCall{{
		{Tool: "echo", Args: args("x"), Status: "ok", Value: []byte("\"x\"")},
		{Tool: "echo", Args: args("y"), Status: "ok", Value: []byte("\"y\"")},
	}, {{Tool: "echo", Args: args("z"), Status: "ok", Value: []byte("\"z\"")}}}}}}
	event := func(id uint64, value, kind string) TraceEvent {
		e := TraceEvent{Session: "session", Cell: "first", ID: id, Tool: "echo", Args: args(value), Kind: kind}
		if kind == "finish" {
			e.Result = &Result{Value: value}
		}
		return e
	}
	trace := []TraceEvent{
		event(1, "x", "submit"), event(2, "y", "submit"), event(2, "y", "start"), event(1, "x", "start"),
		event(1, "x", "finish"), event(2, "y", "finish"), event(3, "z", "submit"), event(3, "z", "start"), event(3, "z", "finish"),
	}
	got := []pairedOutcome{{Cell: "first", Status: "ok", Value: []any{"x", "y"}}}
	check := func(name string, outcomes []pairedOutcome, events []TraceEvent, marks []string, want pairedScore) {
		t.Helper()
		if s := scorePaired(task, "B", "session", outcomes, events, marks); s != want {
			t.Errorf("%s: got %#v; want %#v", name, s, want)
		}
	}
	check("unordered wave", got, trace, nil, pairedScore{true, true})
	check("missing finish", got, trace[:len(trace)-1], nil, pairedScore{true, false})
	check("no outcome", nil, trace, nil, pairedScore{false, true})
	check("unexpected mark", got, trace, []string{"unexpected"}, pairedScore{true, false})
	check("wrong output order", []pairedOutcome{{"first", "ok", []any{"y", "x"}}}, trace, nil, pairedScore{false, true})
	for name, corrupt := range map[string]func([]TraceEvent){
		"overlap waves":    func(e []TraceEvent) { e[5], e[6], e[7] = e[6], e[7], e[5] },
		"foreign session":  func(e []TraceEvent) { e[4].Session = "foreign" },
		"other cell":       func(e []TraceEvent) { e[4].Cell = "later" },
		"duplicate finish": func(e []TraceEvent) { e[5] = e[4] },
		"wrong result":     func(e []TraceEvent) { e[4].Result = &Result{Value: "wrong"} },
	} {
		bad := slices.Clone(trace)
		corrupt(bad)
		check(name, got, bad, nil, pairedScore{true, false})
	}
	cell := &task.Cells[0]
	cell.Waves = [][]pairedCall{append(cell.Waves[0], cell.Waves[1]...)}
	check("three overlapping calls", got, append(slices.Clone(trace[:4]), trace[6], trace[7], trace[4], trace[5], trace[8]), nil, pairedScore{true, false})
}

func TestPairedNativeOutputRejectsNoise(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"[1]\n[2]",
		"[1]\nFailed calls:\n✗ fail: tool-failure: bogus",
		"{\"k\":1,\"k\":2}",
		"\"\\ud800\"",
		"9007199254740992",
	} {
		if _, err := pairedOutput("A", text, nil); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestPairedNativeFailureSummary(t *testing.T) {
	t.Parallel()
	want := []string{"first", "second"}
	for _, tc := range []struct {
		suffix string
		ok     bool
	}{
		{"✗ fail: tool-failure: second\n✗ fail: tool-failure: first", true},
		{"✗ fail: tool-failure: second\n✗ fail: tool-failure: second", false},
		{"✗ fail: tool-failure: second\n✗ fail: tool-failure: first\nextra", false},
	} {
		v, err := pairedOutput("A", "true\nFailed calls:\n"+tc.suffix, want)
		if (err == nil && v == true) != tc.ok {
			t.Errorf("suffix %q: value=%v err=%v; want ok=%v", tc.suffix, v, err, tc.ok)
		}
	}
}

func TestFrozenPairedTasks(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/paired-tasks-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadPairedTasks(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 12 {
		t.Fatalf("got %d tasks; want 12", len(tasks))
	}
	cancels, cells := 0, 0
	for _, task := range tasks {
		repeats := make(map[string]int)
		for i, cell := range task.Cells {
			cells++
			if cell.Status == "ok" && string(cell.Output) == "null" {
				t.Errorf("%s/%s: top-level null cannot be distinguished from undefined in B", task.ID, cell.ID)
			}
			if cell.CancelOnStart {
				cancels++
				if i == len(task.Cells)-1 {
					t.Errorf("%s: missing recovery cell", task.ID)
				}
			}
			n := 0
			for _, wave := range cell.Waves {
				n += len(wave)
				for _, call := range wave {
					args, err := json.Marshal(call.Args)
					if err != nil {
						t.Fatal(err)
					}
					key := call.Tool + string(args)
					repeats[key]++
					if repeats[key] >= 3 {
						t.Errorf("%s/%s: repeated %s can add native run diagnostics", task.ID, cell.ID, key)
					}
				}
			}
			if n > 16 {
				t.Errorf("%s/%s: exceeds call budget", task.ID, cell.ID)
			}
		}
	}
	if cancels != 2 || cells != 20 {
		t.Errorf("got %d cells and %d cancellations; want 20 and 2", cells, cancels)
	}
}

func TestFrozenPairedConfig(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/paired-config-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Version  string
		TaskFile string
		Guides   map[string]string
		Design   struct {
			Tasks          int
			RepeatsPerTask int
			GroupOrders    []string
		}
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Version != "paired-v1" || cfg.TaskFile != "testdata/paired-tasks-v1.json" ||
		cfg.Design.Tasks != 12 || cfg.Design.RepeatsPerTask != 6 ||
		!slices.Equal(cfg.Design.GroupOrders, []string{"ABC", "BCA", "CAB", "ACB", "CBA", "BAC"}) {
		t.Fatalf("unexpected frozen config: %+v", cfg)
	}
	for group, size := range map[string]int{"A": 1436, "B": 1412, "C": 1424} {
		guide, err := os.ReadFile(cfg.Guides[group])
		if err != nil {
			t.Fatal(err)
		}
		if len(guide) != size {
			t.Errorf("guide %s: got %d bytes; want %d", group, len(guide), size)
		}
	}
}

func TestPairedTaskRejectsInvalidOracle(t *testing.T) {
	t.Parallel()
	for _, data := range []string{
		`null`,
		`[]`,
		`[{"id":"task","cells":[{"id":"cell","prompt":"x","status":"ok","output":null,"waves":[]}],"marks":["unearned"]}]`,
		`[{"id":"task","cells":[{"id":"cell","prompt":"x","status":"ok","output":null,"waves":[],"typo":0}]}]`,
	} {
		if _, err := loadPairedTasks([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}
