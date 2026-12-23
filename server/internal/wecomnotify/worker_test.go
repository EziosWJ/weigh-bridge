package wecomnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
)

type fakeWorkerStore struct {
	mu        sync.Mutex
	cfg       BotConfig
	events    map[int64]*Event
	media     map[int64][]Media
	sentStats SentStats
	released  []releaseCall
	failed    []string
	completed []int64
	uploads   []string
	sentMarks []int64
}

type releaseCall struct {
	eventID   int64
	next      time.Time
	message   string
	increment bool
}

func newFakeWorkerStore(cfg BotConfig, events ...Event) *fakeWorkerStore {
	store := &fakeWorkerStore{cfg: cfg, events: map[int64]*Event{}, media: map[int64][]Media{}}
	for i := range events {
		event := events[i]
		event.Status = "pending"
		store.events[event.ID] = &event
	}
	return store
}

func (s *fakeWorkerStore) LoadConfig(context.Context) (BotConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, nil
}

func (s *fakeWorkerStore) ClaimEvents(_ context.Context, workerID string, now time.Time, _ time.Duration, limit int) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var claimed []Event
	for id := int64(1); id <= int64(len(s.events)+100); id++ {
		event, ok := s.events[id]
		if !ok || event.Status != "pending" || event.NextAttemptAt.After(now) {
			continue
		}
		event.Status = "sending"
		event.LockedBy = workerID
		claimed = append(claimed, *event)
		if len(claimed) >= limit {
			break
		}
	}
	return claimed, nil
}

func (s *fakeWorkerStore) LoadMedia(_ context.Context, eventID int64) ([]Media, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.media[eventID]
	out := make([]Media, len(src))
	copy(out, src)
	return out, nil
}

func (s *fakeWorkerStore) SaveMediaUpload(_ context.Context, mediaID int64, fileName, contentType string, sizeBytes int64, width, height int, sha256, uploadedMediaID, botID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for eventID := range s.media {
		for i := range s.media[eventID] {
			item := &s.media[eventID][i]
			if item.ID != mediaID {
				continue
			}
			item.FileName = fileName
			item.ContentType = contentType
			item.SizeBytes = sizeBytes
			item.Width = width
			item.Height = height
			item.SHA256 = sha256
			item.MediaID = uploadedMediaID
			item.BotID = botID
			item.MediaUploadedAt = &at
			item.LastError = ""
			s.uploads = append(s.uploads, fileName)
			return nil
		}
	}
	return errors.New("media not found")
}

func (s *fakeWorkerStore) SaveMediaSent(_ context.Context, mediaID int64, chatID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for eventID := range s.media {
		for i := range s.media[eventID] {
			item := &s.media[eventID][i]
			if item.ID == mediaID {
				item.ChatID = chatID
				item.SentAt = &at
				item.LastError = ""
				s.sentMarks = append(s.sentMarks, mediaID)
				return nil
			}
		}
	}
	return errors.New("media not found")
}

func (s *fakeWorkerStore) SaveMediaError(_ context.Context, mediaID int64, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for eventID := range s.media {
		for i := range s.media[eventID] {
			if s.media[eventID][i].ID == mediaID {
				s.media[eventID][i].LastError = message
			}
		}
	}
	return nil
}

func (s *fakeWorkerStore) CompleteEvent(_ context.Context, eventID int64, workerID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event, ok := s.events[eventID]; ok && event.LockedBy == workerID {
		event.Status = "sent"
		event.SentAt = &at
		s.completed = append(s.completed, eventID)
	}
	return nil
}

func (s *fakeWorkerStore) ReleaseEvent(_ context.Context, eventID int64, workerID string, next time.Time, message string, incrementAttempts bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	event, ok := s.events[eventID]
	if !ok || event.LockedBy != workerID {
		return nil
	}
	event.Status = "pending"
	event.LockedBy = ""
	event.NextAttemptAt = next
	event.LastError = message
	if incrementAttempts {
		event.Attempts++
	}
	s.released = append(s.released, releaseCall{eventID, next, message, incrementAttempts})
	return nil
}

