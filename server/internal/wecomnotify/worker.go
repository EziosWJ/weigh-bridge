package wecomnotify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
)

// WorkerStore is the queue persistence required by the delivery worker.
type WorkerStore interface {
	LoadConfig(ctx context.Context) (BotConfig, error)
	ClaimEvents(ctx context.Context, workerID string, now time.Time, lease time.Duration, limit int) ([]Event, error)
	LoadMedia(ctx context.Context, eventID int64) ([]Media, error)
	SaveMediaUpload(ctx context.Context, mediaID int64, fileName, contentType string, sizeBytes int64, width, height int, sha256, uploadedMediaID, botID string, at time.Time) error
	SaveMediaSent(ctx context.Context, mediaID int64, chatID string, at time.Time) error
	SaveMediaError(ctx context.Context, mediaID int64, message string) error
	CompleteEvent(ctx context.Context, eventID int64, workerID string, at time.Time) error
	ReleaseEvent(ctx context.Context, eventID int64, workerID string, next time.Time, message string, incrementAttempts bool) error
	FailEvent(ctx context.Context, eventID int64, workerID string, message string) error
	SentStats(ctx context.Context, chatID string, now time.Time) (SentStats, error)
}

// BotRuntime supplies the currently connected bot and client.
type BotRuntime interface {
	CurrentSender() (string, Sender)
}

const (
	defaultBatchSize = 20
	mediaUploadTTL   = 48 * time.Hour
)

// WorkerConfig controls polling, leases, retries and rate limits.
type WorkerConfig struct {
	WorkerID     string
	PollInterval time.Duration
	Lease        time.Duration
	BatchSize    int
	MaxPerMinute int
	MaxPerHour   int
	RetryBase    time.Duration
	RetryMax     time.Duration
	Now          func() time.Time
	Logger       *slog.Logger
}

func (c *WorkerConfig) applyDefaults() {
	if strings.TrimSpace(c.WorkerID) == "" {
		c.WorkerID = defaultWorkerID()
	}
	if c.PollInterval <= 0 {
		c.PollInterval = 2 * time.Second
	}
	if c.Lease <= 0 {
		c.Lease = 2 * time.Minute
	}
	if c.BatchSize <= 0 {
		c.BatchSize = defaultBatchSize
	}
	if c.MaxPerMinute <= 0 {
		c.MaxPerMinute = 25
	}
	if c.MaxPerHour <= 0 {
		c.MaxPerHour = 900
	}
	if c.RetryBase <= 0 {
		c.RetryBase = 2 * time.Second
	}
	if c.RetryMax <= 0 {
		c.RetryMax = 5 * time.Minute
	}
	if c.RetryMax < c.RetryBase {
		c.RetryMax = c.RetryBase
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

func defaultWorkerID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("wecom-notify-%d", os.Getpid())
	}
	return fmt.Sprintf("wecom-notify-%d-%s", os.Getpid(), hex.EncodeToString(b[:]))
}

// Worker renders stored facts, uploads media and sends them to the configured
// WeCom group chat.
type Worker struct {
	store           WorkerStore
	bots            BotRuntime
	images          ImageResolver
	render          func(context.Context, *agentprinter.Sheet) ([]byte, error)
	renderWeighCard func(context.Context, *agentprinter.WeightCard) ([]byte, error)
	cfg             WorkerConfig

	sentMu    sync.Mutex
	sentGuard map[int64]bool
}

func NewWorker(store WorkerStore, bots BotRuntime, images ImageResolver, cfg WorkerConfig) (*Worker, error) {
	if store == nil || bots == nil || images == nil {
		return nil, errors.New("通知投递 worker 参数不完整")
	}
	cfg.applyDefaults()
	return &Worker{
		store: store, bots: bots, images: images,
		render: agentprinter.RenderPNG, renderWeighCard: agentprinter.RenderWeightCardPNG,
		cfg: cfg, sentGuard: make(map[int64]bool),
	}, nil
}

// Run polls until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		for {
			if ctx.Err() != nil {
				return
			}
			processed, err := w.ProcessOnce(ctx)
			if err != nil {
				if ctx.Err() == nil {
					w.cfg.Logger.Error("通知投递轮询失败", "err", err)
				}
				break
			}
			if processed == 0 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessOnce claims and processes one batch. It returns the number of claimed events.
