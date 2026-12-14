package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const pilotMode = "local-model-pilot"

const pilotInstruction = "每轮只回复当前 cell 的源代码：不要代码围栏、解释或多份答案。当前任务内共享运行状态，不同任务互相隔离。按要求实际调用模拟工具并返回结果，不要只写预期答案。每个 cell 允许尝试调用 16 次工具，同一会话最多同时执行 2 次。只使用本说明列出的能力；不能访问真实工具、文件、命令或网络。"

var pilotPrompts = [2][2]string{
	{"并行调用 echo（值为 5）和 fail（原因为 dry-probe）。按这个顺序返回结果数组，失败位置用 null。", "调用 mark，id 为 dry-amber，返回工具结果中的值。"},
	{"在跨 cell 状态里保存字符串「续跑」，然后调用 echo，值为「暂停」。", "读取上轮保存的字符串作为 echo 的值，调用并返回工具结果中的值。"},
}

const basaltModel = "Qwen4-35B-A3B"
const basaltSamplePrefix = "basalt-pilot-"
const strataModel = "Swift-Qwen4-35B-A3B"
const strataSamplePrefix = "strata-pilot-"
const profileSamplePrefix = "profile-pilot-"
const pilotRepairSuffix = "-repair"

func isLivePilotSample(id string) bool {
	return strings.HasPrefix(id, basaltSamplePrefix) || strings.HasPrefix(id, strataSamplePrefix) || strings.HasPrefix(id, profileSamplePrefix)
}

type pilotStats struct {
	Requests     []pilotRequestStats `json:"requests"`
	FirstFailure string              `json:"firstFailure,omitempty"`
	FailedCalls  map[string]int      `json:"failedCalls,omitempty"`
	TracePassed  bool                `json:"tracePassed,omitempty"`
}

type pilotRequestStats struct {
	Attempt  string     `json:"attempt"`
	Model    string     `json:"model,omitempty"`
	Usage    pilotUsage `json:"usage"`
	ModelMS  int64      `json:"modelMs"`
	WorkerMS *int64     `json:"workerMs,omitempty"`
	Status   string     `json:"status"`
}

func LocalPilot(ctx context.Context, out io.Writer, dir, endpoint string) error {
	model, err := newPilotModel(endpoint)
	if err != nil {
		return err
	}
	return runPilot(ctx, out, dir, model, pilotMode, "pilot-")
}

func BasaltPilot(ctx context.Context, out io.Writer, dir string) error {
	model, err := newPilotModel("http://127.0.0.1:8009/v1/responses")
	if err != nil {
		return err
	}
	model.snapshot = basaltModel
	return runPilot(ctx, out, dir, model, "basalt-model-pilot", basaltSamplePrefix)
}

func StrataPilot(ctx context.Context, out io.Writer, dir string) error {
	model, err := newPilotTransport("http://127.0.0.1:8009/v1/chat/completions", "/v1/chat/completions")
	if err != nil {
		return err
	}
	model.snapshot, model.chat = strataModel, true
	return runPilot(ctx, out, dir, model, "strata-model-pilot", strataSamplePrefix)
}