func (s *fakeWorkerStore) FailEvent(_ context.Context, eventID int64, workerID string, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event, ok := s.events[eventID]; ok && event.LockedBy == workerID {
		event.Status = "failed"
		event.LockedBy = ""
		event.LastError = message
		s.failed = append(s.failed, message)
	}
	return nil
}

func (s *fakeWorkerStore) SentStats(context.Context, string, time.Time) (SentStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sentStats, nil
}

type uploadCall struct {
	fileName string
	size     int
}

type fakeSender struct {
	mu        sync.Mutex
	connected bool
	uploads   []uploadCall
	sends     []string
	texts     []string
	nextID    int
	uploadErr error
	sendErr   error
}

func (s *fakeSender) Connected() bool { return s.connected }

func (s *fakeSender) UploadImage(_ context.Context, filename string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploadErr != nil {
		return "", s.uploadErr
	}
	s.uploads = append(s.uploads, uploadCall{filename, len(data)})
	s.nextID++
	return fmt.Sprintf("media-%d", s.nextID), nil
}

func (s *fakeSender) SendImage(_ context.Context, chatID, mediaID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sendErr != nil {
		return s.sendErr
	}
	s.sends = append(s.sends, chatID+":"+mediaID)
	return nil
}

func (s *fakeSender) SendText(_ context.Context, _ string, content string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, content)
	return nil
}

type fakeRuntime struct {
	botID  string
	sender Sender
}

func (r fakeRuntime) CurrentSender() (string, Sender) {
	if r.sender == nil {
		return "", nil
	}
	return r.botID, r.sender
}

type fakeImages struct {
	data map[string][]byte
	err  error
}

func (f fakeImages) Read(_ context.Context, _ string, imageID string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	data, ok := f.data[imageID]
	if !ok {
		return nil, errors.New("missing image")
	}
	return data, nil
}

func readyConfig() BotConfig {
	return BotConfig{ID: 1, Enabled: true, BotID: "bot-1", ChatID: "chat-1", SecretCiphertext: "cipher", Version: 1}
}

func eventWithMedia(id int64, eventType string, kind string, position int, extra map[string]any) (Event, []Media) {
	card := &WeighCard{
		StageCode: "first", Stage: "首磅", Business: "入厂卸货", Plate: "晋A12345",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
		DocLabel: "任务单号", DocNo: "RW-001", WeightLabel: "毛重", Reading: "12.5",
		Gross: "12.5", Tare: "—", Net: "—", CapturedAt: "2026-12-20 08:00:00",
		SourceLabel: "系统采集数据",
	}
	if eventType == EventSecondWeigh {
		card.StageCode, card.Stage = "second", "回磅"
		card.WeightLabel, card.Reading = "净重", "18.5"
		card.Gross, card.Tare, card.Net = "31", "12.5", "18.5"
		card.StageWeightLabel, card.StageWeight = "皮重", "12.5"
	}
	fact := Fact{
		Version:   FactVersion,
		WeighCard: card,
		Ticket:    &PrintSheet{Template: "weighing-compact-v3", Title: "酒厂过磅单"},
		Notice:    &PrintSheet{Template: "weighing-notice", Title: "通知"},
	}
	raw, _ := json.Marshal(fact)
	event := Event{ID: id, EventKey: fmt.Sprintf("event-%d", id), EventType: eventType, GroupKey: "task:1", Fact: raw, NextAttemptAt: time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)}
	_ = kind
	_ = position
	_ = extra
	return event, nil
}

