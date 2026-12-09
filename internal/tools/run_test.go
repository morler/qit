package tools

import (
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paul-nameless/qit/internal/config"
	"github.com/paul-nameless/qit/internal/jsvm"
	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/mcp"
)

type cellKit struct {
	t    *testing.T
	dir  string
	env  *Env
	run  *Tool
	ctx  context.Context
	tick atomic.Int32
}

func TestRepeatCallNote(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	code := "await tick(1)"
	for n := range 12 {
		got := k.cell(code).Text
		if want := n + 1; slices.Contains(repeatNotes, want) {
			if !strings.Contains(got, fmt.Sprintf("has now run %d times this turn", want)) {
				t.Errorf("call %d got no nudge: %q", want, got)
			}
		} else if strings.Contains(got, "times this turn") {
			t.Errorf("call %d got a nudge it should not have: %q", n+1, got)
		}
	}
	if got := k.cell("await tick(2)").Text; strings.Contains(got, "times this turn") {
		t.Errorf("a different input counted as a repeat: %q", got)
	}
	k.env.NewTurn()
	if got := k.cell(code).Text; strings.Contains(got, "times this turn") {
		t.Errorf("the turn boundary did not clear the counter: %q", got)
	}
}

func newCellKit(t *testing.T, extra ...*Function) *cellKit {
	k := &cellKit{t: t, dir: t.TempDir(), ctx: context.Background()}
	k.env = &Env{Cwd: k.dir, SpillDir: t.TempDir()}
	k.run = Run(append([]*Function{Read(), Write(), Edit(), Bash(), JobsFunc(), k.tickTool()}, extra...)...)
	return k
}

func (k *cellKit) tickTool() *Function {
	return &Function{
		Name: "tick",
		Code: CodeSpec{Name: "tick", Params: []string{"n"}, Doc: "tick(n) → number"},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			k.tick.Add(1)
			return Result{Text: "tick", Value: json.RawMessage(`{"ticks":1}`)}
		},
	}
}

func (k *cellKit) cell(code string) Result {
	k.t.Helper()
	return k.cellCtx(k.ctx, code, 0)
}

func (k *cellKit) cellCtx(ctx context.Context, code string, timeout int) Result {
	return k.cellProgress(ctx, code, timeout, nil)
}

func (k *cellKit) cellProgress(ctx context.Context, code string, timeout int, progress func(string)) Result {
	in, _ := json.Marshal(runArgs{Code: code, Timeout: timeout})
	return k.run.r.run(ctx, k.env, in, progress)
}

func (k *cellKit) second(d time.Duration) {
	k.run.r.second = d
}

func (k *cellKit) want(code, want string) {
	k.t.Helper()
	res := k.cell(code)
	if res.IsError || withoutNudges(res.Text) != want {
		k.t.Errorf("cell %q:\ngot  %q (error=%v)\nwant %q", code, res.Text, res.IsError, want)
	}
}

// withoutNudges drops the repetition nudges, which only appear when the same call
// repeats inside one turn and are asserted by TestRepeatCallNote.
func withoutNudges(text string) string {
	keep := make([]string, 0, 8)
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(line, "times this turn") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

func (k *cellKit) wantErr(code string, parts ...string) Result {
	k.t.Helper()
	res := k.cell(code)
	if !res.IsError {
		k.t.Errorf("cell %q: expected an error, got %q", code, res.Text)
	}
	for _, p := range parts {
		if !strings.Contains(res.Text, p) {
			k.t.Errorf("cell %q: %q lacks %q", code, res.Text, p)
		}
	}
	return res
}

func (k *cellKit) file(name, content string) string {
	k.t.Helper()
	p := filepath.Join(k.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		k.t.Fatal(err)
	}
	return p
}

func TestCellBasics(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	cases := []struct{ code, want string }{
		{"const a = 1; let b = [1, 2]", "(no output)"},
		{"const a = 5; a + b.length", "7"},
		{"await sleep(1); return 'done'", "done"},
		{"return {a: [1, 2], s: 'x'}", "{\n \"a\": [\n  1,\n  2\n ],\n \"s\": \"x\"\n}"},
		{"console.log('one'); console.log('two', {k: 1}); console.error('three'); 'end'", "one\ntwo {\n  \"k\": 1\n}\nthree\nend"},
		{"undefined", "(no output)"},
		{"null", "null"},
		{"const t = []; sleep(5).then(() => t.push('early')); await sleep(30); t", "[\n \"early\"\n]"},
		{"tick(1)", "{\n \"ticks\": 1\n}"},
	}
	for _, c := range cases {
		k.want(c.code, c.want)
	}
}

func TestCellTypeAnnotations(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`interface Entry { n: number }
const entries: Entry[] = [{n: 2}, {n: 3}];
const pick = <T>(value: T): T => value;
const total: number = entries.reduce((sum: number, entry: Entry) => sum + pick<number>(entry.n), 0);
total`, "5")
	k.want("total + 1", "6")
	k.wantErr("enum EntryKind { First }", "SyntaxError", "unsupported: TypeScript enum")
}

func TestCellParallelSleeps(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	start := time.Now()
	k.want("await Promise.all([1,2,3,4,5,6,7,8].map(() => sleep(200))); 'ok'", "ok")
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("8 sleeps took %v", d)
	}
}

func TestCellReadRawAndStaleGuard(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	p := k.file("f.txt", "one\r\ntwo\nthree\n")
	k.want(`globalThis.s = await read("f.txt"); JSON.stringify(s)`, `"one\r\ntwo\nthree\n"`)
	k.want(`JSON.stringify(await read("f.txt", {offset: 2, limit: 1}))`, `"two\n"`)
	k.want(`JSON.stringify(await read("f.txt", {offset: 3}))`, `"three\n"`)
	k.file("empty.txt", "")
	k.want(`JSON.stringify(await read("empty.txt"))`, `""`)
	k.want(`await write("f.txt", s.toUpperCase()); await read("f.txt")`, "ONE\r\nTWO\nTHREE\n")
	future := time.Now().Add(time.Hour)
	os.Chtimes(p, future, future)
	k.wantErr(`await write("f.txt", "x")`, "ToolError: ", "changed on disk")
	k.want(`await read("f.txt"); (await write("f.txt", "x\n")).split(" ")[0]`, "updated")
	k.wantErr(`await read("f.txt", {lines: 3})`, "read: unknown option lines")
}

