package wecomnotify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func summaryTestZone() *time.Location {
	return time.FixedZone("Asia/Shanghai", 8*60*60)
}

func TestParsePushTimeAndSchedule(t *testing.T) {
	if minutes, ok := parsePushTime("03:05"); !ok || minutes != 185 {
		t.Fatalf("03:05 = %d, %v", minutes, ok)
	}
	for _, invalid := range []string{"3:05", "24:00", "03:60", "aa:bb", "0305"} {
		if _, ok := parsePushTime(invalid); ok {
			t.Fatalf("%q should be invalid", invalid)
		}
	}
	rule := SummaryRule{ID: 1, CutoverHour: 3, PushTime: "03:05"}
	beforePush := time.Date(2026, 12, 24, 3, 4, 59, 0, summaryTestZone())
	date, start, end, pushAt, ok := summarySchedule(rule, beforePush)
	if !ok {
		t.Fatal("schedule should be valid")
	}
	if date != "2026-12-23" ||
		start.Format("2006-01-02 15:04") != "2026-12-23 03:00" ||
		end.Format("2006-01-02 15:04") != "2026-12-24 03:00" ||
		pushAt.Format("2006-01-02 15:04") != "2026-12-24 03:05" {
		t.Fatalf("unexpected schedule: %s %s %s %s", date, start, end, pushAt)
	}
	beforeCutover := time.Date(2026, 12, 24, 2, 0, 0, 0, summaryTestZone())
	date, _, _, pushAt, ok = summarySchedule(rule, beforeCutover)
	if !ok || date != "2026-12-22" || pushAt.Format("2006-01-02 15:04") != "2026-12-23 03:05" {
		t.Fatalf("before cutover: %s %s", date, pushAt)
	}
	if _, _, _, _, ok := summarySchedule(SummaryRule{CutoverHour: 3, PushTime: "02:00"}, beforeCutover); ok {
		t.Fatal("push time before cutover should be rejected")
	}
}

