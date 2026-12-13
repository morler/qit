package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const pilotMode = "local-model-pilot"

const pilotInstruction = "每轮只回复当前 cell 的源代码：不要代码围栏、解释或多份答案。当前任务内共享运行状态，不同任务互相隔离。按要求实际调用模拟工具并返回结果，不要只写预期答案。每个 cell 允许尝试调用 16 次工具，同一会话最多同时执行 2 次。只使用本说明列出的能力；不能访问真实工具、文件、命令或网络。"

var pilotPrompts = [2][2]string{
	{"并行调用 echo（值为 5）和 fail（原因为 dry-probe）。按这个顺序返回结果数组，失败位置用 null。", "调用 mark，id 为 dry-amber，返回工具结果中的值。"},
	{"在跨 cell 状态里保存字符串「续跑」，然后调用 echo，值为「暂停」。", "读取上轮保存的字符串作为 echo 的值，调用并返回工具结果中的值。"},
}

const basaltModel = "Qwen4-35B-A3B"
const basaltSamplePrefix = "basalt-pilot-"

func LocalPilot(ctx context.Context, out io.Writer, dir, endpoint string) error {
	return localPilot(ctx, out, dir, endpoint, "")
}

func BasaltPilot(ctx context.Context, out io.Writer, dir string) error {
	return localPilot(ctx, out, dir, "http://127.0.0.1:8009/v1/responses", basaltModel)
}

func localPilot(ctx context.Context, out io.Writer, dir, endpoint, liveModel string) error {
	model, err := newPilotModel(endpoint)
	if err != nil {
		return err
	}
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
	header.Mode = pilotMode
	if liveModel != "" {
		model.snapshot = liveModel
		header.Mode = "basalt-model-pilot"
		header.Model = liveModel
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
		if liveModel != "" {
			sample.ID = basaltSamplePrefix + sample.ID
		} else {
			sample.ID = "pilot-" + sample.ID
		}
		if err := log.Encode(dryRecord{Kind: "start", drySample: sample}); err != nil {
			return err
		}
		status, err := runPilotSample(ctx, model, guides[sample.Group], sample, fixtures[sample.Index])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if err := log.Encode(dryRecord{Kind: "end", drySample: sample, Status: status}); err != nil {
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

func runPilotSample(ctx context.Context, model pilotModel, instructions string, sample drySample, fixture dryFixture) (string, error) {
	task := fixture.task
	pipe, err := openPilotPipe(ctx, sample)
	if err != nil {
		return pilotWorkerFailure(err), nil
	}
	defer pipe.close()
	var input []json.RawMessage
	var feedback string
	var outcomes []pairedOutcome
	for i, cell := range task.Cells {
		prompt := pilotPrompts[sample.Index][i]
		if i > 0 {
			prompt = feedback + "\n\n" + prompt
		}
		msg, err := json.Marshal(map[string]string{"role": "user", "content": prompt})
		if err != nil {
			return "infrastructure-failure", nil
		}
		input = append(input, msg)
		source, items, status, err := model.request(ctx, instructions, input)
		if err != nil || status != "" {
			return status, err
		}
		if model.snapshot == pilotSnapshot && source != fixture.sources[sample.Group][i] {
			return "unexpected-fixture-source", nil
		}
		input = append(input, items...)
		var reply dryReply
		if err := pipe.exchange(&source, &reply); err != nil {
			return pilotWorkerFailure(err), nil
		}
		if reply.Failure != "" {
			return reply.Failure, nil
		}
		if len(reply.Outcomes) != 1 {
			return "infrastructure-failure", nil
		}
		outcomes = append(outcomes, reply.Outcomes[0])
		prefix := task
		if i+1 < len(task.Cells) {
			prefix.Cells = task.Cells[:i+1]
			prefix.Marks = pilotMarks(prefix.Cells)
		}
		if !scorePaired(prefix, sample.Group, sample.ID, outcomes, reply.traceEvents(), reply.Marks).passed() {
			return "semantic-failure", nil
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
	}
	if err := pipe.finish(); err != nil {
		return pilotWorkerFailure(err), nil
	}
	return "success", nil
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
