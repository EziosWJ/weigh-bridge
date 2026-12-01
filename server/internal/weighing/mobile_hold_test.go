package weighing

import (
	"strings"
	"testing"
)

func TestMobileScaleHoldBlockMessageIncludesRemainingTime(t *testing.T) {
	hold := MobileScaleHold{
		Active: true, Status: "held", Action: "second", Plate: "晋JN0432",
		RemainingSeconds: 9*60 + 7,
	}
	message := hold.BlockMessage()
	for _, want := range []string{"称重台使用中", "晋JN0432", "回磅", "9 分 7 秒"} {
		if !strings.Contains(message, want) {
			t.Fatalf("block message %q missing %q", message, want)
		}
	}
}

func TestMobileScaleHoldClaimedMessageWaitsForRelease(t *testing.T) {
	hold := MobileScaleHold{Active: true, Status: "claimed", Action: "first", Plate: "晋JN0430"}
	message := hold.BlockMessage()
	if !strings.Contains(message, "处理中") || !strings.Contains(message, "强制释放") {
		t.Fatalf("claimed message should explain the supervisor path: %s", message)
	}
}