func TestCellEdit(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("a.go", "x := 1\ny := x + x\n")
	k.cell(`await edit("a.go", "x", "z", {all: true})`)
	k.cell(`await edit({file_path: "a.go", old_string: "y", new_string: "w"})`)
	data, _ := os.ReadFile(filepath.Join(k.dir, "a.go"))
	if string(data) != "z := 1\nw := z + z\n" {
		t.Errorf("got %q", data)
	}
	k.wantErr(`await edit("a.go", "z", "q")`, "matches 3 places")
	k.wantErr(`await edit("a.go", "z", "q", true)`, "edit takes at most 3 arguments")
}

func TestCellEditLiteralNewlinesAndStaleFile(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	p := k.file("esc.txt", "a := 1\nb := 2\n")
	k.want(`await edit("esc.txt", "a := 1\nb := 2", "a := 10\nb := 2"); await read("esc.txt")`, "a := 10\nb := 2\n")
	k.file("literal.txt", "say \\n here")
	k.want(`const lit = String.fromCharCode(92) + "n"; await edit("literal.txt", lit, "X"); await read("literal.txt")`, "say X here")
	k.wantErr(`await edit("esc.txt", "a := 1\nc", "x")`, "ToolError: ", `literal \n or \t`)
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		k.t.Fatal(err)
	}
	k.wantErr(`await edit("esc.txt", "a := 10", "x")`, "ToolError: ", "changed on disk")
	data, err := os.ReadFile(filepath.Join(k.dir, "esc.txt"))
	if err != nil || string(data) != "a := 10\nb := 2\n" {
		k.t.Errorf("stale edit changed the file: %q %v", data, err)
	}
	k.want(`await read("esc.txt"); (await edit("esc.txt", "a := 10", "x")).split(" ")[0]`, "edited")
}
func TestCellBashShape(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`JSON.stringify(await bash("echo hi"))`, `{"output":"hi","exit_code":0,"timed_out":false,"truncated":false}`)
	k.want(`JSON.stringify(await bash("echo oops; exit 3"))`, `{"output":"oops","exit_code":3,"timed_out":false,"truncated":false}`)
	k.want(`JSON.stringify(await bash("echo start; sleep 5", {timeout: 1}))`, `{"output":"start","exit_code":-1,"timed_out":true,"truncated":false}`)
	k.want(`JSON.stringify(await bash({command: "printf 'a\\n\\nb\\n\\n'"}))`, `{"output":"a\n\nb","exit_code":0,"timed_out":false,"truncated":false}`)
	k.want("(await bash(String.raw`echo ab.c | sed -E 's/(b)\\.c/\\1x/'; printf 'p\\nq'`)).output", "abx\np\nq")
}