func testWorker(t *testing.T, store *fakeWorkerStore, sender *fakeSender, images ImageResolver, render func() ([]byte, error)) *Worker {
	t.Helper()
	if images == nil {
		images = fakeImages{}
	}
	worker, err := NewWorker(store, fakeRuntime{botID: "bot-1", sender: sender}, images, WorkerConfig{
		WorkerID: "worker-1", PollInterval: time.Millisecond, Now: func() time.Time { return time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	worker.render = func(context.Context, *agentprinter.Sheet) ([]byte, error) {
		if render != nil {
			return render()
		}
		return testPNG(t, 32, 20, color.White), nil
	}
	worker.renderWeighCard = func(context.Context, *agentprinter.WeightCard) ([]byte, error) {
		if render != nil {
			return render()
		}
		return testPNG(t, 32, 20, color.White), nil
	}
	return worker
}

func TestWorkerDeliversOrderedMediaAndCompletesEvent(t *testing.T) {
	event, _ := eventWithMedia(1, EventSecondWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	photoFront := testPNG(t, 80, 60, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	photoRear := testPNG(t, 40, 30, color.Black)
	store.media[1] = []Media{
		{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard},
		{ID: 12, EventID: 1, Position: 1, Kind: MediaPhoto, ImageID: "front.png", Source: "server", View: "front"},
		{ID: 13, EventID: 1, Position: 2, Kind: MediaPhoto, ImageID: "rear.png", Source: "agent", View: "rear"},
		{ID: 14, EventID: 1, Position: 3, Kind: MediaTicket},
	}
	sender := &fakeSender{connected: true}
	images := fakeImages{data: map[string][]byte{"front.png": photoFront, "rear.png": photoRear}}
	worker := testWorker(t, store, sender, images, nil)

	processed, err := worker.ProcessOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 {
		t.Fatalf("processed = %d", processed)
	}
	if len(sender.uploads) != 4 {
		t.Fatalf("uploads = %+v", sender.uploads)
	}
	if len(sender.sends) != 4 {
		t.Fatalf("sends = %v", sender.sends)
	}
	for i, want := range []string{"chat-1:media-1", "chat-1:media-2", "chat-1:media-3", "chat-1:media-4"} {
		if sender.sends[i] != want {
			t.Fatalf("send[%d] = %q, want %q", i, sender.sends[i], want)
		}
	}
	media := store.media[1]
	for i, item := range media {
		if item.SentAt == nil || item.ChatID != "chat-1" || item.BotID != "bot-1" {
			t.Fatalf("media[%d] not sent: %+v", i, item)
		}
	}
	if media[1].ContentType != "image/png" || media[1].SHA256 == "" || media[1].Width != 80 || media[1].Height != 60 {
		t.Fatalf("front photo metadata = %+v", media[1])
	}
	if media[0].FileName != "wecom-1-0-weight_card.png" || media[3].FileName != "wecom-1-3-ticket.png" {
		t.Fatalf("file names = %q %q", media[0].FileName, media[3].FileName)
	}
	if len(store.completed) != 1 || store.completed[0] != 1 {
		t.Fatalf("completed = %v", store.completed)
	}
	if store.events[1].Status != "sent" || store.events[1].SentAt == nil {
		t.Fatalf("event = %+v", store.events[1])
	}
}

func TestWorkerDoesNotResendAlreadySentMediaAndReusesUpload(t *testing.T) {
	event, _ := eventWithMedia(1, EventSecondWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	sentAt := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	uploadedAt := time.Date(2026, 12, 20, 7, 30, 0, 0, time.UTC)
	store.media[1] = []Media{
		{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard, MediaID: "old-media", BotID: "bot-1", MediaUploadedAt: &uploadedAt, SentAt: &sentAt, ChatID: "chat-1"},
		{ID: 12, EventID: 1, Position: 1, Kind: MediaTicket, MediaID: "ticket-media", BotID: "bot-1", MediaUploadedAt: &uploadedAt},
	}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)

	processed, err := worker.ProcessOnce(context.Background())
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if len(sender.uploads) != 0 {
		t.Fatalf("reusable media must not be re-uploaded: %+v", sender.uploads)
	}
	if len(sender.sends) != 1 || sender.sends[0] != "chat-1:ticket-media" {
		t.Fatalf("sends = %v", sender.sends)
	}
	if len(store.sentMarks) != 1 || store.sentMarks[0] != 12 {
		t.Fatalf("sent marks = %v", store.sentMarks)
	}
	if store.events[1].Status != "sent" {
		t.Fatalf("event status = %q", store.events[1].Status)
	}
}

func TestWorkerReuploadsWhenBotChanged(t *testing.T) {
	event, _ := eventWithMedia(1, EventTicketIssue, MediaTicket, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	uploadedAt := time.Now().UTC()
	store.media[1] = []Media{{ID: 11, EventID: 1, Position: 0, Kind: MediaTicket, MediaID: "old-media", BotID: "bot-old", MediaUploadedAt: &uploadedAt}}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)

	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.uploads) != 1 {
		t.Fatalf("media from an old bot must be re-uploaded: %+v", sender.uploads)
	}
	if store.media[1][0].BotID != "bot-1" || store.media[1][0].MediaID != "media-1" {
		t.Fatalf("media = %+v", store.media[1][0])
	}
	if len(sender.sends) != 1 || sender.sends[0] != "chat-1:media-1" {
		t.Fatalf("sends = %v", sender.sends)
	}
}

func TestWorkerRetriesTemporarySendFailureWithoutResendingFirstMedia(t *testing.T) {
	event, _ := eventWithMedia(1, EventFirstWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	store.media[1] = []Media{
		{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard},
		{ID: 12, EventID: 1, Position: 1, Kind: MediaPhoto, ImageID: "front.png", Source: "server"},
	}
	sender := &fakeSender{connected: true}
	images := fakeImages{data: map[string][]byte{"front.png": testPNG(t, 30, 30, color.White)}}
	worker := testWorker(t, store, sender, images, nil)
	worker.cfg.RetryBase = time.Second
	worker.cfg.RetryMax = time.Minute

	// Fail on the second SendImage call by wrapping the sender.
	failing := &failOnNthSend{fakeSender: sender, failAt: 2}
	worker.bots = fakeRuntime{botID: "bot-1", sender: failing}
	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.released) != 1 || !store.released[0].increment {
		t.Fatalf("released = %+v", store.released)
	}
	if store.media[1][0].SentAt == nil || store.media[1][1].SentAt != nil {
		t.Fatalf("partial progress wrong: %+v", store.media[1])
	}
	if store.events[1].Attempts != 1 || store.events[1].Status != "pending" {
		t.Fatalf("event after failure = %+v", store.events[1])
	}
	// Retry after next attempt is due: only the second media is sent.
	store.events[1].NextAttemptAt = time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	worker.cfg.Now = func() time.Time { return time.Date(2026, 12, 20, 8, 5, 0, 0, time.UTC) }
	beforeSends := len(sender.sends)
	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sender.sends)-beforeSends != 1 {
		t.Fatalf("retry sent %d messages, want 1: %v", len(sender.sends)-beforeSends, sender.sends)
	}
	if store.media[1][1].SentAt == nil {
		t.Fatal("second media should be sent on retry")
	}
	if len(store.completed) != 1 {
		t.Fatalf("completed = %v", store.completed)
	}
}

type failOnNthSend struct {
	*fakeSender
	calls  int
	failAt int
}

func (s *failOnNthSend) SendImage(ctx context.Context, chatID, mediaID string) error {
	s.calls++
	if s.calls == s.failAt {
		return errors.New("temporary network error")
	}
	return s.fakeSender.SendImage(ctx, chatID, mediaID)
}

func TestWorkerRateLimitsWithoutIncrementingAttempts(t *testing.T) {
	event, _ := eventWithMedia(1, EventFirstWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	store.media[1] = []Media{{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard}}
	store.sentStats = SentStats{MinuteCount: 25}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)

	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.released) != 1 || store.released[0].increment {
		t.Fatalf("rate limit release = %+v", store.released)
	}
	if len(sender.uploads) != 0 || len(sender.sends) != 0 {
		t.Fatalf("rate limited event must not upload or send")
	}
	if !store.released[0].next.After(worker.cfg.Now()) {
		t.Fatalf("next attempt = %s", store.released[0].next)
	}
}

func TestWorkerFailsInvalidMediaSequence(t *testing.T) {
	event, _ := eventWithMedia(1, EventFirstWeigh, MediaPhoto, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	store.media[1] = []Media{{ID: 11, EventID: 1, Position: 0, Kind: MediaTicket}}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)

	if _, err := worker.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.failed) != 1 || store.events[1].Status != "failed" {
		t.Fatalf("failed = %v event=%+v", store.failed, store.events[1])
	}
	if len(sender.uploads) != 0 {
		t.Fatal("invalid sequence must not upload")
	}
}

func TestWorkerSkipsWhenDisabledOrDisconnected(t *testing.T) {
	event, _ := eventWithMedia(1, EventFirstWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(readyConfig(), event)
	store.cfg.Enabled = false
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)
	if processed, err := worker.ProcessOnce(context.Background()); err != nil || processed != 0 {
		t.Fatalf("disabled processed=%d err=%v", processed, err)
	}
	store.cfg.Enabled = true
	sender.connected = false
	if processed, err := worker.ProcessOnce(context.Background()); err != nil || processed != 0 {
		t.Fatalf("disconnected processed=%d err=%v", processed, err)
	}
	if store.events[1].Status != "pending" {
		t.Fatalf("event status = %q", store.events[1].Status)
	}
}

func TestWorkerStillDeliversLegacyWeightCardFact(t *testing.T) {
	fact := Fact{
		Version: 1,
		WeightCard: &PrintSheet{Template: "weighing-chat-card", Title: "过磅重量读数",
			Rows: [][]PrintField{{{Label: "本次读数（吨）", Value: "12.5"}}}},
	}
	raw, _ := json.Marshal(fact)
	event := Event{ID: 1, EventKey: "legacy-1", EventType: EventFirstWeigh, GroupKey: "task:1", Fact: raw,
		NextAttemptAt: time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)}
	store := newFakeWorkerStore(readyConfig(), event)
	store.media[1] = []Media{{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard}}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)
	worker.renderWeighCard = func(context.Context, *agentprinter.WeightCard) ([]byte, error) {
		t.Fatal("legacy v1 fact must not call structured weight card renderer")
		return nil, nil
	}
	if processed, err := worker.ProcessOnce(context.Background()); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if len(sender.uploads) != 1 || len(store.completed) != 1 {
		t.Fatalf("legacy event not delivered: uploads=%v completed=%v", sender.uploads, store.completed)
	}
}