func TestRenderSummaryText(t *testing.T) {
	zone := summaryTestZone()
	card := &SummaryCard{
		RuleName: "酒糟业务日简报", MaterialName: "酒糟", BusinessDate: "2026-12-23",
		WindowStart: time.Date(2026, 12, 23, 3, 0, 0, 0, zone),
		WindowEnd:   time.Date(2026, 12, 24, 3, 0, 0, 0, zone),
		TicketCount: 3, NetMilliTonne: 123456,
		OutboundCount: 2, OutboundNetMilliTonne: 100000,
		InboundCount: 1, InboundNetMilliTonne: 23456,
		Parties: []SummaryParty{
			{Name: "客户甲", Direction: "outbound", TicketCount: 2, NetMilliTonne: 100000},
			{Name: "供货乙", Direction: "inbound", TicketCount: 1, NetMilliTonne: 23456},
		},
	}
	text := RenderSummaryText(card)
	for _, want := range []string{
		"**酒糟业务日简报**", "业务日：2026-12-23", "统计区间：12-23 03:00 至 12-24 03:00",
		"有效单：3 张", "最终净重：**123.456 吨**", "出厂装货：2 张，100 吨", "入厂卸货：1 张，23.456 吨",
		"· 客户甲（出厂装货）：2 张，100 吨", "· 供货乙（入厂卸货）：1 张，23.456 吨",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("summary text missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, markdownHardBreak) {
		t.Fatal("summary text should use WeCom hard line breaks")
	}
	empty := RenderSummaryText(&SummaryCard{RuleName: "酒糟业务日简报", BusinessDate: "2026-12-23",
		WindowStart: card.WindowStart, WindowEnd: card.WindowEnd})
	if !strings.Contains(empty, "当日无有效过磅单") {
		t.Fatalf("empty summary text: %s", empty)
	}
}

type fakeSummaryStore struct {
	cfg       BotConfig
	rules     []SummaryRule
	events    map[string]bool
	stats     SummaryCard
	statsErr  error
	enqueued  []SummaryCard
	statCalls int
}

func (s *fakeSummaryStore) LoadConfig(context.Context) (BotConfig, error) { return s.cfg, nil }
func (s *fakeSummaryStore) ListSummaryRules(context.Context) ([]SummaryRule, error) {
	return s.rules, nil
}
func (s *fakeSummaryStore) HasSummaryEvent(_ context.Context, eventKey string) (bool, error) {
	return s.events[eventKey], nil
}
func (s *fakeSummaryStore) SummaryStats(_ context.Context, _ SummaryRule, _ time.Time, _ time.Time) (SummaryCard, error) {
	s.statCalls++
	if s.statsErr != nil {
		return SummaryCard{}, s.statsErr
	}
	return s.stats, nil
}
func (s *fakeSummaryStore) EnqueueSummaryEvent(_ context.Context, _ SummaryRule, card SummaryCard, _ time.Time) error {
	s.enqueued = append(s.enqueued, card)
	if s.events == nil {
		s.events = map[string]bool{}
	}
	s.events[SummaryEventKey(1, card.BusinessDate)] = true
	return nil
}

func TestSummarySchedulerRunOnce(t *testing.T) {
	zone := summaryTestZone()
	now := time.Date(2026, 12, 24, 3, 5, 0, 0, zone)
	rule := SummaryRule{ID: 1, Name: "酒糟业务日简报", MaterialName: "酒糟", CutoverHour: 3, PushTime: "03:05", Enabled: true}
	store := &fakeSummaryStore{
		cfg:   BotConfig{Enabled: true, ChatID: "chat-1"},
		rules: []SummaryRule{rule},
		stats: SummaryCard{TicketCount: 2, NetMilliTonne: 5000, OutboundCount: 2, OutboundNetMilliTonne: 5000},
	}
	scheduler := &SummaryScheduler{Store: store, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := scheduler.RunOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(store.enqueued) != 1 {
		t.Fatalf("enqueued = %d", len(store.enqueued))
	}
	card := store.enqueued[0]
	if card.RuleName != rule.Name || card.MaterialName != "酒糟" || card.BusinessDate != "2026-12-23" ||
		card.WindowStart.UTC().Format(time.RFC3339) != "2026-12-22T19:00:00Z" ||
		card.WindowEnd.UTC().Format(time.RFC3339) != "2026-12-23T19:00:00Z" {
		t.Fatalf("unexpected card: %+v", card)
	}
	// Second run on the same day is deduplicated and does not re-query stats.
	before := store.statCalls
	if err := scheduler.RunOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(store.enqueued) != 1 || store.statCalls != before {
		t.Fatalf("duplicate enqueue: %d calls=%d", len(store.enqueued), store.statCalls)
	}
	// Before push time nothing is enqueued.
	store.events = map[string]bool{}
	early := time.Date(2026, 12, 24, 3, 4, 0, 0, zone)
	if err := scheduler.RunOnce(context.Background(), early); err != nil {
		t.Fatal(err)
	}
	if len(store.enqueued) != 1 {
		t.Fatalf("early run should not enqueue: %d", len(store.enqueued))
	}
	// Beyond the catch-up window nothing is enqueued.
	late := time.Date(2026, 12, 24, 15, 6, 0, 0, zone)
	if err := scheduler.RunOnce(context.Background(), late); err != nil {
		t.Fatal(err)
	}
	if len(store.enqueued) != 1 {
		t.Fatalf("late run should not enqueue: %d", len(store.enqueued))
	}
	// Disabled bot skips without querying.
	store.cfg.Enabled = false
	store.events = map[string]bool{}
	now2 := time.Date(2026, 12, 25, 3, 5, 0, 0, zone)
	if err := scheduler.RunOnce(context.Background(), now2); err != nil {
		t.Fatal(err)
	}
	if len(store.enqueued) != 1 {
		t.Fatal("disabled bot should not enqueue")
	}
	// A failed rule does not block other rules.
	store.cfg.Enabled = true
	store.statsErr = errors.New("db down")
	now3 := time.Date(2026, 12, 26, 3, 5, 0, 0, zone)
	if err := scheduler.RunOnce(context.Background(), now3); err == nil {
		t.Fatal("expected rule error")
	}
}

func TestWorkerDeliversSummaryText(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 5, 0, 0, time.UTC)
	zone := summaryTestZone()
	card := SummaryCard{
		RuleName: "酒糟业务日简报", MaterialName: "酒糟", BusinessDate: "2026-12-23",
		WindowStart: time.Date(2026, 12, 23, 3, 0, 0, 0, zone),
		WindowEnd:   time.Date(2026, 12, 24, 3, 0, 0, 0, zone),
		TicketCount: 1, NetMilliTonne: 12000, OutboundCount: 1, OutboundNetMilliTonne: 12000,
	}
	fact, err := json.Marshal(Fact{Version: FactVersion, Summary: &card})
	if err != nil {
		t.Fatal(err)
	}
	event := Event{ID: 1, EventKey: "wecom-summary:1:2026-12-23", EventType: EventSummary, Fact: fact, NextAttemptAt: now.Add(-time.Minute)}
	store := newFakeWorkerStore(readyConfig(), event)
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)
	worker.cfg.Now = func() time.Time { return now }
	processed, err := worker.ProcessOnce(context.Background())
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if len(sender.texts) != 1 || !strings.Contains(sender.texts[0], "最终净重：**12 吨**") || !strings.Contains(sender.texts[0], "酒糟业务日简报") {
		t.Fatalf("unexpected texts: %v", sender.texts)
	}
	if len(store.completed) != 1 {
		t.Fatalf("completed = %v", store.completed)
	}
}