func TestCellBashPartialMiddleSurvivesOutputCap(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	res := k.cell(fmt.Sprintf(
		`return await bash("printf start; head -c %d /dev/zero | tr '\\000' x; printf end; exit 7")`,
		maxMiddleBytes+2*keepBytes+123,
	))
	files, err := filepath.Glob(filepath.Join(k.env.SpillDir, "*.mid.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archive files = %v, %v", files, err)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != maxMiddleBytes {
		t.Errorf("archive size = %d, want %d", info.Size(), maxMiddleBytes)
	}
	for _, s := range []string{`"output": "start`, `end"`, `"exit_code": 7`, `"timed_out": false`, `"truncated": true`, `"middle_partial": true`, fmt.Sprintf(`"middle": %q`, files[0])} {
		if !strings.Contains(res.Text, s) {
			t.Errorf("cell output missing %q", s)
		}
	}
	if res.IsError || strings.Contains(res.Text, "Only the first") {
		t.Error("expected a successful cell with its inline archive marker cut by the cell output cap")
	}
}

func TestCellToolError(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.env.Mode = readOnlyMode
	k.wantErr("\n\nawait write('x.txt', 'y')", "ToolError: read-only mode: write is not allowed\n    at cell.js:3:")
	k.want(`try { await write("x.txt", "y") } catch (e) { return [e.name, e.denied, e.message].join("|") }`, "ToolError|true|read-only mode: write is not allowed\nFailed calls:\n✗ write x.txt: read-only mode: write is not allowed")
	k.want(`try { await bash("touch x.txt") } catch (e) { return e.denied }`, "true\nFailed calls:\n✗ bash touch x.txt: read-only mode: \"touch x.txt\" is not in the read-only allowlist")
	if res := k.cell(`try { await read("nope.txt") } catch (e) { return e.denied }`); res.IsError || !strings.HasPrefix(res.Text, "false\nFailed calls:\n✗ read nope.txt: stat ") {
		t.Errorf("caught read failure: %+v", res)
	}
	k.env.Mode = nil
	k.env.PreHook = func(ctx context.Context, c HookCall) (bool, string, json.RawMessage) {
		if c.Tool == "Write" && strings.Contains(string(c.Input), "blocked") {
			return true, "no writes there", nil
		}
		if c.Tool == "Write" {
			return false, "", json.RawMessage(`{"file_path":"rewritten.txt","content":"hooked"}`)
		}
		return false, "", nil
	}
	k.want(`try { await write("blocked.txt", "y") } catch (e) { return e.denied + " " + e.message }`, "true blocked by hook: no writes there\nFailed calls:\n✗ write blocked.txt: blocked by hook: no writes there")
	k.cell(`await write("orig.txt", "y")`)
	if data, err := os.ReadFile(filepath.Join(k.dir, "rewritten.txt")); err != nil || string(data) != "hooked" {
		t.Errorf("rewritten input not applied: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(k.dir, "orig.txt")); err == nil {
		t.Error("original input ran")
	}
}

func TestCellSerializesCallsOnOnePath(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	active, overlap := map[string]int{}, false
	running, peak := 0, 0
	slow := &Function{
		Name: "slow",
		Code: CodeSpec{Name: "slow", Params: []string{"file_path"}, Required: 1},
		Path: pathKey,
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			p := pathKey(env, in)
			mu.Lock()
			active[p]++
			running++
			peak = max(peak, running)
			overlap = overlap || active[p] > 1
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
			mu.Lock()
			active[p]--
			running--
			mu.Unlock()
			return Result{Text: "done"}
		},
	}
	k := newCellKit(t, slow)
	if res := k.cell(`await Promise.all([slow("a.txt"), slow("b.txt"), slow("./a.txt")])`); res.IsError {
		t.Fatal(res.Text)
	}
	if overlap {
		t.Error("calls on the same path overlapped")
	}
	if peak < 2 {
		t.Error("calls on different paths did not run in parallel")
	}
}

func TestRunFiresHooksOnlyForInnerCalls(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("f.txt", "content\n")
	var mu sync.Mutex
	var seen []string
	record := func(event, tool string) {
		mu.Lock()
		seen = append(seen, event+" "+tool)
		mu.Unlock()
	}
	k.env.PreHook = func(ctx context.Context, c HookCall) (bool, string, json.RawMessage) {
		record("pre", c.Tool)
		return false, "", nil
	}
	k.env.PostHook = func(ctx context.Context, c HookCall, r Result) (string, *ToolOutput) {
		record("post", c.Tool)
		return "", nil
	}
	in, _ := json.Marshal(runArgs{Code: `await read("f.txt")`})
	res := k.run.Execute(k.ctx, k.env, []llm.Block{{ID: "1", Name: "run", Input: in}}, nopUI{})
	if res[0].IsError || strings.Join(seen, ",") != "pre Read,post Read" {
		t.Errorf("hooks saw %v, result %+v", seen, res[0])
	}
}

func TestCellPostHookStaysOutOfValues(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("f.txt", "content\n")
	var calls []HookCall
	var mu sync.Mutex
	k.env.PostHook = func(ctx context.Context, c HookCall, r Result) (string, *ToolOutput) {
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		return "POST " + c.Tool, nil
	}
	res := k.cell(`const r = await read("f.txt"); JSON.stringify(r)`)
	if res.Text != "\"content\\n\"\nPOST Read" {
		t.Errorf("got %q", res.Text)
	}
	if len(calls) != 1 || string(calls[0].Input) != `{"file_path":"f.txt"}` || calls[0].Names[0] != "read" {
		t.Errorf("hook calls %+v", calls)
	}
}

func TestCellPostHookReplacesOutput(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("f.txt", "secret\n")
	fail := true
	k.env.PostHook = func(ctx context.Context, c HookCall, r Result) (string, *ToolOutput) {
		switch c.Tool {
		case "Bash":
			return "", &ToolOutput{Output: "[redacted]"}
		case "Edit":
			return "", &ToolOutput{Output: "edit refused by policy", IsError: &fail}
		}
		return "", &ToolOutput{Output: "[redacted read]"}
	}
	res := k.cell(`const b = await bash("echo secret; exit 3"); const r = await read("f.txt"); let e; try { await edit("f.txt", "secret", "x") } catch (err) { e = err.message } return [b.output, b.exit_code, r, e].join("|")`)
	if res.Text != "[redacted]|3|[redacted read]|edit refused by policy\nFailed calls:\n✗ edit f.txt: edit refused by policy" {
		t.Errorf("got %q", res.Text)
	}
}

func TestCellPostHookEchoKeepsBashOutput(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("big.txt", strings.Repeat("line\n", 1000))
	k.env.PostHook = func(ctx context.Context, c HookCall, r Result) (string, *ToolOutput) {
		return "", &ToolOutput{Output: strings.ReplaceAll(r.Text, "secret", "***")}
	}
	res := k.cell(`const a = await bash("echo secret; exit 3"); const b = await bash("true"); const f = await read("big.txt"); return JSON.stringify([a.output, a.exit_code, b.output, f.length])`)
	if res.Text != `["***",3,"",5000]` {
		t.Errorf("got %q", res.Text)
	}
}

func TestCellUnawaitedCalls(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	res := k.cell(`bash("sleep 0.3; echo done > out.txt"); edit("missing.txt", "a", "b"); "returned"`)
	if _, err := os.Stat(filepath.Join(k.dir, "out.txt")); err != nil {
		t.Errorf("unawaited bash was not waited for: %v", err)
	}
	for _, want := range []string{"returned\n", "Note: 2 calls were still running", "Failed:\nedit missing.txt: "} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("%q lacks %q", res.Text, want)
		}
	}
	if res.IsError {
		t.Error("unawaited calls made the cell fail")
	}
}

func TestCellNeverSettles(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	start := time.Now()
	k.wantErr(`await new Promise(() => {})`, "can never settle")
	if time.Since(start) > time.Second {
		t.Error("never-settling promise was not detected fast")
	}
}

func TestCellBusyLoopStops(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.second(50 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	res := k.cellProgress(ctx, `globalThis.kept = 1; console.log("looping"); let i = 0; while (true) { i++ }`, 0, func(string) { cancel() })
	if !res.IsError || !strings.Contains(res.Text, "interrupted by user") {
		t.Errorf("cancel: %+v", res)
	}
	res = k.cellCtx(context.Background(), "kept = 2; while (true) {}", 1)
	if !res.IsError || !strings.Contains(res.Text, "timed out after 1s") {
		t.Errorf("timeout: %+v", res)
	}
	k.want("kept + 1", "3")
}

func TestCellStopsCallingAfterCancel(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for deadline := time.Now().Add(5 * time.Second); k.tick.Load() < 3 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		}
		cancel()
	}()
	res := k.cellCtx(ctx, `globalThis.n = 0; while (true) { try { n++; await tick(); await bash("sleep 0.02") } catch {} }`, 0)
	if !strings.Contains(res.Text, "interrupted by user") {
		t.Fatalf("got %q", res.Text)
	}
	after := k.tick.Load()
	time.Sleep(100 * time.Millisecond)
	if k.tick.Load() != after || after == 0 {
		t.Errorf("ticks %d then %d", after, k.tick.Load())
	}
	if n := k.cell("n").Text; n != fmt.Sprint(after) && n != fmt.Sprint(after+1) {
		t.Errorf("n = %s, ticks %d", n, after)
	}
}