func (w *Worker) ProcessOnce(ctx context.Context) (int, error) {
	cfg, err := w.store.LoadConfig(ctx)
	if err != nil {
		return 0, err
	}
	if !cfg.Enabled || strings.TrimSpace(cfg.ChatID) == "" {
		return 0, nil
	}
	botID, sender := w.bots.CurrentSender()
	if sender == nil || botID == "" || botID != cfg.BotID || !sender.Connected() {
		return 0, nil
	}
	textFormat := normalizeWeightFormat(cfg.WeightNotifyFormat) == WeightFormatText
	var plan weightTextPlan
	if textFormat {
		compiled, planErr := compileWeightTextPlan(cfg.TextTemplate, cfg.TextCustomTemplate)
		if planErr != nil {
			w.cfg.Logger.Warn("企业微信文字模板无效，回退详细版", "err", planErr)
			plan = weightTextPlan{preset: TextTemplateDetailed}
		} else {
			plan = compiled
		}
	}
	now := w.cfg.Now().UTC()
	events, err := w.store.ClaimEvents(ctx, w.cfg.WorkerID, now, w.cfg.Lease, w.cfg.BatchSize)
	if err != nil {
		return 0, err
	}
	for _, event := range events {
		if ctx.Err() != nil {
			break
		}
		w.processEvent(ctx, cfg, plan, textFormat, botID, sender, event)
	}
	return len(events), nil
}

func (w *Worker) processEvent(ctx context.Context, cfg BotConfig, plan weightTextPlan, textFormat bool, botID string, sender Sender, event Event) {
	if event.EventType == EventSummary {
		w.processSummaryEvent(ctx, cfg, sender, event)
		return
	}
	media, err := w.store.LoadMedia(ctx, event.ID)
	if err != nil {
		w.releaseTemporary(ctx, event, fmt.Errorf("读取媒体失败: %w", err))
		return
	}
	if !validMediaSequence(event.EventType, media) {
		w.failEvent(ctx, event, 0, "媒体序列与事件类型不匹配")
		return
	}

	var fact Fact
	factParsed := false
	for index := range media {
		item := &media[index]
		if item.SentAt != nil {
			continue
		}
		if next, limited, err := w.rateLimitWait(ctx, cfg.ChatID, event); err != nil {
			w.releaseTemporary(ctx, event, err)
			return
		} else if limited {
			w.releaseRateLimited(ctx, event, next)
			return
		}

		// First/second weigh notifications use text in text mode. A structured
		// WeighCard is required; legacy image-only facts still deliver normally.
		if item.Kind == MediaWeightCard && textFormat {
			if err := parseFact(event, &fact, &factParsed); err != nil {
				w.failEvent(ctx, event, item.ID, "媒体生成失败: "+err.Error())
				return
			}
			if fact.WeighCard != nil {
				if !w.locallySent(item.ID) {
					if err := sender.SendText(ctx, cfg.ChatID, plan.Render(fact.WeighCard)); err != nil {
						w.saveMediaError(ctx, item.ID, "发送文字失败: "+err.Error())
						w.releaseTemporary(ctx, event, fmt.Errorf("发送文字失败: %w", err))
						return
					}
					w.markLocallySent(item.ID)
				}
				sentAt := w.cfg.Now().UTC()
				if err := w.saveSentWithRetry(ctx, item.ID, cfg.ChatID, sentAt); err != nil {
					w.releaseTemporary(ctx, event, fmt.Errorf("保存发送结果失败: %w", err))
					return
				}
				w.clearLocallySent(item.ID)
				item.SentAt = &sentAt
				continue
			}
		}

		if !w.canReuseUpload(*item, botID) {
			built, buildErr := w.buildMedia(ctx, event, &fact, &factParsed, *item)
			if buildErr != nil {
				w.failEvent(ctx, event, item.ID, "媒体生成失败: "+buildErr.Error())
				return
			}
			uploadedID, uploadErr := sender.UploadImage(ctx, built.fileName, built.data)
			if uploadErr != nil {
				w.saveMediaError(ctx, item.ID, "上传媒体失败: "+uploadErr.Error())
				w.releaseTemporary(ctx, event, fmt.Errorf("上传媒体失败: %w", uploadErr))
				return
			}
			uploadedAt := w.cfg.Now().UTC()
			if err := w.store.SaveMediaUpload(ctx, item.ID, built.fileName, built.contentType, int64(len(built.data)),
				built.width, built.height, built.sha256, uploadedID, botID, uploadedAt); err != nil {
				w.releaseTemporary(ctx, event, fmt.Errorf("保存媒体 ID 失败: %w", err))
				return
			}
			item.MediaID = uploadedID
			item.BotID = botID
			item.MediaUploadedAt = &uploadedAt
			item.FileName = built.fileName
			item.ContentType = built.contentType
			item.SizeBytes = int64(len(built.data))
			item.Width = built.width
			item.Height = built.height
			item.SHA256 = built.sha256
		}

		if !w.locallySent(item.ID) {
			if err := sender.SendImage(ctx, cfg.ChatID, item.MediaID); err != nil {
				w.saveMediaError(ctx, item.ID, "发送图片失败: "+err.Error())
				w.releaseTemporary(ctx, event, fmt.Errorf("发送图片失败: %w", err))
				return
			}
			w.markLocallySent(item.ID)
		}
		sentAt := w.cfg.Now().UTC()
		if err := w.saveSentWithRetry(ctx, item.ID, cfg.ChatID, sentAt); err != nil {
			w.releaseTemporary(ctx, event, fmt.Errorf("保存发送结果失败: %w", err))
			return
		}
		w.clearLocallySent(item.ID)
		item.SentAt = &sentAt
	}

	if err := w.store.CompleteEvent(ctx, event.ID, w.cfg.WorkerID, w.cfg.Now().UTC()); err != nil {
		w.cfg.Logger.Error("标记通知事件完成失败", "event_id", event.ID, "event_key", event.EventKey, "err", err)
	}
}