func TestWeightTextTemplateIsConcise(t *testing.T) {
	first := formatWeightText(&WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A12345", Business: "入厂卸货",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
		SourceLabel: "系统采集数据", WeightLabel: "毛重", Reading: "30.125",
		Gross: "30.125", Tare: "—", Net: "—", DocNo: "RW-001", CapturedAt: "2026-12-21 08:00:00",
	}, TextTemplateDetailed)
	wantFirst := "【首磅完成】晋A12345  \n业务方向：入厂卸货  \n供货方：供货方甲  \n物料：高粱  \n毛重：30.125 吨"
	if first != wantFirst {
		t.Fatalf("first text = %q, want %q", first, wantFirst)
	}
	outboundFirst := formatWeightText(&WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A88888", Business: "出厂装货",
		Material: "高粱 / 散装", MaterialName: "高粱", PartyLabel: "收货方", PartyName: "收货方甲",
		WeightLabel: "皮重", Reading: "12.5", Tare: "12.5",
	}, TextTemplateDetailed)
	wantOutbound := "【首磅完成】晋A88888  \n业务方向：出厂装货  \n收货方：收货方甲  \n物料：高粱  \n皮重：12.5 吨"
	if outboundFirst != wantOutbound {
		t.Fatalf("outbound first text = %q, want %q", outboundFirst, wantOutbound)
	}
	second := formatWeightText(&WeighCard{
		StageCode: "second", Stage: "回磅", Plate: "晋A12345", Business: "出厂装货",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "收货方", PartyName: "收货方甲",
		SourceLabel: "人工回录", WeightLabel: "净重", Reading: "18.5", Gross: "31", Tare: "12.5", Net: "18.5",
	}, TextTemplateDetailed)
	wantSecond := "【回磅完成·人工回录】晋A12345  \n业务方向：出厂装货  \n收货方：收货方甲  \n物料：高粱  \n毛重：31 吨  \n皮重：12.5 吨  \n净重：18.5 吨"
	if second != wantSecond {
		t.Fatalf("second text = %q, want %q", second, wantSecond)
	}
	deducted := formatWeightText(&WeighCard{
		StageCode: "second", Stage: "回磅", Plate: "晋A12345", Business: "出厂装货",
		MaterialName: "高粱", PartyLabel: "收货方", PartyName: "收货方甲",
		WeightLabel: "净重", Reading: "17", Gross: "31", Tare: "12.5",
		AdjustmentLabel: "扣减", Adjustment: "1.5", AdjustmentDetail: "水分 1 吨、杂质 0.5 吨", Net: "17",
	}, TextTemplateDetailed)
	wantDeducted := "【回磅完成】晋A12345  \n业务方向：出厂装货  \n收货方：收货方甲  \n物料：高粱  \n毛重：31 吨  \n皮重：12.5 吨  \n扣减：1.5 吨  \n净重：17 吨"
	if deducted != wantDeducted {
		t.Fatalf("deducted text = %q, want %q", deducted, wantDeducted)
	}
	if strings.Contains(deducted, "水分") {
		t.Fatalf("concise text should not expand deduction details: %q", deducted)
	}
}