func TestCellFiresTimersInDeadlineOrder(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	c := newCell(context.Background(), k.run.r, k.env, nil, time.Hour)
	defer c.clock.stop()
	registered := &pendingCall{kind: sleepCall}
	c.startTimer(registered, time.Hour)
	id := c.seq
	if len(c.timers) != 1 || c.timers[0] != (timerAt{due: registered.due, id: id}) || time.Until(registered.due) < 59*time.Minute {
		t.Fatalf("startTimer queued %v for a timer due %v", c.timers, registered.due)
	}
	c.cancelTimers()
	if !c.next() || len(c.pending) != 0 {
		t.Fatal("a cancelled timer stayed pending")
	}
	var got []string
	timer := func(name string, due time.Time) int {
		p := &pendingCall{kind: sleepCall, resolve: func(jsvm.Value) { got = append(got, name) }, stop: make(chan struct{}), due: due}
		id := c.add(p)
		heap.Push(&c.timers, timerAt{due: due, id: id})
		return id
	}
	now := time.Now()
	timer("early", now.Add(-time.Second))
	late := timer("late", now)
	c.settle(outcome{id: late})
	if !slices.Equal(got, []string{"early"}) {
		t.Fatalf("the late timer reported first and timers fired as %v, want the early one first", got)
	}
	if !c.next() {
		t.Fatal("the cell stopped")
	}
	c.wg.Wait()
	if !slices.Equal(got, []string{"early", "late"}) {
		t.Errorf("timers fired as %v, want early then late", got)
	}
}

func TestCellTimeoutSparesFormatting(t *testing.T) {
	t.Parallel()
	t.Run("in time", func(t *testing.T) {
		t.Parallel()
		k := newCellKit(t)
		k.second(300 * time.Millisecond)
		res := k.cellCtx(context.Background(), `return {toJSON() { const t = Date.now(); while (Date.now() - t < 600) {} return "slow" }}`, 1)
		if res.IsError || res.Text != `"slow"` {
			t.Errorf("a value finished in time was cut by the cell timeout: %+v", res)
		}
		k.want("1 + 1", "2")
	})
	t.Run("endless", func(t *testing.T) {
		t.Parallel()
		testEndlessFormatStopped(t)
	})
}

func testEndlessFormatStopped(t *testing.T) {
	k := newCellKit(t)
	k.second(100 * time.Millisecond)
	done := make(chan Result, 1)
	start := time.Now()
	go func() { done <- k.cellCtx(context.Background(), `return {toJSON() { while (true) {} }}`, 0) }()
	select {
	case res := <-done:
		if d, bound := time.Since(start), formatSeconds*k.run.r.unit(); d < bound {
			t.Errorf("an endless toJSON was stopped after %v, before the %v format bound", d, bound)
		}
		if !strings.Contains(res.Text, "the value could not be shown") {
			t.Errorf("endless toJSON: %q", res.Text)
		}
	case <-time.After(formatSeconds*k.run.r.unit() + 3*time.Second):
		t.Fatal("formatting an endless toJSON was not stopped")
	}
	k.second(0)
	k.want("1 + 1", "2")
}

func TestCellJobsDrainAfterThrow(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.wantErr(`Promise.resolve().then(() => console.log("leak")); null.x`, "leak\nTypeError")
	k.want("1", "1")
}

func TestCellResultsNotCut(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`(await bash("seq 1 5000")).output.split("\n").length`, "5000")
	content := strings.Repeat("short line\n", 2500) + strings.Repeat("x", 5000) + "\n"
	k.file("big.txt", content)
	k.want(`(await read("big.txt")).length`, fmt.Sprint(len(content)))
}

func TestCellInterruptThroughHostCalls(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "m"}.SubagentChoices()))
	k.second(300 * time.Millisecond)
	cases := []string{
		`while (true) { try { console.log({toJSON() { while (true) {} }}) } catch (e) {} }`,
		`while (true) { try { await tick({toJSON() { while (true) {} }}) } catch (e) {} }`,
		`subagent("quick"); while (true) {}`,
	}
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string)) (string, error) { return "ok", nil }
	for _, code := range cases {
		done := make(chan Result, 1)
		go func() { done <- k.cellCtx(context.Background(), code, 1) }()
		select {
		case res := <-done:
			if !strings.Contains(res.Text, "timed out after 1s") {
				t.Errorf("%s: %q", code, res.Text)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: not stopped by the timeout", code)
		}
	}
}

func TestCellBackgroundJobSurvives(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.env.Jobs = NewJobs()
	defer k.env.Jobs.KillAll()
	res := k.cell(`await bash("sleep 0.3; echo ok", {background: true})`)
	if res.IsError || !strings.Contains(res.Text, "Started background job 1") {
		t.Fatalf("got %+v", res)
	}
	select {
	case <-k.env.Jobs.Changed():
	case <-time.After(5 * time.Second):
		t.Fatal("job never finished")
	}
	if n := k.env.Jobs.TakeNotices(); len(n) != 1 || n[0].Status != "exit 0" {
		t.Errorf("notices %+v", n)
	}
}

func TestCellCallLimit(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`let i = 0; try { for (; i < 600; i++) await tick() } catch (e) { return i + " " + e.name + " " + e.message }`,
		"500 ToolError too many tool calls in one run call (limit 500); split the work across several run calls")
	k.want(`await tick(); "next cell ok"`, "next cell ok")
}

func TestCellReset(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.cell("globalThis.z = 1")
	k.run.Reset(true)
	k.want("typeof z", newVMNote+"\nundefined")
	k.want("typeof z", "undefined")
	k.run.Reset(false)
	k.want("1", "1")
}