// processSummaryEvent sends one scheduled summary text message. Summary
// events carry no media rows; completion is recorded on the event row.
func (w *Worker) processSummaryEvent(ctx context.Context, cfg BotConfig, sender Sender, event Event) {
	var fact Fact
	parsed := false
	if err := parseFact(event, &fact, &parsed); err != nil {
		w.failEvent(ctx, event, 0, "事件快照解析失败: "+err.Error())
		return
	}
	if fact.Summary == nil {
		w.failEvent(ctx, event, 0, "汇总事件缺少汇总内容")
		return
	}
	if next, limited, err := w.rateLimitWait(ctx, cfg.ChatID, event); err != nil {
		w.releaseTemporary(ctx, event, err)
		return
	} else if limited {
		w.releaseRateLimited(ctx, event, next)
		return
	}
	if err := sender.SendText(ctx, cfg.ChatID, RenderSummaryText(fact.Summary)); err != nil {
		w.releaseTemporary(ctx, event, fmt.Errorf("发送汇总文字失败: %w", err))
		return
	}
	if err := w.store.CompleteEvent(ctx, event.ID, w.cfg.WorkerID, w.cfg.Now().UTC()); err != nil {
		w.cfg.Logger.Error("标记汇总通知事件完成失败", "event_id", event.ID, "event_key", event.EventKey, "err", err)
	}
}

type builtMedia struct {
	fileName    string
	contentType string
	data        []byte
	width       int
	height      int
	sha256      string
}

func parseFact(event Event, fact *Fact, parsed *bool) error {
	if *parsed {
		return nil
	}
	if err := json.Unmarshal(event.Fact, fact); err != nil {
		return fmt.Errorf("事件快照解析失败: %w", err)
	}
	if fact.Version != 0 && fact.Version != 1 && fact.Version != FactVersion {
		return fmt.Errorf("不支持的事件快照版本: %d", fact.Version)
	}
	*parsed = true
	return nil
}

