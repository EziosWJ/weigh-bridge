package weighing

import (
	"testing"
	"time"
)

func TestMobileLockedValueUsesSnapshot(t *testing.T) {
	firstAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	secondAt := firstAt.Add(2 * time.Hour)
	claim := mobileClaimResponse{
		FirstWeightMilliTonne:  10000,
		FirstAt:                firstAt,
		SecondWeightMilliTonne: 32000,
		SecondAt:               &secondAt,
	}
	weight, at, err := mobileLockedValue(claim, "first")
	if err != nil || weight != 10000 || !at.Equal(firstAt) {
		t.Fatalf("first locked value = %v %v %v", weight, at, err)
	}
	weight, at, err = mobileLockedValue(claim, "second")
	if err != nil || weight != 32000 || !at.Equal(secondAt) {
		t.Fatalf("second locked value = %v %v %v", weight, at, err)
	}
}

func TestMobileLockedValueRejectsMissingSnapshot(t *testing.T) {
	for _, action := range []string{"first", "second"} {
		if _, _, err := mobileLockedValue(mobileClaimResponse{}, action); err == nil {
			t.Fatalf("%s without locked value should fail", action)
		}
	}
	if _, _, err := mobileLockedValue(mobileClaimResponse{}, "other"); err == nil {
		t.Fatal("unknown action should fail")
	}
}

func TestMobileConfirmInputHashIgnoresEvidenceAndSessionToken(t *testing.T) {
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	base := MobileConfirmInput{
		ScaleCode: "WB01", ClientID: "mobile-scanner", RequestID: "mobile-1-first",
		HandoffID: 1, Weight: 10000, WeighedAt: at,
		Business: BusinessInput{Plate: "晋A12345", Direction: "outbound", MaterialID: 1, PartyID: 2},
	}
	first := base
	first.SessionToken = "token-1"
	first.Evidence = snapshot(map[string]any{"images": []string{"a.jpg"}})
	second := base
	second.SessionToken = "token-2"
	second.Evidence = snapshot(map[string]any{"images": []string{"b.jpg"}})
	second.PlateEvidence = snapshot(map[string]any{"candidate": "different"})
	if hash(first) != hash(second) {
		t.Fatal("retry evidence/session token changed the command hash")
	}
	second.Weight++
	if hash(first) == hash(second) {
		t.Fatal("a different locked weight must change the command hash")
	}
}

func TestMakeTicketMarksMobileLockedSources(t *testing.T) {
	task := Task{ID: 1, SiteCode: "SITE01", Direction: "outbound", Business: BusinessInfo{BusinessInput: BusinessInput{Plate: "晋A12345", Direction: "outbound"}}}
	first := WeighRecord{ID: 11, TaskID: 1, Source: mobileLockedSource, Stage: "first", Kind: weighingKind("outbound", "first"), Weight: 10000}
	second := WeighRecord{ID: 12, TaskID: 1, Source: mobileLockedSource, Stage: "second", Kind: weighingKind("outbound", "second"), Weight: 32000}
	ticket, err := makeTicketWithItems(task, first, second, nil, nil, "", false, 1, "手机扫码", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ticket.GrossSource != mobileLockedSource || ticket.TareSource != mobileLockedSource {
		t.Fatalf("sources = %q / %q", ticket.GrossSource, ticket.TareSource)
	}
}
