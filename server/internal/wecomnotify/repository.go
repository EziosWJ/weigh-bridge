package wecomnotify

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"gorm.io/gorm"
)

// Repository is the factory-local PostgreSQL store for the WeCom bot
// configuration, recent chat hints and the durable notification outbox.
type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) DB() *gorm.DB { return r.db }

const configColumns = `id, (enabled = 1) AS enabled, bot_id, secret_ciphertext, chat_id,
	display_name, weight_notify_format, text_template, text_template_custom, photo_mode, photo_camera_ids::text AS photo_camera_ids,
	version, last_error, last_error_at, last_connected_at, update_time`

func (r *Repository) LoadConfig(ctx context.Context) (BotConfig, error) {
	var cfg BotConfig
	err := r.db.WithContext(ctx).Raw("SELECT " + configColumns + " FROM wb_wecom_bot_config WHERE id = 1").Scan(&cfg).Error
	if err != nil {
		return BotConfig{}, err
	}
	if cfg.ID == 0 {
		return BotConfig{}, errors.New("企业微信机器人配置尚未初始化")
	}
	return cfg, nil
}

// UpdateConfig saves the singleton configuration with optimistic locking and
// writes the audit record in the same transaction. The audit event never
// contains the Secret plaintext or ciphertext.
func (r *Repository) UpdateConfig(ctx context.Context, expectedVersion int64, enabled bool, botID, ciphertext, chatID, displayName, weightFormat, textTemplate, textCustomTemplate, photoMode string, photoCameraIDs []int64, at time.Time, e audit.Event) (BotConfig, error) {
	photoIDsJSON, err := json.Marshal(append([]int64{}, photoCameraIDs...))
	if err != nil {
		return BotConfig{}, err
	}
	var updated BotConfig
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current BotConfig
		if err := tx.Raw("SELECT " + configColumns + " FROM wb_wecom_bot_config WHERE id = 1 FOR UPDATE").Scan(&current).Error; err != nil {
			return err
		}
		if current.ID == 0 {
			return errors.New("企业微信机器人配置尚未初始化")
		}
		if current.Version != expectedVersion {
			return ErrConflict
		}
		enabledFlag := 0
		if enabled {
			enabledFlag = 1
		}
		nextVersion := current.Version + 1
		if err := tx.Exec(`UPDATE wb_wecom_bot_config
			SET enabled = ?, bot_id = ?, secret_ciphertext = ?, chat_id = ?, display_name = ?,
			    weight_notify_format = ?, text_template = ?, text_template_custom = ?, photo_mode = ?, photo_camera_ids = ?::jsonb,
			    version = ?, last_error = '', last_error_at = NULL, update_time = ?
			WHERE id = 1`, enabledFlag, botID, ciphertext, chatID, displayName, weightFormat, textTemplate, textCustomTemplate, photoMode, string(photoIDsJSON), nextVersion, at).Error; err != nil {
			return err
		}
		updated = current
		updated.Enabled = enabled
		updated.BotID = botID
		updated.SecretCiphertext = ciphertext
		updated.ChatID = chatID
		updated.DisplayName = displayName
		updated.WeightNotifyFormat = weightFormat
		updated.TextTemplate = textTemplate
		updated.TextCustomTemplate = textCustomTemplate
		updated.PhotoMode = photoMode
		updated.PhotoCameraIDs = append(CameraIDList(nil), photoCameraIDs...)
		updated.Version = nextVersion
		updated.LastError = ""
		updated.LastErrorAt = nil
		updated.UpdateTime = at
		return audit.RecordOn(ctx, tx, e)
	})
	if err != nil {
		return BotConfig{}, err
	}
	return updated, nil
}

func (r *Repository) SaveConnectionSuccess(ctx context.Context, botID string, at time.Time) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_bot_config
		SET last_connected_at = ?, last_error = '', last_error_at = NULL, update_time = ?
		WHERE id = 1 AND bot_id = ?`, at, at, botID).Error
}

func (r *Repository) SaveConnectionError(ctx context.Context, botID, message string, at time.Time) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_bot_config
		SET last_error = ?, last_error_at = ?, update_time = ?
		WHERE id = 1 AND bot_id = ?`, truncateError(message), at, at, botID).Error
}