func TestRunPanicAndReplaceThroughExecute(t *testing.T) {
	t.Parallel()
	boom := &Function{Name: "boom", Code: CodeSpec{Name: "boom"}, Run: func(context.Context, *Env, json.RawMessage, func(string)) Result {
		panic("boom")
	}}
	k := newCellKit(t, boom)
	exec := func(code string) llm.Block {
		return k.run.Execute(k.ctx, k.env, []llm.Block{{ID: "1", Name: "run", Input: mustJSON(t, runArgs{Code: code})}}, nopUI{})[0]
	}
	if b := exec(`try { await boom() } catch (e) { return e.message }`); b.IsError || !strings.Contains(b.Text, "tool boom panicked: boom") {
		t.Errorf("panicking function: %+v", b)
	}
	k.run.Replace(&Function{Name: "tick", Code: CodeSpec{Name: "tick"}, Run: func(context.Context, *Env, json.RawMessage, func(string)) Result {
		return Result{Text: "tock", Value: json.RawMessage(`"tock"`)}
	}})
	if b := exec(`return await tick()`); b.IsError || !strings.HasPrefix(b.Text, "tock") {
		t.Errorf("replaced function not called: %+v", b)
	}
}

func TestRunReplaceAndHint(t *testing.T) {
	t.Parallel()
	sub := func(model string) *Function { return Subagent(config.Config{Model: model}.SubagentChoices()) }
	build := func() *Tool {
		return Run(Read(), Write(), Edit(), Bash(), JobsFunc(), sub("m1"))
	}
	r := build()
	if r.Def.Name != "run" {
		t.Fatalf("def %+v", r.Def)
	}
	if !strings.Contains(r.Def.Description, "- current (m1): ") {
		t.Error("description lacks the subagent menu")
	}
	r.Replace(sub("m2"))
	desc := r.Def.Description
	if !strings.Contains(desc, "- current (m2): ") || strings.Contains(desc, "m1") {
		t.Errorf("description after Replace:\n%s", desc)
	}
	res := r.Execute(context.Background(), &Env{Cwd: t.TempDir()}, []llm.Block{
		{ID: "1", Name: "edit", Input: json.RawMessage(`{}`)},
		{ID: "2", Name: "nope", Input: json.RawMessage(`{}`)},
	}, nopUI{})
	if !strings.Contains(res[0].Text, `qit exposes only the run tool`) || !strings.Contains(res[0].Text, `await edit("file.txt", "old", "new")`) || !strings.Contains(res[0].Text, "returns a promise") {
		t.Errorf("edit hint: %q", res[0].Text)
	}
	if res[1].Text != `unknown tool "nope"` {
		t.Errorf("unknown hint: %q", res[1].Text)
	}
	res = r.Execute(context.Background(), &Env{Cwd: t.TempDir(), Subagent: func(context.Context, SubagentTask, func(string)) (string, error) { return "ok", nil }}, []llm.Block{
		{ID: "3", Name: "subagent", Input: json.RawMessage(`{"prompt":"x"}`)},
	}, nopUI{})
	if !strings.Contains(res[0].Text, `await subagent("调研 ...")`) || !strings.Contains(res[0].Text, "returns a promise") {
		t.Errorf("subagent hint: %q", res[0].Text)
	}
	res = r.Execute(context.Background(), &Env{Cwd: t.TempDir(), Subagent: nil}, []llm.Block{
		{ID: "4", Name: "subagent", Input: json.RawMessage(`{"prompt":"x"}`)},
	}, nopUI{})
	if !strings.Contains(res[0].Text, "subagents are not available in this process") || strings.Contains(res[0].Text, "JavaScript function") {
		t.Errorf("subagent unavailable hint: %q", res[0].Text)
	}
	res = r.Execute(context.Background(), &Env{Cwd: t.TempDir(), Subagent: func(context.Context, SubagentTask, func(string)) (string, error) { return "ok", nil }}, []llm.Block{
		{ID: "5", Name: "subagent", Input: json.RawMessage(`{"prompt":"x"}`)},
	}, nopUI{})
	if !strings.Contains(res[0].Text, `await subagent("调研 ...")`) {
		t.Errorf("subagent hint with Subagent available: %q", res[0].Text)
	}
	k := newCellKit(t, sub("m1"))
	if got := k.cell(`try { await subagent("x") } catch (e) { return e.message }`).Text; !strings.Contains(got, "subagents are not available in this process") {
		t.Errorf("inner subagent hint: %q", got)
	}
	a, _ := json.Marshal(build().Def)
	b, _ := json.Marshal(build().Def)
	if string(a) != string(b) {
		t.Error("run description is not byte-stable")
	}
}

func TestCellImages(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("a.png", string(testPNG(t, 4, 4, func(x, y int) color.RGBA { return color.RGBA{255, 0, 0, 255} })))
	res := k.cell(`const note = await read("a.png"); typeof note`)
	if res.IsError || len(res.Images) != 1 || res.Text != "string" {
		t.Errorf("image read: %q, %d images", res.Text, len(res.Images))
	}
	res = k.cell(`for (let i = 0; i < 10; i++) await read("a.png")`)
	if len(res.Images) != maxCellImages || !strings.Contains(res.Text, "2 more were dropped") {
		t.Errorf("image cap: %q, %d images", res.Text, len(res.Images))
	}
	want := fmt.Sprintf("so you can see it (at most %d images per run call); the user does not see it, so to show an image to the user, put its full path in your answer.", maxCellImages)
	if !strings.Contains(k.run.Def.Description, want) {
		t.Errorf("read doc lacks %q", want)
	}
}

