//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/wecomnotify"
)

func TestPostgresWecomSummaryRuleCRUDStatsAndOutbox(t *testing.T) {
	f := newWecomFixture(t)
	repo := wecomnotify.NewRepository(f.db.GORM)
	service := wecomnotify.NewService(repo, make([]byte, 32), nil, nil)
	ctx := context.Background()
	actor := audit.Event{Metadata: audit.Metadata{ActorID: 1}}

	// Two tickets for two different materials; a material-scoped rule only
	// summarizes its own material.
	first := f.manualSupplement("晋A10001", "outbound", "10.000", "30.000")
	f.manualSupplement("晋A10002", "outbound", "15.000", "40.000")
	var materialID int64
	if err := f.db.GORM.Raw("SELECT material_id FROM wb_transport_task WHERE id = ?", first.TaskID).Scan(&materialID).Error; err != nil || materialID == 0 {
		t.Fatalf("material id = %d, err=%v", materialID, err)
	}

	// Invalid push time before cutover is rejected.
	if _, err := service.SaveSummaryRule(ctx, wecomnotify.SummaryRuleInput{
		Name: "酒糟业务日简报", MaterialID: &materialID, CutoverHour: 3, PushTime: "02:30", Enabled: true,
	}, actor); !errors.Is(err, wecomnotify.ErrInvalid) {
		t.Fatalf("invalid push time err = %v", err)
	}

	rule, err := service.SaveSummaryRule(ctx, wecomnotify.SummaryRuleInput{
		Name: "酒糟业务日简报", MaterialID: &materialID, CutoverHour: 3, PushTime: "03:05", Enabled: true,
	}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if rule.ID == 0 || rule.Version != 1 || !rule.Enabled || rule.MaterialID == nil || *rule.MaterialID != materialID || rule.MaterialName == "" || rule.PushTime != "03:05" {
		t.Fatalf("created rule = %+v", rule)
	}
	updated, err := service.SaveSummaryRule(ctx, wecomnotify.SummaryRuleInput{
		ID: rule.ID, Version: rule.Version, Name: "酒糟业务日简报", MaterialID: &materialID,
		CutoverHour: 3, PushTime: "08:00", Enabled: false,
	}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || updated.Enabled || updated.PushTime != "08:00" {
		t.Fatalf("updated rule = %+v", updated)
	}
	if _, err := service.SaveSummaryRule(ctx, wecomnotify.SummaryRuleInput{
		ID: rule.ID, Version: 1, Name: "过期版本", MaterialID: &materialID, CutoverHour: 3, PushTime: "08:00",
	}, actor); !errors.Is(err, wecomnotify.ErrConflict) {
		t.Fatalf("stale version err = %v", err)
	}
	rules, err := service.ListSummaryRules(ctx)
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %+v err=%v", rules, err)
	}
	if rules[0].MaterialName == "" || rules[0].MaterialID == nil || *rules[0].MaterialID != materialID {
		t.Fatalf("listed rule = %+v", rules[0])
	}

	// Stats only count the scoped material's valid ticket.
	now := time.Now()
	card, err := repo.SummaryStats(ctx, updated, now.Add(-2*time.Hour), now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if card.TicketCount != 1 || card.OutboundCount != 1 || card.InboundCount != 0 ||
		card.NetMilliTonne != 20000 || card.OutboundNetMilliTonne != 20000 || len(card.Parties) != 1 {
		t.Fatalf("stats card = %+v", card)
	}

	// Enqueue is idempotent by event key and stores a task-less summary fact.
	card.RuleName = updated.Name
	card.MaterialName = updated.MaterialName
	card.BusinessDate = "2026-12-23"
	eventKey := wecomnotify.SummaryEventKey(updated.ID, card.BusinessDate)
	if err := repo.EnqueueSummaryEvent(ctx, updated, card, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnqueueSummaryEvent(ctx, updated, card, now); err != nil {
		t.Fatal(err)
	}
	var eventCount int64
	if err := f.db.GORM.Raw("SELECT COUNT(*) FROM wb_wecom_notify_event WHERE event_key = ? AND event_type = ? AND task_id IS NULL", eventKey, wecomnotify.EventSummary).Scan(&eventCount).Error; err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("summary event count = %d", eventCount)
	}
	var factRaw string
	if err := f.db.GORM.Raw("SELECT fact::text FROM wb_wecom_notify_event WHERE event_key = ?", eventKey).Scan(&factRaw).Error; err != nil {
		t.Fatal(err)
	}
	var fact wecomnotify.Fact
	if err := json.Unmarshal([]byte(factRaw), &fact); err != nil || fact.Summary == nil || fact.Summary.NetMilliTonne != 20000 || fact.Summary.BusinessDate != "2026-12-23" {
		t.Fatalf("stored fact = %s err=%v", factRaw, err)
	}
	if exists, err := repo.HasSummaryEvent(ctx, eventKey); err != nil || !exists {
		t.Fatalf("HasSummaryEvent = %v, %v", exists, err)
	}
	// The queue must claim task-less summary events alongside ticket events.
	claimed, err := repo.ClaimEvents(ctx, "worker-1", now, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundSummary := false
	for _, event := range claimed {
		if event.EventKey != eventKey {
			continue
		}
		foundSummary = true
		if event.EventType != wecomnotify.EventSummary || event.TaskID != 0 {
			t.Fatalf("summary event = type %q task %d", event.EventType, event.TaskID)
		}
		if err := repo.CompleteEvent(ctx, event.ID, "worker-1", now); err != nil {
			t.Fatal(err)
		}
	}
	if !foundSummary {
		t.Fatalf("summary event %q was not claimed", eventKey)
	}

	// Delete checks the version.
	if err := service.DeleteSummaryRule(ctx, updated.ID, 1, actor); !errors.Is(err, wecomnotify.ErrConflict) {
		t.Fatalf("stale delete err = %v", err)
	}
	if err := service.DeleteSummaryRule(ctx, updated.ID, updated.Version, actor); err != nil {
		t.Fatal(err)
	}
	if rules, err := service.ListSummaryRules(ctx); err != nil || len(rules) != 0 {
		t.Fatalf("after delete rules = %+v err=%v", rules, err)
	}
}