func TestWeightTextSimpleTemplateIsOneBoldSentence(t *testing.T) {
	first := formatWeightText(&WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A12345", WeightLabel: "毛重", Reading: "30.125",
	}, TextTemplateSimple)
	if want := "**晋A12345** 首磅完成，**毛重 30.125 吨**。"; first != want {
		t.Fatalf("simple first = %q, want %q", first, want)
	}
	second := formatWeightText(&WeighCard{
		StageCode: "second", Stage: "回磅", Plate: "晋A12345", Business: "入厂卸货",
		WeightLabel: "净重", Reading: "17", Gross: "31", Tare: "12.5",
		StageWeightLabel: "皮重", StageWeight: "12.5", Net: "17",
	}, TextTemplateSimple)
	if want := "**晋A12345** 回磅完成，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; second != want {
		t.Fatalf("simple second = %q, want %q", second, want)
	}
	legacy := formatWeightText(&WeighCard{
		StageCode: "second", Stage: "回磅", Plate: "晋A67890", Business: "入厂卸货",
		WeightLabel: "净重", Reading: "18.5", Gross: "31", Tare: "12.5", Net: "18.5",
	}, TextTemplateSimple)
	if want := "**晋A67890** 回磅完成，**回磅重量（皮重） 12.5 吨**，**净重 18.5 吨**。"; legacy != want {
		t.Fatalf("simple legacy second = %q, want %q", legacy, want)
	}
	if strings.Contains(second, "\n") || strings.Contains(second, "扣减") {
		t.Fatalf("simple return should stay one sentence: %q", second)
	}
}