func TestCellMCP(t *testing.T) {
	t.Parallel()
	m := mcp.NewManager(map[string]config.MCPServer{"fake": fakeMCP(config.MCPServer{})})
	defer m.Close()
	k := newCellKit(t, MCPFuncs(m)...)
	k.want(`await mcp("fake", "echo", {text: "hi"})`, "echo:hi")
	k.want(`(await tool_search("echo", "fake")).includes("tool: echo")`, "true")
	var hookArgs []string
	k.env.PreHook = func(ctx context.Context, c HookCall) (bool, string, json.RawMessage) {
		hookArgs = append(hookArgs, string(c.Input))
		return false, "", nil
	}
	k.want(`[await mcp("fake", "echo"), await mcp("fake", "echo", undefined), await mcp("fake", "echo", null)].join(" ")`, "echo:<nil> echo:<nil> echo:<nil>")
	if strings.Join(hookArgs, " ") != "{} {} {}" {
		t.Errorf("missing args sent as %q, want {}", hookArgs)
	}
	k.env.PreHook = nil
	k.wantErr(`await mcp("fake")`, "mcp: tool is undefined")
	k.env.Mode = readOnlyMode
	k.want(`try { await mcp({server: "fake", tool: "echo", arguments: {}}) } catch (e) { return e.denied }`, "true\nFailed calls:\n✗ mcp fake.echo: read-only mode: MCP tools may have side effects and are disabled")
	for in, want := range map[string]string{`{"a": 1}`: `{"a": 1}`, ` [1] `: `[1]`, `{bad`: ``, `echo:{}`: ``, `"s"`: ``} {
		if got := string(jsonValue(in)); got != want {
			t.Errorf("jsonValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCellRecordsCalls(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	big := strings.Repeat("é", 3000)
	code := fmt.Sprintf(`await write("big.txt", %q); await tick(2)`, big)
	blocks := k.run.Execute(context.Background(), k.env, []llm.Block{{ID: "c1", Name: "run", Input: mustJSON(t, runArgs{Code: code})}}, nopUI{})
	b := blocks[0]
	if b.IsError || len(b.Calls) != 2 {
		t.Fatalf("block %+v", b)
	}
	var cut string
	if err := json.Unmarshal(b.Calls[0].Input, &cut); err != nil || !strings.HasSuffix(cut, "…") || len(cut) > maxRecordInput+10 {
		t.Errorf("cut input %q: %v", b.Calls[0].Input, err)
	}
	if b.Calls[0].Tool != "write" || b.Calls[0].Label != "write big.txt" || !b.Calls[0].OK || string(b.Calls[1].Input) != `{"n":2}` {
		t.Errorf("calls %+v", b.Calls)
	}
	if _, err := json.Marshal(b); err != nil {
		t.Errorf("block does not marshal: %v", err)
	}
	if b.Text != "{\n \"ticks\": 1\n}" {
		t.Errorf("text %q", b.Text)
	}
}

func TestCellInnerUI(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	ui := &recordUI{}
	k.run.Execute(context.Background(), k.env, []llm.Block{{ID: "r9", Name: "run", Input: mustJSON(t, runArgs{Code: "await tick(); await tick()"})}}, ui)
	want := []string{"start r9 run await tick(); await tick()", "start r9.1 tick", "done r9.1 tick", "start r9.2 tick", "done r9.2 tick", "done r9 run await tick(); await tick() · 2 calls · 3 lines"}
	if strings.Join(ui.events, "\n") != strings.Join(want, "\n") {
		t.Errorf("ui events:\n%s", strings.Join(ui.events, "\n"))
	}
}

func TestCellSourceUI(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	ui := &sourceUI{}
	code := "await tick()\nreturn 1"
	k.run.Execute(context.Background(), k.env, []llm.Block{{ID: "r1", Name: "run", Input: mustJSON(t, runArgs{Code: code})}}, ui)
	want := []string{"code r1 run await tick() return 1 | " + code, "start r1.1 tick", "done r1.1 tick", "done r1 run await tick() return 1 · 1 call · 1 line"}
	if strings.Join(ui.events, "\n") != strings.Join(want, "\n") {
		t.Errorf("ui events:\n%s", strings.Join(ui.events, "\n"))
	}
}

type sourceUI struct{ recordUI }

func (u *sourceUI) ToolStartCode(id, label, code string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, "code "+id+" "+label+" | "+code)
}

type recordUI struct {
	mu     sync.Mutex
	events []string
}

func (u *recordUI) ToolStart(id, label string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, "start "+id+" "+label)
}

func (u *recordUI) ToolProgress(string, string) {}

func (u *recordUI) ToolDone(id string, _ bool, line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, "done "+id+" "+line)
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCellSubagents(t *testing.T) {
	t.Parallel()
	menu := []config.SubagentChoice{{Name: "fast", Model: "m-fast"}, {Name: "deep", Model: "m-deep", Effort: "low"}}
	k := newCellKit(t, Subagent(menu))
	k.second(300 * time.Millisecond)
	var mu sync.Mutex
	var tasks []SubagentTask
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string)) (string, error) {
		mu.Lock()
		tasks = append(tasks, task)
		mu.Unlock()
		if task.Prompt == "slow" {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "answer to " + task.Prompt, nil
	}
	res := k.cellCtx(context.Background(), `(await subagent("slow")).report`, 1)
	if res.IsError || res.Text != "answer to slow" {
		t.Errorf("the timeout did not pause for a subagent: %+v", res)
	}
	res = k.cellCtx(context.Background(), `await subagent("quick", {profile: "deep", effort: "high", inspect: true}); while (true) {}`, 1)
	if !strings.Contains(res.Text, "timed out after 1s") {
		t.Errorf("the timeout was not re-armed after the subagent: %q", res.Text)
	}
	if len(tasks) < 2 {
		t.Fatalf("tasks %+v", tasks)
	}
	if tasks[0] != (SubagentTask{Prompt: "slow", Profile: "fast"}) || tasks[1] != (SubagentTask{Prompt: "quick", Profile: "deep", Effort: "high", Inspect: true}) {
		t.Errorf("tasks %+v", tasks)
	}
}

