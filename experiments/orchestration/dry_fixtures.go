package orchestration

import "encoding/json"

type dryFixture struct {
	task    pairedTask
	sources map[string][]string
}

func dryFixtures() []dryFixture {
	return []dryFixture{
		{
			task: pairedTask{ID: "dry-batch", Marks: []string{"dry-amber"}, Cells: []pairedCell{
				{ID: "gather", Status: "ok", Output: json.RawMessage(`[5,null]`), Waves: [][]pairedCall{{
					{Tool: "echo", Args: map[string]any{"value": float64(5)}, Status: "ok", Value: json.RawMessage("5")},
					{Tool: "fail", Args: map[string]any{"reason": "dry-probe"}, Status: "tool-failure"},
				}}},
				{ID: "stamp", Status: "ok", Output: json.RawMessage(`"dry-amber"`), Waves: [][]pairedCall{{
					{Tool: "mark", Args: map[string]any{"id": "dry-amber"}, Status: "ok", Value: json.RawMessage(`"dry-amber"`)},
				}}},
			}},
			sources: map[string][]string{
				"A": {`const v = await Promise.all([echo({value:5}), fail({reason:"dry-probe"}).catch(() => null)]); return JSON.stringify(v);`, `return JSON.stringify(await mark({id:"dry-amber"}));`},
				"B": {`const v = await runAll([task("echo", {value:5}), task("fail", {reason:"dry-probe"})]); return v.map(r => r.ok ? r.value : null);`, `return (await call("mark", {id:"dry-amber"})).value;`},
				"C": {`(let ((r (run-all (vector (task "echo" (sorted-map "value" 5)) (task "fail" (sorted-map "reason" "dry-probe")))))) (vector (get (nth r 0) "value") (if (get (nth r 1) "ok") "unexpected" ())))`, `(get (call "mark" (sorted-map "id" "dry-amber")) "value")`},
			},
		},
		{
			task: pairedTask{ID: "dry-cancel-resume", Cells: []pairedCell{
				{ID: "abort", Status: "cancelled", CancelOnStart: true, Waves: [][]pairedCall{{{Tool: "echo", Args: map[string]any{"value": "暂停"}, Status: "dropped"}}}},
				{ID: "resume", Status: "ok", Output: json.RawMessage(`"续跑"`), Waves: [][]pairedCall{{{Tool: "echo", Args: map[string]any{"value": "续跑"}, Status: "ok", Value: json.RawMessage(`"续跑"`)}}}},
			}},
			sources: map[string][]string{
				"A": {`let retained = "续跑"; return JSON.stringify(await echo({value:"暂停"}));`, `return JSON.stringify(await echo({value:retained}));`},
				"B": {`let retained = "续跑"; return (await call("echo", {value:"暂停"})).value;`, `return (await call("echo", {value:retained})).value;`},
				"C": {`(set 'retained "续跑") (get (call "echo" (sorted-map "value" "暂停")) "value")`, `(get (call "echo" (sorted-map "value" retained)) "value")`},
			},
		},
	}
}