func (w *Worker) buildMedia(ctx context.Context, event Event, fact *Fact, parsed *bool, item Media) (builtMedia, error) {
	if err := parseFact(event, fact, parsed); err != nil {
		return builtMedia{}, err
	}
	base := fmt.Sprintf("wecom-%d-%d-%s", event.ID, item.Position, item.Kind)
	switch item.Kind {
	case MediaWeightCard:
		if fact.WeighCard != nil {
			return w.renderWeightCardMedia(ctx, base, fact.WeighCard)
		}
		return w.renderSheet(ctx, base, fact.WeightCard)
	case MediaTicket:
		return w.renderSheet(ctx, base, fact.Ticket)
	case MediaNotice:
		return w.renderSheet(ctx, base, fact.Notice)
	case MediaPhoto:
		data, err := w.images.Read(ctx, item.Source, item.ImageID)
		if err != nil {
			return builtMedia{}, fmt.Errorf("读取摄像头照片失败: %w", err)
		}
		normalized, err := normalizeImageData(data, normalizeOptions{maxSide: photoMaxSide, maxPixels: photoMaxPixels})
		if err != nil {
			return builtMedia{}, fmt.Errorf("摄像头照片无效: %w", err)
		}
		return builtMedia{
			fileName: base + "." + normalized.ext, contentType: normalized.contentType,
			data: normalized.data, width: normalized.width, height: normalized.height, sha256: normalized.sha256,
		}, nil
	default:
		return builtMedia{}, fmt.Errorf("不支持的媒体类型: %s", item.Kind)
	}
}

func (w *Worker) renderSheet(ctx context.Context, base string, sheet *PrintSheet) (builtMedia, error) {
	if sheet == nil {
		return builtMedia{}, errors.New("事件快照缺少对应内容")
	}
	renderer := w.render
	if renderer == nil {
		renderer = agentprinter.RenderPNG
	}
	data, err := renderer(ctx, toAgentSheet(sheet))
	if err != nil {
		return builtMedia{}, fmt.Errorf("渲染图片失败: %w", err)
	}
	return normalizedRenderedMedia(base, data)
}

func (w *Worker) renderWeightCardMedia(ctx context.Context, base string, card *WeighCard) (builtMedia, error) {
	renderer := w.renderWeighCard
	if renderer == nil {
		renderer = agentprinter.RenderWeightCardPNG
	}
	data, err := renderer(ctx, toAgentWeightCard(card))
	if err != nil {
		return builtMedia{}, fmt.Errorf("渲染图片失败: %w", err)
	}
	return normalizedRenderedMedia(base, data)
}

func normalizedRenderedMedia(base string, data []byte) (builtMedia, error) {
	normalized, err := normalizeImageData(data, normalizeOptions{requirePNG: true, maxSide: maxInputSide, maxPixels: maxInputPixels})
	if err != nil {
		return builtMedia{}, fmt.Errorf("渲染图片无效: %w", err)
	}
	return builtMedia{
		fileName: base + "." + normalized.ext, contentType: normalized.contentType,
		data: normalized.data, width: normalized.width, height: normalized.height, sha256: normalized.sha256,
	}, nil
}

func toAgentWeightCard(card *WeighCard) *agentprinter.WeightCard {
	if card == nil {
		return nil
	}
	return &agentprinter.WeightCard{
		StageCode: card.StageCode, Stage: card.Stage, Business: card.Business,
		Plate: card.Plate, Material: card.Material, PartyLabel: card.PartyLabel,
		PartyName: card.PartyName, DocLabel: card.DocLabel, DocNo: card.DocNo,
		WeightLabel: card.WeightLabel, Reading: card.Reading, Gross: card.Gross, Tare: card.Tare,
		AdjustmentLabel: card.AdjustmentLabel, Adjustment: card.Adjustment, AdjustmentDetail: card.AdjustmentDetail, Net: card.Net,
		CapturedAt: card.CapturedAt, SourceLabel: card.SourceLabel,
	}
}

func toAgentSheet(sheet *PrintSheet) *agentprinter.Sheet {
	if sheet == nil {
		return nil
	}
	rows := make([][]agentprinter.Field, len(sheet.Rows))
	for i, row := range sheet.Rows {
		rows[i] = make([]agentprinter.Field, len(row))
		for j, field := range row {
			rows[i][j] = agentprinter.Field{Label: field.Label, Value: field.Value, Note: field.Note}
		}
	}
	return &agentprinter.Sheet{
		Template: sheet.Template, Width: sheet.WidthMM, Height: sheet.HeightMM,
		Title: sheet.Title, Marks: append([]string(nil), sheet.Marks...), Rows: rows,
	}
}

func (w *Worker) canReuseUpload(item Media, botID string) bool {
	if item.MediaID == "" || item.BotID != botID || item.MediaUploadedAt == nil {
		return false
	}
	return w.cfg.Now().UTC().Sub(item.MediaUploadedAt.UTC()) < mediaUploadTTL
}