func TestSubagentSessionQuota(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	var runs atomic.Int32
	k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string)) (string, error) {
		runs.Add(1)
		if task.Prompt == "fail" {
			return "", fmt.Errorf("child failed")
		}
		return "ok", nil
	}
	k.want(`for (let i = 0; i < 17; i++) await subagent("q" + i); return "ok"`, "ok")
	k.want(`(await subagent("fail")).status`, "failed")
	k.env.NewTurn()
	res := k.cell(`
		let calls = [];
		for (let i = 0; i < 5; i++) calls.push(subagent("parallel" + i).then(r => r.report, e => e.message));
		const results = await Promise.all(calls);
		return results.sort().join(";");`)
	denied := "subagent session quota exhausted (limit 20)"
	if res.IsError || res.Text != "ok;ok;"+strings.Join([]string{denied, denied, denied}, ";") || len(res.Calls) != 2 || runs.Load() != 20 {
		t.Fatalf("runs %d, result %+v", runs.Load(), res)
	}
	res = k.wantErr(`await subagent("over quota")`, denied)
	if len(res.Calls) != 0 || runs.Load() != 20 {
		t.Fatalf("rejected call ran: %+v", res)
	}
}

func TestSubagentTimeoutOption(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string)) (string, error) {
		return task.Timeout.String(), nil
	}
	k.want(`return (await subagent("x")).report`, "0s")
	k.want(`return (await subagent("x", {timeout: 1})).report`, "1s")
	k.want(`return (await subagent({prompt: "x", timeout: 1800})).report`, "30m0s")
	for _, value := range []string{"0", "-1", "1801", "1.5", "1e100", `"1"`, "true", "null", "[]"} {
		k.wantErr(`return await subagent("x", {timeout: `+value+`})`, "timeout must be an integer from 1 to 1800 seconds")
	}
}

func TestSubagentKindOption(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	k.env.Subagent = func(_ context.Context, task SubagentTask, _ func(string)) (string, error) {
		return fmt.Sprintf("%s/%t/%s", task.Kind, task.Inspect, task.Timeout), nil
	}
	k.want(`return (await subagent("x", {inspect: true})).report`, "/true/0s")
	k.want(`return (await subagent("x", {kind: "explore"})).report`, "explore/false/0s")
	k.want(`return (await subagent("x", {kind: "review", inspect: true})).report`, "review/true/0s")
	k.want(`return (await subagent({prompt: "x", kind: "implement", timeout: 1800})).report`, "implement/false/30m0s")
	k.wantErr(`return await subagent("x", {kind: "unknown"})`, `unknown kind "unknown": use one of explore, review, implement`)
	k.wantErr(`return await subagent("x", {kind: 1})`, "bad arguments")
}

func TestSubagentRejectsUnknownEffort(t *testing.T) {
	t.Parallel()
	k := newCellKit(t, Subagent(config.Config{Model: "main"}.SubagentChoices()))
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string)) (string, error) {
		return "ran " + task.Effort, nil
	}
	if res := k.cell(`try { await subagent("x", {effort: "lots"}) } catch (e) { return e.message }`); !strings.HasPrefix(res.Text, "unknown effort \"lots\": use one of "+strings.Join(config.Efforts, ", ")+"\n") {
		t.Errorf("got %q", res.Text)
	}
	k.want(`return (await subagent("x", {effort: "max"})).report`, "ran max")
}

func TestSubagentSelfChoice(t *testing.T) {
	t.Parallel()
	sub := Subagent(config.Config{Model: "main", ReasoningEffort: "high"}.SubagentChoices())
	if !strings.Contains(sub.Code.Doc, "  Profiles:\n  - current (main, effort high): runs the current profile at its default effort\n  Efforts: ") {
		t.Errorf("doc:\n%s", sub.Code.Doc)
	}
	k := newCellKit(t, sub)
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string)) (string, error) {
		return task.Prompt + "/" + task.Model + "/" + task.Profile + "/" + task.Effort, nil
	}
	k.want(`return (await subagent("x", {effort: "low"})).report`, "x/main//low")
	k.want(`return (await subagent("x", {profile: "current"})).report`, "x/main//")
}

func TestSubagentProfileMenu(t *testing.T) {
	t.Parallel()
	menu := []config.SubagentChoice{{Name: "fast", Model: "m-fast", UseFor: "search"}, {Name: "deep", Model: "m-deep", Effort: "high"}}
	sub := Subagent(menu)
	if !strings.Contains(sub.Code.Doc, "subagent(prompt, {profile, effort, inspect, kind, timeout, refs})") || !strings.Contains(sub.Code.Doc, "  Profiles:\n  - fast (m-fast): search\n  - deep (m-deep, effort high)\n  Efforts: ") {
		t.Errorf("doc:\n%s", sub.Code.Doc)
	}
	k := newCellKit(t, sub)
	k.env.Subagent = func(ctx context.Context, task SubagentTask, progress func(string)) (string, error) {
		return "ran " + task.Profile, nil
	}
	if res := k.cell(`try { await subagent("x", {profile: "slow"}) } catch (e) { return e.message }`); !strings.HasPrefix(res.Text, `unknown profile "slow": use one of fast, deep`+"\n") {
		t.Errorf("got %q", res.Text)
	}
	k.want(`try { await subagent("x", {model: "deep"}) } catch (e) { return e.message.includes("unknown option model") }`, "true")
	k.want(`return (await subagent("x", {profile: "deep"})).report`, "ran deep")
}

