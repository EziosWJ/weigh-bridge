package agentprinter

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// queueRunner is injectable so the preflight rules can be unit tested without
// a CUPS installation. Production always uses the local lpstat binary.
type queueRunner func(context.Context, string, ...string) ([]byte, error)

func runQueueCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// The onsite host runs a Chinese locale. Force the stable CUPS wording the
	// preflight parser expects; queue/job names themselves are ASCII.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	return cmd.CombinedOutput()
}

// CheckQueue refuses to submit a new job while the physical queue is unable to
// make progress. A stuck CUPS job must be resolved onsite instead of silently
// stacking every reprint behind it.
func CheckQueue(ctx context.Context, queue string) error {
	return checkQueue(ctx, queue, runQueueCommand)
}

func checkQueue(ctx context.Context, queue string, run queueRunner) error {
	queue = strings.TrimSpace(queue)
	if queue == "" {
		return fmt.Errorf("打印队列未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	scheduler, err := run(ctx, "lpstat", "-r")
	text := strings.TrimSpace(string(scheduler))
	if err != nil {
		return fmt.Errorf("CUPS 不可用：%s", text)
	}
	if !strings.Contains(strings.ToLower(text), "scheduler is running") {
		return fmt.Errorf("CUPS 未运行：%s", text)
	}

	jobs, err := run(ctx, "lpstat", "-W", "not-completed", "-o")
	text = strings.TrimSpace(string(jobs))
	if err != nil {
		return fmt.Errorf("读取打印队列失败：%s", text)
	}
	if hasQueueJob(text, queue) {
		return fmt.Errorf("打印机有未结束作业，请现场处理")
	}

	printer, err := run(ctx, "lpstat", "-p", queue)
	text = strings.TrimSpace(string(printer))
	if err != nil {
		return fmt.Errorf("打印机不可用：%s", text)
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "disabled") || strings.Contains(lower, "not accepting") {
		return fmt.Errorf("打印机队列已停用，请现场恢复")
	}
	return nil
}

func hasQueueJob(output, queue string) bool {
	prefix := strings.TrimSpace(queue) + "-"
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		// CUPS prints "<queue>-<job number>"; checking the numeric suffix
		// avoids treating a queue name that prefixes another queue as busy.
		rest := strings.TrimPrefix(line, prefix)
		number := rest
		if fields := strings.Fields(rest); len(fields) > 0 {
			number = fields[0]
		}
		if number == "" {
			continue
		}
		allDigits := true
		for _, r := range number {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return true
		}
	}
	return false
}

var cupsJobPattern = regexp.MustCompile(`\b[A-Za-z0-9][A-Za-z0-9_.-]*-\d+\b`)

// CUPSJobID extracts the destination-job id from lp's "request id is ..."
// output so the cloud and maintenance page can point at the exact CUPS job.
func CUPSJobID(output string) string {
	return cupsJobPattern.FindString(output)
}
