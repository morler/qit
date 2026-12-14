package orchestration

import (
	"math/rand/v2"
	"slices"
	"strings"
)

type pairedTally struct {
	Planned, Started, Missing, Evaluable                                       int
	FirstKnown, FirstPassed, FinalPassed, LanguageErrors, TracePassed, Repairs int
	InfraRepairs                                                               int
	FirstLower, FirstUpper, RepairsPerTask                                     float64
	FirstFailures, TerminalStatuses, FailedCalls                               map[string]int
	Metrics                                                                    map[string]pairedSpread
}

type pairedSpread struct {
	Mean, Median float64
	N            int
}
type pairedEstimate struct{ Estimate, Lower, Upper float64 }
type pairedContrast struct {
	FirstSuccessPP, RepairsPerTask pairedEstimate
	WorthContinuing                bool
}
type pairedAnalysis struct {
	Groups, CompleteGroups map[string]*pairedTally
	CompletePairs          int
	PairsByTask            map[string]int
	Contrasts              map[string]pairedContrast
	Decision               string
	Reasons, Limitations   []string
}

func analyzePaired(plan pairedPlan, tasks []pairedTask, results map[string]pairedResult, accepted bool) pairedAnalysis {
	a := pairedAnalysis{Groups: map[string]*pairedTally{}, CompleteGroups: map[string]*pairedTally{}, PairsByTask: map[string]int{}, Decision: "维持现状", Limitations: []string{"仅适用于 12 个合成任务及冻结快照；模型仍有随机性。", "缺失会造成选择偏差；引擎预算不等价；样本量有限。", "不构成生产授权；白名单、累计内存及真实工具权限仍未验证。"}}
	for _, g := range []string{"A", "B", "C"} {
		a.Groups[g] = newPairedTally()
		a.CompleteGroups[g] = newPairedTally()
	}
	totals := map[string]map[string][]float64{"A": {}, "B": {}, "C": {}}
	for _, s := range plan.Samples {
		r, started := results[s.ID]
		tallyPaired(a.Groups[s.Group], r, started)
		if started && r.Status != "" {
			collectPairedMetrics(totals[s.Group], r.Stats.Requests)
		}
	}
	for g, metrics := range totals {
		for _, name := range []string{"requests", "modelMs", "workerMs", "inputTokens", "outputTokens", "cachedTokens", "reasoningTokens"} {
			a.Groups[g].Metrics[name] = spreadPaired(metrics[name])
		}
	}
	delta := map[string][4]float64{}
	for i := 0; i+2 < len(plan.Samples); i += 3 {
		triplet := plan.Samples[i : i+3]
		var pair [3]pairedResult
		complete := true
		for _, s := range triplet {
			r := results[s.ID]
			pair[s.Group[0]-'A'] = r
			complete = complete && pairedEvaluable(r)
		}
		if !complete {
			continue
		}
		task := triplet[0].Task
		a.CompletePairs++
		a.PairsByTask[task]++
		for j, r := range pair {
			tallyPaired(a.CompleteGroups[string(rune('A'+j))], r, true)
		}
		x := delta[task]
		x[0] += firstPaired(pair[1]) - firstPaired(pair[0])
		x[1] += float64(pairedRepairs(pair[1].Stats) - pairedRepairs(pair[0].Stats))
		x[2] += firstPaired(pair[2]) - firstPaired(pair[1])
		x[3] += float64(pairedRepairs(pair[2].Stats) - pairedRepairs(pair[1].Stats))
		delta[task] = x
	}
	if !accepted {
		a.Reasons = append(a.Reasons, "正式日志或入口验收未通过")
	}
	if a.CompletePairs < 60 {
		a.Reasons = append(a.Reasons, "完整配对不足 60")
	}
	var taskMeans [][4]float64
	for _, t := range tasks {
		n := a.PairsByTask[t.ID]
		a.PairsByTask[t.ID] = n
		if n < 4 {
			a.Reasons = append(a.Reasons, "完整配对不足 4："+t.ID)
		}
		if n > 0 {
			x := delta[t.ID]
			for j := range x {
				x[j] /= float64(n)
			}
			taskMeans = append(taskMeans, x)
		}
	}
	if len(taskMeans) == len(tasks) && len(tasks) > 0 {
		estimates := bootstrapPaired(taskMeans)
		ba, cb := contrastPaired(estimates[0], estimates[1]), contrastPaired(estimates[2], estimates[3])
		a.Contrasts = map[string]pairedContrast{"B-A": ba, "C-B": cb}
		if len(a.Reasons) == 0 {
			switch {
			case cb.WorthContinuing && ba.FirstSuccessPP.Estimate+cb.FirstSuccessPP.Estimate >= -5-1e-12 && ba.RepairsPerTask.Estimate+cb.RepairsPerTask.Estimate <= .05+1e-12:
				a.Decision = "继续评估 ELPS"
			case ba.WorthContinuing:
				a.Decision = "只推进 JS 编排原语"
			}
		}
	}
	for _, groups := range []map[string]*pairedTally{a.Groups, a.CompleteGroups} {
		for _, g := range groups {
			if g.Evaluable > 0 {
				g.RepairsPerTask = float64(g.Repairs-g.InfraRepairs) / float64(g.Evaluable)
			}
			if g.Planned > 0 {
				g.FirstLower = float64(g.FirstPassed) / float64(g.Planned)
				g.FirstUpper = float64(g.FirstPassed+g.Planned-g.FirstKnown) / float64(g.Planned)
			}
		}
	}
	return a
}