func TestWeightTextAdditionalConciseTemplates(t *testing.T) {
	first := &WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A12345", Business: "入厂卸货",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
		WeightLabel: "毛重", Reading: "30.125",
	}
	if got, want := formatWeightText(first, TextTemplateSimpleMaterial), "**晋A12345** 首磅完成，物料 高粱，**毛重 30.125 吨**。"; got != want {
		t.Fatalf("simple-material first = %q, want %q", got, want)
	}
	if got, want := formatWeightText(first, TextTemplateSimpleMaterialParty), "**晋A12345** 首磅完成，物料 高粱，供货方 供货方甲，**毛重 30.125 吨**。"; got != want {
		t.Fatalf("simple-material-party first = %q, want %q", got, want)
	}
	outbound := &WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A88888", Business: "出厂装货",
		Material: "高粱 / 散装", MaterialName: "高粱", PartyLabel: "收货方", PartyName: "收货方甲",
		WeightLabel: "皮重", Reading: "12.5",
	}
	if got, want := formatWeightText(outbound, TextTemplateSimpleMaterialParty), "**晋A88888** 首磅完成，物料 高粱，收货方 收货方甲，**皮重 12.5 吨**。"; got != want {
		t.Fatalf("outbound simple-material-party first = %q, want %q", got, want)
	}
	second := &WeighCard{
		StageCode: "second", Stage: "回磅", Plate: "晋A12345", Business: "入厂卸货",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
		WeightLabel: "净重", Reading: "17", Gross: "31", Tare: "12.5",
		StageWeightLabel: "皮重", StageWeight: "12.5", Net: "17",
	}
	if got, want := formatWeightText(second, TextTemplateSimpleMaterial), "**晋A12345** 回磅完成，物料 高粱，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; got != want {
		t.Fatalf("simple-material second = %q, want %q", got, want)
	}
	if got, want := formatWeightText(second, TextTemplateSimpleMaterialParty), "**晋A12345** 回磅完成，物料 高粱，供货方 供货方甲，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。"; got != want {
		t.Fatalf("simple-material-party second = %q, want %q", got, want)
	}
	// Old events without MaterialName fall back to the base name before " / ",
	// and missing optional fields are skipped instead of leaving empty clauses.
	fallback := &WeighCard{
		StageCode: "first", Stage: "首磅", Plate: "晋A67890",
		Material: "高粱 / 散装", WeightLabel: "毛重", Reading: "30",
	}
	if got, want := formatWeightText(fallback, TextTemplateSimpleMaterialParty), "**晋A67890** 首磅完成，物料 高粱，**毛重 30 吨**。"; got != want {
		t.Fatalf("fallback simple-material-party first = %q, want %q", got, want)
	}
}