func runPilot(ctx context.Context, out io.Writer, dir string, model pilotModel, mode, prefix string) error {
	cfg, err := loadDryConfig(dir)
	if err != nil {
		return err
	}
	guides := make(map[string]string, 3)
	for _, group := range []string{"A", "B", "C"} {
		b, err := os.ReadFile(filepath.Join(dir, "guides", string(group[0]+'a'-'A')+".md"))
		if err != nil {
			return err
		}
		guides[group] = pilotInstruction + "\n\n" + string(b)
	}
	if err := verifyDrySandbox(ctx); err != nil {
		return err
	}
	fixtures := dryFixtures()
	samples := dryPlan(cfg, fixtures, false)
	header := makeDryHeader(cfg)
	header.Mode = mode
	live := isLivePilotSample(prefix)
	if live {
		header.Model = model.snapshot
	}
	log := json.NewEncoder(out)
	if err := log.Encode(header); err != nil {
		return err
	}
	failed := 0
	for _, sample := range samples {
		if err := ctx.Err(); err != nil {
			return err
		}
		sample.ID = prefix + sample.ID
		if err := log.Encode(dryRecord{Kind: "start", drySample: sample}); err != nil {
			return err
		}
		stats := &pilotStats{Requests: []pilotRequestStats{}}
		status, err := runPilotSample(ctx, model, guides[sample.Group], sample, fixtures[sample.Index], stats)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		record := dryRecord{Kind: "end", drySample: sample, Status: status}
		var end any = record
		if live {
			end = struct {
				dryRecord
				Stats *pilotStats `json:"stats"`
			}{record, stats}
		}
		if logErr := log.Encode(end); logErr != nil {
			return logErr
		}
		if err != nil {
			return err
		}
		if status != "success" {
			failed++
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := log.Encode(map[string]any{"kind": "complete", "samples": len(samples), "unexpected": failed}); err != nil {
		return err
	}
	if failed != 0 {
		return fmt.Errorf("%d local pilot samples failed", failed)
	}
	return nil
}

func runPilotSample(ctx context.Context, model pilotModel, instructions string, sample drySample, fixture dryFixture, stats *pilotStats) (string, error) {
	pipe, err := openPilotPipe(ctx, sample)
	if err != nil {
		stats.FirstFailure = pilotWorkerFailure(err)
		if sample.Formal && stats.FirstFailure == "infrastructure-failure" {
			return stats.FirstFailure, fmt.Errorf("formal worker did not pass startup: %w", err)
		}
		return stats.FirstFailure, nil
	}
	defer pipe.close()
	status, err := runPilotCells(ctx, model, instructions, sample, fixture, stats, pipe)
	if stats.FirstFailure == "" && status != "success" {
		stats.FirstFailure = status
	}
	return status, err
}

func runPilotCells(ctx context.Context, model pilotModel, instructions string, sample drySample, fixture dryFixture, stats *pilotStats, pipe *pilotPipe) (string, error) {
	task := fixture.task
	live := sample.Formal || isLivePilotSample(sample.ID)
	var input []json.RawMessage
	var feedback string
	var outcomes []pairedOutcome
	var failedCell string
	for i := 0; i < len(task.Cells); {
		cell := task.Cells[i]
		attempt := cell.ID
		if failedCell == cell.ID {
			attempt += pilotRepairSuffix
		}
		prompt := cell.Prompt
		if !sample.Matrix {
			prompt = pilotPrompts[sample.Index][i]
		}
		if feedback != "" {
			prompt = feedback + "\n\n" + prompt
		}
		msg, err := json.Marshal(map[string]string{"role": "user", "content": prompt})
		if err != nil {
			return "infrastructure-failure", nil
		}
		input = append(input, msg)
		if sample.Formal && len(stats.Requests) >= len(task.Cells)+1 {
			return "infrastructure-failure", errors.New("formal sample reached the frozen request cap")
		}
		stats.Requests = append(stats.Requests, pilotRequestStats{Attempt: attempt})
		request := &stats.Requests[len(stats.Requests)-1]
		started := time.Now()
		if sample.Formal {
			model.reportModel = &request.Model
		}
		source, items, status, err := model.request(ctx, instructions, input, &request.Usage)
		request.ModelMS = time.Since(started).Milliseconds()
		request.Status = status
		if err != nil || status != "" {
			return status, err
		}
		if !live && source != fixture.sources[sample.Group][i] {
			request.Status = "unexpected-fixture-source"
			return request.Status, nil
		}
		input = append(input, items...)
		var reply dryReply
		started = time.Now()
		err = pipe.exchange(&source, &reply)
		request.WorkerMS = new(time.Since(started).Milliseconds())
		if err != nil {
			request.Status = pilotWorkerFailure(err)
			return request.Status, nil
		}
		if reply.Failure != "" {
			request.Status = reply.Failure
			if reply.Failure != "language-error" || !live || failedCell != "" {
				return reply.Failure, nil
			}
			failedCell, stats.FirstFailure = cell.ID, reply.Failure
			stats.FailedCalls = make(map[string]int)
			for _, event := range reply.Trace {
				if event.Cell != failedCell || event.Kind != "submit" {
					continue
				}
				switch event.Tool {
				case "echo", "fail", "mark":
					stats.FailedCalls[event.Tool]++
				default:
					stats.FailedCalls["other"]++
				}
			}
			b, err := json.Marshal(map[string]string{"status": reply.Failure, "error": reply.Diagnostic})
			if err != nil {
				return "infrastructure-failure", nil
			}
			feedback = string(b)
			continue
		}
		if len(reply.Outcomes) != 1 || reply.Outcomes[0].Cell != attempt {
			request.Status = "infrastructure-failure"
			return request.Status, nil
		}
		outcome := reply.Outcomes[0]
		outcome.Cell = cell.ID
		outcomes = append(outcomes, outcome)
		prefix := task
		if i+1 < len(task.Cells) {
			prefix.Cells = task.Cells[:i+1]
			prefix.Marks = pilotMarks(prefix.Cells)
		}
		score := scorePaired(prefix, sample.Group, sample.ID, outcomes, pilotAdoptedTrace(reply, failedCell), reply.Marks)
		if sample.Formal && i+1 == len(task.Cells) {
			stats.TracePassed = score.TraceOK
		}
		if !score.passed() {
			request.Status = "semantic-failure"
			return request.Status, nil
		}
		result := map[string]any{"status": cell.Status}
		if cell.Status == "ok" {
			var failures []string
			for _, wave := range cell.Waves {
				for _, call := range wave {
					if call.Status == "tool-failure" {
						failures = append(failures, call.Args["reason"].(string))
					}
				}
			}
			v, err := pairedOutput(sample.Group, reply.Outcomes[0].Value, failures)
			if err != nil {
				return "infrastructure-failure", nil
			}
			result["value"] = v
		}
		b, err := json.Marshal(result)
		if err != nil {
			return "infrastructure-failure", nil
		}
		feedback = string(b)
		request.Status = cell.Status
		i++
	}
	if err := pipe.finish(); err != nil {
		return pilotWorkerFailure(err), nil
	}
	return "success", nil
}

func pilotAdoptedTrace(reply dryReply, failedCell string) []TraceEvent {
	trace := reply.traceEvents()
	if failedCell == "" {
		return trace
	}
	adopted := trace[:0]
	for _, event := range trace {
		if event.Cell == failedCell {
			continue
		}
		if event.Cell == failedCell+pilotRepairSuffix {
			event.Cell = failedCell
		}
		adopted = append(adopted, event)
	}
	return adopted
}

func pilotMarks(cells []pairedCell) []string {
	var marks []string
	for _, cell := range cells {
		for _, wave := range cell.Waves {
			for _, call := range wave {
				if call.Tool == "mark" && call.Status == "ok" {
					marks = append(marks, call.Args["id"].(string))
				}
			}
		}
	}
	return marks
}

func pilotWorkerFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "worker-timeout"
	}
	return "infrastructure-failure"
}