func (r *Repository) RecordChatHint(ctx context.Context, hint ChatHint) error {
	return r.db.WithContext(ctx).Exec(`INSERT INTO wb_wecom_chat_hint
		(chat_id, chat_type, last_sender, last_message_at, update_time)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (chat_id) DO UPDATE SET
			chat_type = EXCLUDED.chat_type,
			last_sender = EXCLUDED.last_sender,
			last_message_at = GREATEST(wb_wecom_chat_hint.last_message_at, EXCLUDED.last_message_at),
			update_time = EXCLUDED.update_time`,
		hint.ChatID, hint.ChatType, hint.LastSender, hint.LastMessageAt, time.Now().UTC()).Error
}

func (r *Repository) ListChatHints(ctx context.Context, limit int) ([]ChatHint, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	hints := []ChatHint{}
	err := r.db.WithContext(ctx).Raw(`SELECT chat_id, chat_type, last_sender, last_message_at
		FROM wb_wecom_chat_hint ORDER BY last_message_at DESC, chat_id LIMIT ?`, limit).Scan(&hints).Error
	return hints, err
}

func (r *Repository) QueueStats(ctx context.Context) (QueueStats, error) {
	var stats QueueStats
	err := r.db.WithContext(ctx).Raw(`SELECT
		COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0) AS pending,
		COALESCE(SUM(CASE WHEN status = 'sending' THEN 1 ELSE 0 END), 0) AS sending,
		COALESCE(SUM(CASE WHEN status = 'sent' THEN 1 ELSE 0 END), 0) AS sent,
		COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0) AS failed
		FROM wb_wecom_notify_event`).Scan(&stats).Error
	return stats, err
}

const eventColumns = `id, event_key, event_type, group_key, site_code, COALESCE(task_id, 0) AS task_id, ticket_id,
	task_no, ticket_no, plate, occurred_at, fact::text AS fact, status, attempts,
	next_attempt_at, locked_by, lock_expires_at, last_error, sent_at, created_at, updated_at`

const mediaColumns = `id, event_id, position, kind, image_id, view, source, camera_name,
	file_name, content_type, size_bytes, width, height, sha256, media_id, bot_id,
	media_uploaded_at, chat_id, sent_at, last_error, created_at, updated_at`

// ClaimEvents leases up to limit due events. Events in one group are strictly
// serialized: a later event cannot be claimed while any earlier event in the
// same group is still pending or sending.
func (r *Repository) ClaimEvents(ctx context.Context, workerID string, now time.Time, lease time.Duration, limit int) ([]Event, error) {
	if limit <= 0 {
		return nil, nil
	}
	lockUntil := now.Add(lease)
	var events []Event
	err := r.db.WithContext(ctx).Raw(`WITH due AS (
		SELECT e.id
		FROM wb_wecom_notify_event e
		WHERE (
			(e.status = 'pending' AND e.next_attempt_at <= ?)
			OR (e.status = 'sending' AND e.lock_expires_at IS NOT NULL AND e.lock_expires_at <= ?)
		)
		AND NOT EXISTS (
			SELECT 1 FROM wb_wecom_notify_event p
			WHERE p.group_key = e.group_key AND p.id < e.id AND p.status IN ('pending', 'sending')
		)
		ORDER BY e.id
		LIMIT ?
		FOR UPDATE SKIP LOCKED
	)
	UPDATE wb_wecom_notify_event e
	SET status = 'sending', locked_by = ?, lock_expires_at = ?, updated_at = ?
	FROM due
	WHERE e.id = due.id
	RETURNING `+prefixedEventColumns("e"), now, now, limit, workerID, lockUntil, now).Scan(&events).Error
	if err != nil {
		return nil, err
	}
	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
	return events, nil
}

func prefixedEventColumns(alias string) string {
	return alias + `.id, ` + alias + `.event_key, ` + alias + `.event_type, ` + alias + `.group_key, ` +
		alias + `.site_code, COALESCE(` + alias + `.task_id, 0) AS task_id, ` + alias + `.ticket_id, ` +
		alias + `.task_no, ` + alias + `.ticket_no, ` + alias + `.plate, ` +
		alias + `.occurred_at, ` + alias + `.fact::text AS fact, ` +
		alias + `.status, ` + alias + `.attempts, ` + alias + `.next_attempt_at, ` + alias + `.locked_by, ` +
		alias + `.lock_expires_at, ` + alias + `.last_error, ` + alias + `.sent_at, ` + alias + `.created_at, ` + alias + `.updated_at`
}