func TestToAgentWeightCardCopiesDeductionFields(t *testing.T) {
	converted := toAgentWeightCard(&WeighCard{
		StageCode: "second", Stage: "回磅", WeightLabel: "净重", Reading: "17",
		Gross: "31", Tare: "12.5", AdjustmentLabel: "扣减", Adjustment: "1.5",
		AdjustmentDetail: "水分 1 吨、杂质 0.5 吨", Net: "17",
	})
	if converted == nil || converted.AdjustmentLabel != "扣减" || converted.Adjustment != "1.5" ||
		converted.AdjustmentDetail != "水分 1 吨、杂质 0.5 吨" || converted.Net != "17" {
		t.Fatalf("converted weight card = %+v", converted)
	}
}

func TestWorkerTextFormatSendsCustomTemplateAndFallsBackOnInvalidStoredTemplate(t *testing.T) {
	cfg := readyConfig()
	cfg.WeightNotifyFormat = WeightFormatText
	cfg.TextTemplate = TextTemplateCustom
	cfg.TextCustomTemplate = "【{{stage}}】{{plate}}\n净重：{{net}}\n{{stageWeightLabel}}：{{stageWeight}}"
	event, _ := eventWithMedia(1, EventSecondWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(cfg, event)
	store.media[1] = []Media{
		{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard},
		{ID: 12, EventID: 1, Position: 1, Kind: MediaTicket},
	}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, nil, nil)
	if processed, err := worker.ProcessOnce(context.Background()); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if len(sender.texts) != 1 || sender.texts[0] != "【回磅】晋A12345  \n净重：18.5 吨  \n皮重：12.5 吨" {
		t.Fatalf("custom texts = %#v", sender.texts)
	}
	if len(sender.sends) != 1 {
		t.Fatalf("ticket send count = %d", len(sender.sends))
	}

	brokenCfg := readyConfig()
	brokenCfg.WeightNotifyFormat = WeightFormatText
	brokenCfg.TextTemplate = TextTemplateCustom
	brokenCfg.TextCustomTemplate = "{{removedPlaceholder}}"
	brokenEvent, _ := eventWithMedia(2, EventSecondWeigh, MediaWeightCard, 0, nil)
	brokenStore := newFakeWorkerStore(brokenCfg, brokenEvent)
	brokenStore.media[2] = []Media{
		{ID: 21, EventID: 2, Position: 0, Kind: MediaWeightCard},
		{ID: 22, EventID: 2, Position: 1, Kind: MediaTicket},
	}
	brokenSender := &fakeSender{connected: true}
	brokenWorker := testWorker(t, brokenStore, brokenSender, nil, nil)
	if processed, err := brokenWorker.ProcessOnce(context.Background()); err != nil || processed != 1 {
		t.Fatalf("broken processed=%d err=%v", processed, err)
	}
	if len(brokenSender.texts) != 1 || !strings.Contains(brokenSender.texts[0], "【回磅完成】晋A12345") ||
		!strings.Contains(brokenSender.texts[0], "净重：18.5 吨") {
		t.Fatalf("fallback texts = %#v", brokenSender.texts)
	}
}