func (w *Worker) saveSentWithRetry(ctx context.Context, mediaID int64, chatID string, at time.Time) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = w.store.SaveMediaSent(ctx, mediaID, chatID, at)
		if err == nil {
			return nil
		}
	}
	return err
}

func (w *Worker) locallySent(mediaID int64) bool {
	w.sentMu.Lock()
	defer w.sentMu.Unlock()
	return w.sentGuard[mediaID]
}

func (w *Worker) markLocallySent(mediaID int64) {
	w.sentMu.Lock()
	w.sentGuard[mediaID] = true
	w.sentMu.Unlock()
}

func (w *Worker) clearLocallySent(mediaID int64) {
	w.sentMu.Lock()
	delete(w.sentGuard, mediaID)
	w.sentMu.Unlock()
}

func (w *Worker) saveMediaError(ctx context.Context, mediaID int64, message string) {
	if err := w.store.SaveMediaError(ctx, mediaID, message); err != nil {
		w.cfg.Logger.Error("记录媒体失败原因失败", "media_id", mediaID, "err", err)
	}
}

func (w *Worker) rateLimitWait(ctx context.Context, chatID string, event Event) (time.Time, bool, error) {
	now := w.cfg.Now().UTC()
	stats, err := w.store.SentStats(ctx, chatID, now)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("读取限流统计失败: %w", err)
	}
	var waitUntil time.Time
	if w.cfg.MaxPerMinute > 0 && stats.MinuteCount >= w.cfg.MaxPerMinute {
		reset := now.Add(time.Minute)
		if stats.OldestMinute != nil {
			reset = stats.OldestMinute.Add(time.Minute)
		}
		if reset.After(waitUntil) {
			waitUntil = reset
		}
	}
	if w.cfg.MaxPerHour > 0 && stats.HourCount >= w.cfg.MaxPerHour {
		reset := now.Add(time.Hour)
		if stats.OldestHour != nil {
			reset = stats.OldestHour.Add(time.Hour)
		}
		if reset.After(waitUntil) {
			waitUntil = reset
		}
	}
	if waitUntil.IsZero() {
		return time.Time{}, false, nil
	}
	if !waitUntil.After(now) {
		waitUntil = now.Add(time.Second)
	}
	return waitUntil, true, nil
}

func (w *Worker) retryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := w.cfg.RetryBase
	for i := 1; i < attempts; i++ {
		if delay >= w.cfg.RetryMax/2 {
			return w.cfg.RetryMax
		}
		delay *= 2
	}
	if delay > w.cfg.RetryMax {
		return w.cfg.RetryMax
	}
	return delay
}

func (w *Worker) releaseTemporary(ctx context.Context, event Event, cause error) {
	now := w.cfg.Now().UTC()
	attempts := event.Attempts + 1
	next := now.Add(w.retryDelay(attempts))
	message := cause.Error()
	if err := w.store.ReleaseEvent(ctx, event.ID, w.cfg.WorkerID, next, message, true); err != nil {
		w.cfg.Logger.Error("释放通知事件重试失败", "event_id", event.ID, "event_key", event.EventKey, "err", err)
	}
	w.cfg.Logger.Warn("通知事件暂时失败，稍后重试", "event_id", event.ID, "event_key", event.EventKey,
		"attempt", attempts, "next_attempt_at", next, "err", cause)
}

func (w *Worker) releaseRateLimited(ctx context.Context, event Event, next time.Time) {
	if err := w.store.ReleaseEvent(ctx, event.ID, w.cfg.WorkerID, next, "达到目标会话发送频率限制", false); err != nil {
		w.cfg.Logger.Error("释放限流通知事件失败", "event_id", event.ID, "event_key", event.EventKey, "err", err)
	}
	w.cfg.Logger.Info("目标会话达到发送频率限制，延后投递", "event_id", event.ID, "event_key", event.EventKey, "next_attempt_at", next)
}

func (w *Worker) failEvent(ctx context.Context, event Event, mediaID int64, message string) {
	if mediaID != 0 {
		w.saveMediaError(ctx, mediaID, message)
	}
	if err := w.store.FailEvent(ctx, event.ID, w.cfg.WorkerID, message); err != nil {
		w.cfg.Logger.Error("标记通知事件失败状态失败", "event_id", event.ID, "event_key", event.EventKey, "err", err)
	}
	w.cfg.Logger.Error("通知事件永久失败", "event_id", event.ID, "event_key", event.EventKey, "err", message)
}