func newPairedTally() *pairedTally {
	return &pairedTally{FirstFailures: map[string]int{}, TerminalStatuses: map[string]int{}, FailedCalls: map[string]int{}, Metrics: map[string]pairedSpread{}}
}
func pairedEvaluable(r pairedResult) bool {
	return r.Status != "" && r.Status != "infrastructure-failure"
}
func firstPaired(r pairedResult) float64 {
	if r.Status == "success" && r.Stats.FirstFailure == "" {
		return 100
	}
	return 0
}
func pairedRepairs(s pilotStats) int {
	n := 0
	for _, r := range s.Requests {
		if strings.HasSuffix(r.Attempt, pilotRepairSuffix) {
			n++
		}
	}
	return n
}

func tallyPaired(g *pairedTally, r pairedResult, started bool) {
	g.Planned++
	if started {
		g.Started++
	}
	if r.Status == "" {
		g.Missing++
		return
	}
	g.TerminalStatuses[r.Status]++
	if r.Stats.FirstFailure != "" {
		g.FirstFailures[r.Stats.FirstFailure]++
	}
	if pairedEvaluable(r) {
		g.Evaluable++
	}
	if pairedEvaluable(r) || r.Stats.FirstFailure == "language-error" {
		g.FirstKnown++
	}
	if firstPaired(r) > 0 {
		g.FirstPassed++
	}
	if r.Status == "success" {
		g.FinalPassed++
	}
	if r.Stats.FirstFailure == "language-error" {
		g.LanguageErrors++
	}
	if r.Stats.TracePassed && pairedEvaluable(r) {
		g.TracePassed++
	}
	repairs := pairedRepairs(r.Stats)
	g.Repairs += repairs
	if !pairedEvaluable(r) {
		g.InfraRepairs += repairs
	}
	for k, n := range r.Stats.FailedCalls {
		g.FailedCalls[k] += n
	}
}

func collectPairedMetrics(m map[string][]float64, requests []pilotRequestStats) {
	m["requests"] = append(m["requests"], float64(len(requests)))
	if len(requests) == 0 {
		return
	}
	var model, worker float64
	workerKnown := false
	names := [4]string{"inputTokens", "outputTokens", "cachedTokens", "reasoningTokens"}
	var sums [4]float64
	counts := [4]int{}
	for _, r := range requests {
		model += float64(r.ModelMS)
		if r.WorkerMS != nil {
			worker += float64(*r.WorkerMS)
			workerKnown = true
		}
		for i, n := range [4]*int{r.Usage.Input, r.Usage.Output, r.Usage.Cached, r.Usage.Reasoning} {
			if n != nil {
				sums[i] += float64(*n)
				counts[i]++
			}
		}
	}
	m["modelMs"] = append(m["modelMs"], model)
	if workerKnown {
		m["workerMs"] = append(m["workerMs"], worker)
	}
	for i, name := range names {
		if counts[i] == len(requests) {
			m[name] = append(m[name], sums[i])
		}
	}
}

func spreadPaired(xs []float64) pairedSpread {
	n := len(xs)
	if n == 0 {
		return pairedSpread{}
	}
	slices.Sort(xs)
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return pairedSpread{sum / float64(n), (xs[(n-1)/2] + xs[n/2]) / 2, n}
}

func bootstrapPaired(tasks [][4]float64) (out [4]pairedEstimate) {
	const reps = 10000
	n := len(tasks)
	var draws [4][reps]float64
	for _, t := range tasks {
		for j, x := range t {
			out[j].Estimate += x / float64(n)
		}
	}
	rng := rand.New(rand.NewPCG(76, 1))
	for i := range reps {
		var draw [4]float64
		for range n {
			for j, x := range tasks[rng.IntN(n)] {
				draw[j] += x
			}
		}
		for j, x := range draw {
			draws[j][i] = x / float64(n)
		}
	}
	for j := range out {
		slices.Sort(draws[j][:])
		out[j].Lower = draws[j][249]
		out[j].Upper = draws[j][9749]
	}
	return
}

func contrastPaired(first, retry pairedEstimate) pairedContrast {
	const eps = 1e-12
	worth := first.Estimate >= 5-eps && first.Lower > 0 && retry.Upper <= .05+eps || retry.Estimate <= -.10+eps && retry.Upper < 0 && first.Lower >= -5-eps
	return pairedContrast{first, retry, worth}
}
