package agentprinter

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func fakeRunner(outputs map[string]string, errs map[string]error) queueRunner {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		key := strings.TrimSpace(name + " " + strings.Join(args, " "))
		return []byte(outputs[key]), errs[key]
	}
}

func TestHasQueueJobMatchesOnlyTheConfiguredQueue(t *testing.T) {
	output := "Aisino-SK820-raw-424 operator 1024 bytes Mon 20 Oct 2026 10:00:00\nother-queue-7 operator 512 bytes Mon 20 Oct 2026 10:01:00"
	if !hasQueueJob(output, "Aisino-SK820-raw") {
		t.Fatal("expected the configured queue job to be detected")
	}
	if hasQueueJob(output, "Aisino") {
		t.Fatal("a queue prefix must not match a different queue")
	}
	if hasQueueJob(output, "Aisino-SK820") {
		t.Fatal("a queue name that prefixes another queue must not match")
	}
}

func TestCUPSJobIDExtractsRequestID(t *testing.T) {
	got := CUPSJobID("request id is Aisino-SK820-raw-424 (1 file(s))")
	if got != "Aisino-SK820-raw-424" {
		t.Fatalf("CUPSJobID = %q", got)
	}
}

func TestCheckQueueRejectsPendingJob(t *testing.T) {
	run := fakeRunner(map[string]string{
		"lpstat -r":                  "scheduler is running",
		"lpstat -W not-completed -o": "Aisino-SK820-raw-424 operator 1024 bytes now",
		"lpstat -p Aisino-SK820-raw": "printer Aisino-SK820-raw is idle. enabled since now",
	}, nil)
	err := checkQueue(context.Background(), "Aisino-SK820-raw", run)
	if err == nil || !strings.Contains(err.Error(), "未结束作业") {
		t.Fatalf("expected pending-job error, got %v", err)
	}
}

func TestCheckQueueAcceptsIdleQueue(t *testing.T) {
	run := fakeRunner(map[string]string{
		"lpstat -r":                  "scheduler is running",
		"lpstat -W not-completed -o": "",
		"lpstat -p Aisino-SK820-raw": "printer Aisino-SK820-raw is idle. enabled since now",
	}, nil)
	if err := checkQueue(context.Background(), "Aisino-SK820-raw", run); err != nil {
		t.Fatalf("idle queue rejected: %v", err)
	}
}

func TestCheckQueueRejectsDisabledPrinter(t *testing.T) {
	run := fakeRunner(map[string]string{
		"lpstat -r":                  "scheduler is running",
		"lpstat -W not-completed -o": "",
		"lpstat -p Aisino-SK820-raw": "printer Aisino-SK820-raw disabled since now -",
	}, nil)
	err := checkQueue(context.Background(), "Aisino-SK820-raw", run)
	if err == nil || !strings.Contains(err.Error(), "已停用") {
		t.Fatalf("expected disabled-printer error, got %v", err)
	}
}

func TestCheckQueueRejectsMissingQueue(t *testing.T) {
	run := fakeRunner(nil, map[string]error{"lpstat -r": errors.New("boom")})
	err := checkQueue(context.Background(), "Aisino-SK820-raw", run)
	if err == nil || !strings.Contains(err.Error(), "CUPS 不可用") {
		t.Fatalf("expected CUPS error, got %v", err)
	}
	if err := checkQueue(context.Background(), "", run); err == nil || !strings.Contains(err.Error(), "未配置") {
		t.Fatalf("expected missing-queue error, got %v", err)
	}
}