func TestWorkerTextFormatSendsTextThenPhotosAndTicket(t *testing.T) {
	cfg := readyConfig()
	cfg.WeightNotifyFormat = WeightFormatText
	event, _ := eventWithMedia(1, EventSecondWeigh, MediaWeightCard, 0, nil)
	store := newFakeWorkerStore(cfg, event)
	photo := testPNG(t, 40, 30, color.White)
	store.media[1] = []Media{
		{ID: 11, EventID: 1, Position: 0, Kind: MediaWeightCard},
		{ID: 12, EventID: 1, Position: 1, Kind: MediaPhoto, ImageID: "front.png", Source: "server"},
		{ID: 13, EventID: 1, Position: 2, Kind: MediaTicket},
	}
	sender := &fakeSender{connected: true}
	worker := testWorker(t, store, sender, fakeImages{data: map[string][]byte{"front.png": photo}}, nil)
	worker.renderWeighCard = func(context.Context, *agentprinter.WeightCard) ([]byte, error) {
		t.Fatal("text format must not render the weight card image")
		return nil, nil
	}
	processed, err := worker.ProcessOnce(context.Background())
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if len(sender.texts) != 1 || !strings.Contains(sender.texts[0], "【回磅完成】晋A12345") ||
		!strings.Contains(sender.texts[0], "净重：18.5 吨") || strings.Contains(sender.texts[0], "本次读数") {
		t.Fatalf("texts = %#v", sender.texts)
	}
	if strings.Contains(sender.texts[0], "单号") || strings.Contains(sender.texts[0], "采集时间") || strings.Contains(sender.texts[0], "一级") {
		t.Fatalf("text template should stay concise: %q", sender.texts[0])
	}
	// Remaining image media (photo + final ticket) are still uploaded and sent.
	if len(sender.uploads) != 2 || len(sender.sends) != 2 {
		t.Fatalf("uploads=%+v sends=%v", sender.uploads, sender.sends)
	}
	media := store.media[1]
	if media[0].SentAt == nil || media[0].MediaID != "" || media[1].SentAt == nil || media[2].SentAt == nil {
		t.Fatalf("media = %+v", media)
	}
	if media[2].Kind != MediaTicket || media[2].ContentType != "image/png" {
		t.Fatalf("final ticket media = %+v", media[2])
	}
	if store.events[1].Status != "sent" {
		t.Fatalf("event status = %q", store.events[1].Status)
	}
}