func TestSubagentLabelDefaults(t *testing.T) {
	t.Parallel()
	sub := Subagent([]config.SubagentChoice{{Name: "fast", Model: "m-fast"}, {Name: "deep", Model: "m-deep"}})
	for in, want := range map[string]string{`{"prompt":"x"}`: "subagent fast/default x", `{"prompt":"x","profile":"deep","effort":"low"}`: "subagent deep/low x"} {
		if got := sub.label(&Env{}, llm.Block{Name: "subagent", Input: json.RawMessage(in)}); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestCellParallelLimit(t *testing.T) {
	t.Parallel()
	var active, peak atomic.Int32
	nap := &Function{
		Name: "nap",
		Code: CodeSpec{Name: "nap"},
		Run: func(ctx context.Context, env *Env, in json.RawMessage, _ func(string)) Result {
			n := active.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(50 * time.Millisecond)
			active.Add(-1)
			return Result{Text: "ok"}
		},
	}
	k := newCellKit(t, nap)
	k.want(`(await Promise.all(Array(20).fill(0).map(() => nap()))).length`, "20")
	if peak.Load() != cellParallel {
		t.Errorf("peak concurrency %d, want %d", peak.Load(), cellParallel)
	}
}

func TestCellBashErrorResolves(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	var mu sync.Mutex
	var hookErrs []bool
	k.env.PostHook = func(ctx context.Context, c HookCall, r Result) (string, *ToolOutput) {
		mu.Lock()
		if c.Tool == "Bash" {
			hookErrs = append(hookErrs, r.IsError)
		}
		mu.Unlock()
		return "", nil
	}
	code := `const a = await bash("echo x; exit 3"); const b = await bash("sleep 5", {timeout: 1}); return [a.exit_code, b.timed_out].join(" ")`
	b := k.run.Execute(context.Background(), k.env, []llm.Block{{ID: "c1", Name: "run", Input: mustJSON(t, runArgs{Code: code})}}, nopUI{})[0]
	if b.IsError || b.Text != "3 true" {
		t.Errorf("bash errors did not resolve: %+v", b)
	}
	if len(b.Calls) != 2 || b.Calls[0].OK || b.Calls[1].OK {
		t.Errorf("calls %+v", b.Calls)
	}
	if len(hookErrs) != 2 || !hookErrs[0] || !hookErrs[1] {
		t.Errorf("post hook is_error %v", hookErrs)
	}
}

func TestCellNoCallsAfterFinish(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("f.txt", "x\n")
	for _, code := range []string{
		`return {toJSON() { sleep(1); return 1 }}`,
		`return {toJSON() { read("f.txt"); return 1 }}`,
	} {
		done := make(chan Result, 1)
		go func() { done <- k.cell(code) }()
		select {
		case res := <-done:
			if len(res.Calls) != 0 {
				t.Errorf("%s: a call ran after the code finished: %+v", code, res.Calls)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: hung", code)
		}
	}
	k.want("1 + 1", "2")
}

func TestCellTimersCancelledAfterSettle(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.second(300 * time.Millisecond)
	start := time.Now()
	k.want(`return (await Promise.race([bash("echo hi"), sleep(60000).then(() => { throw new Error("timeout") })])).output`, "hi")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("a pending guard timer held the result for %v", d)
	}
	k.want(`sleep(50).then(() => write("late.txt", "x")); "ok"`, "ok")
	k.want("1 + 1", "2")
	if _, err := os.Stat(filepath.Join(k.dir, "late.txt")); err == nil {
		t.Error("a sleep fired after the code finished")
	}
	res := k.cellCtx(context.Background(), `bash("sleep 5"); "kept"`, 1)
	if res.IsError || !strings.HasPrefix(res.Text, "kept\nNote: 1 call was still running when the code finished; await") || !strings.Contains(res.Text, "waiting for the calls still running stopped: timed out after 1s") {
		t.Errorf("timeout while waiting for a late call: %+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	res = k.cellCtx(ctx, `bash("sleep 5"); ({a: 1})`, 0)
	if res.IsError || !strings.HasPrefix(res.Text, "{\n \"a\": 1\n}\n") || !strings.Contains(res.Text, "stopped: interrupted by user") {
		t.Errorf("interrupt while waiting for a late call: %+v", res)
	}
}

func TestCellReadRejectsNonText(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("bin", "a\x00b")
	k.file("latin.txt", "caf\xe9\n")
	k.wantErr(`await read("bin")`, "ToolError: binary file, 3 bytes", "use bash")
	k.wantErr(`await read("latin.txt")`, "ToolError: not valid UTF-8", "use bash")
}

func TestCellBashTruncated(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`const r = await bash("seq 1 300000"); [r.truncated, r.output.includes("bytes dropped")].join(" ")`, "true true")
	k.want(`(await bash("seq 1 3")).truncated`, "false")
	res := k.cell(`const r = await bash("seq 1 300000"); r.middle`)
	middle, err := os.ReadFile(strings.Trim(res.Text, "\""))
	if err != nil {
		t.Fatalf("middle %q not readable: %v", res.Text, err)
	}
	if len(middle) < 1000 {
		t.Errorf("middle file holds %d bytes", len(middle))
	}
	if got := k.cell(`(await bash("seq 1 3")).middle`); strings.Contains(got.Text, ".txt") {
		t.Errorf("output that fit still carries a middle: %q", got.Text)
	}
}

func TestCellRedeclaredFunctions(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.file("f.txt", "hi\n")
	k.want(`const read = 1; const jobs = 2; var print = 3; let sleep = 4`, "(no output)")
	k.want(`await sleep(1); console.log("p"); [await read("f.txt"), typeof jobs].join("")`, "p\nhi\nfunction")
}

func TestCellFormatJobsDoNotLeak(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`return {toJSON() { Promise.resolve().then(() => write("late.txt", "x")); Promise.resolve().then(() => console.log("job ran")); return 1 }}`, "job ran\n1")
	res := k.cell(`await sleep(1); 2`)
	if res.IsError || res.Text != "2" || len(res.Calls) != 0 {
		t.Errorf("next cell: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(k.dir, "late.txt")); err == nil {
		t.Error("a promise job queued while formatting wrote a file")
	}
}

func TestCellEndlessFormatJobsStopped(t *testing.T) {
	k := newCellKit(t)
	k.second(100 * time.Millisecond)
	start := time.Now()
	k.want(`return {toJSON() { const spin = () => Promise.resolve().then(spin); spin(); return 3 }}`, "3")
	bound := formatSeconds * k.run.r.unit()
	if d := time.Since(start); d < bound || d > bound+time.Second {
		t.Errorf("an endless job loop held the result for %v, want the %v format bound", d, bound)
	}
	k.second(0)
	k.want(`await sleep(1); 4`, "4")
}

func TestCellParkedFunctionResumesInLaterCell(t *testing.T) {
	t.Parallel()
	k := newCellKit(t)
	k.want(`globalThis.out = []; globalThis.gate = new Promise(r => { globalThis.open = r }); (async () => { await gate; out.push("resumed") })(); "parked"`, "parked")
	k.want(`return {toJSON() { return "formatted" }}`, `"formatted"`)
	k.want(`open(); await sleep(1); out.join()`, "resumed")
}