func (r *Repository) LoadMedia(ctx context.Context, eventID int64) ([]Media, error) {
	var media []Media
	err := r.db.WithContext(ctx).Raw("SELECT "+mediaColumns+" FROM wb_wecom_notify_media WHERE event_id = ? ORDER BY position, id", eventID).Scan(&media).Error
	return media, err
}

func (r *Repository) SaveMediaUpload(ctx context.Context, mediaID int64, fileName, contentType string, sizeBytes int64, width, height int, sha256, uploadedMediaID, botID string, at time.Time) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_media
		SET file_name = ?, content_type = ?, size_bytes = ?, width = ?, height = ?, sha256 = ?,
		    media_id = ?, bot_id = ?, media_uploaded_at = ?, last_error = '', updated_at = ?
		WHERE id = ? AND sent_at IS NULL`,
		fileName, contentType, sizeBytes, width, height, sha256, uploadedMediaID, botID, at, at, mediaID).Error
}

func (r *Repository) SaveMediaSent(ctx context.Context, mediaID int64, chatID string, at time.Time) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_media
		SET chat_id = ?, sent_at = ?, last_error = '', updated_at = ?
		WHERE id = ?`, chatID, at, at, mediaID).Error
}

func (r *Repository) SaveMediaError(ctx context.Context, mediaID int64, message string) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_media
		SET last_error = ?, updated_at = ?
		WHERE id = ?`, truncateError(message), time.Now().UTC(), mediaID).Error
}

func (r *Repository) CompleteEvent(ctx context.Context, eventID int64, workerID string, at time.Time) error {
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_event
		SET status = 'sent', sent_at = ?, locked_by = '', lock_expires_at = NULL, last_error = '', updated_at = ?
		WHERE id = ? AND locked_by = ? AND status = 'sending'`, at, at, eventID, workerID).Error
}

func (r *Repository) ReleaseEvent(ctx context.Context, eventID int64, workerID string, next time.Time, message string, incrementAttempts bool) error {
	increment := 0
	if incrementAttempts {
		increment = 1
	}
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_event
		SET status = 'pending', locked_by = '', lock_expires_at = NULL,
		    next_attempt_at = ?, last_error = ?, attempts = attempts + ?, updated_at = ?
		WHERE id = ? AND locked_by = ? AND status = 'sending'`,
		next, truncateError(message), increment, time.Now().UTC(), eventID, workerID).Error
}

func (r *Repository) FailEvent(ctx context.Context, eventID int64, workerID string, message string) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Exec(`UPDATE wb_wecom_notify_event
		SET status = 'failed', locked_by = '', lock_expires_at = NULL, last_error = ?, updated_at = ?
		WHERE id = ? AND locked_by = ? AND status = 'sending'`,
		truncateError(message), now, eventID, workerID).Error
}

func (r *Repository) SentStats(ctx context.Context, chatID string, now time.Time) (SentStats, error) {
	var stats SentStats
	query := `SELECT COUNT(*) AS count, MIN(sent_at) AS oldest
		FROM wb_wecom_notify_media WHERE chat_id = ? AND sent_at IS NOT NULL AND sent_at >= ?`
	var minute struct {
		Count  int
		Oldest *time.Time
	}
	if err := r.db.WithContext(ctx).Raw(query, chatID, now.Add(-time.Minute)).Scan(&minute).Error; err != nil {
		return SentStats{}, err
	}
	stats.MinuteCount = minute.Count
	stats.OldestMinute = minute.Oldest
	var hour struct {
		Count  int
		Oldest *time.Time
	}
	if err := r.db.WithContext(ctx).Raw(query, chatID, now.Add(-time.Hour)).Scan(&hour).Error; err != nil {
		return SentStats{}, err
	}
	stats.HourCount = hour.Count
	stats.OldestHour = hour.Oldest
	return stats, nil
}

func (r *Repository) RecordAudit(ctx context.Context, e audit.Event) error {
	return audit.RecordOn(ctx, r.db.WithContext(ctx), e)
}

func truncateError(message string) string {
	const max = 1000
	if len(message) > max {
		return message[:max]
	}
	return message
}
