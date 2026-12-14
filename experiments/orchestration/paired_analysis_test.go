package orchestration

import (
	"math"
	"testing"
)

func TestFormalAnalysisDecision(t *testing.T) {
	t.Parallel()
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadPairedTasks(pairedFixtureTaskData)
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]pairedResult{}
	for _, s := range plan.Samples {
		if s.Group == "C" {
			results[s.ID] = pairedResult{Status: "success", Stats: pilotStats{TracePassed: true}}
		} else {
			results[s.ID] = pairedResult{Status: "success", Stats: pilotStats{FirstFailure: "language-error", TracePassed: true, Requests: []pilotRequestStats{{Attempt: "step"}, {Attempt: "step-repair"}}}}
		}
	}
	a := analyzePaired(plan, tasks, results, true)
	if a.CompletePairs != 72 || a.Decision != "继续评估 ELPS" || a.Groups["B"].FirstPassed != 0 || a.Groups["B"].FinalPassed != 72 || a.Contrasts["C-B"].FirstSuccessPP.Lower != 100 || a.Contrasts["C-B"].RepairsPerTask.Upper != -1 {
		t.Fatalf("unexpected decision: %+v", a)
	}
	if got := analyzePaired(plan, tasks, results, false); got.Decision != "维持现状" || len(got.Reasons) == 0 {
		t.Fatalf("accepted invalid log: %+v", got)
	}
	for _, s := range plan.Samples {
		if s.Task == tasks[0].ID && s.Group == "A" && s.Repeat < 3 {
			results[s.ID] = pairedResult{Status: "infrastructure-failure", Stats: pilotStats{FirstFailure: "language-error"}}
		}
	}
	a = analyzePaired(plan, tasks, results, true)
	if a.CompletePairs != 69 || a.PairsByTask[tasks[0].ID] != 3 || a.Decision != "维持现状" || a.Groups["A"].FirstKnown != 72 || a.CompleteGroups["C"].FirstPassed != 69 {
		t.Fatalf("unexpected attrition: %+v", a)
	}
}

func TestFormalMetricsMissingVersusZero(t *testing.T) {
	t.Parallel()
	m := map[string][]float64{}
	collectPairedMetrics(m, []pilotRequestStats{{Usage: pilotUsage{Input: new(0), Cached: new(0)}, ModelMS: 2, WorkerMS: new(int64(3))}, {Usage: pilotUsage{Input: new(5)}, ModelMS: 4}})
	collectPairedMetrics(m, []pilotRequestStats{{Usage: pilotUsage{Input: new(0), Cached: new(0)}, ModelMS: 10}})
	if got := spreadPaired(m["inputTokens"]); got.N != 2 || math.Abs(got.Median-2.5) > 1e-12 {
		t.Fatalf("input: %+v", got)
	}
	if got := spreadPaired(m["cachedTokens"]); got.N != 1 || got.Mean != 0 {
		t.Fatalf("cached: %+v", got)
	}
	if got := spreadPaired(m["workerMs"]); got.N != 1 || got.Mean != 3 {
		t.Fatalf("worker: %+v", got)
	}
}

func TestFormalDecisionBaselineGuard(t *testing.T) {
	t.Parallel()
	plan, err := loadPairedPlan(".")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := loadPairedTasks(pairedFixtureTaskData)
	if err != nil {
		t.Fatal(err)
	}
	rs := map[string]pairedResult{}
	for _, s := range plan.Samples {
		status := "success"
		if s.Group == "B" || s.Group == "C" && s.Repeat < 2 {
			status = "semantic-failure"
		}
		rs[s.ID] = pairedResult{Status: status}
	}
	a := analyzePaired(plan, tasks, rs, true)
	if !a.Contrasts["C-B"].WorthContinuing || a.Decision != "维持现状" || len(a.Reasons) != 0 {
		t.Fatalf("baseline guard failed: %+v", a)
	}
}
