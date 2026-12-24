package wecomnotify

import (
	"context"
	"encoding/json"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"gorm.io/gorm"
)

const summaryRuleSelect = `SELECT r.id, r.name, r.material_id,
	COALESCE(m.name, '全部物料') AS material_name,
	r.cutover_hour, r.push_time, (r.enabled = 1) AS enabled, r.version, r.update_time
	FROM wb_wecom_summary_rule r
	LEFT JOIN wb_material m ON m.id = r.material_id`

func summaryNullableID(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// ListSummaryRules returns every configured summary rule ordered by id.
func (r *Repository) ListSummaryRules(ctx context.Context) ([]SummaryRule, error) {
	rules := []SummaryRule{}
	err := r.db.WithContext(ctx).Raw(summaryRuleSelect + " ORDER BY r.id").Scan(&rules).Error
	return rules, err
}

func loadSummaryRule(tx *gorm.DB, id int64) (SummaryRule, error) {
	var rule SummaryRule
	err := tx.Raw(summaryRuleSelect+" WHERE r.id = ?", id).Scan(&rule).Error
	if err != nil {
		return SummaryRule{}, err
	}
	if rule.ID == 0 {
		return SummaryRule{}, ErrConflict
	}
	return rule, nil
}

// SaveSummaryRule creates or updates one rule with optimistic locking and
// writes the audit record in the same transaction.
func (r *Repository) SaveSummaryRule(ctx context.Context, in SummaryRuleInput, actorID int64, at time.Time, e audit.Event) (SummaryRule, error) {
	var saved SummaryRule
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.MaterialID != nil {
			var count int64
			if err := tx.Raw("SELECT COUNT(*) FROM wb_material WHERE id = ?", *in.MaterialID).Scan(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrInvalid
			}
		}
		enabled := 0
		if in.Enabled {
			enabled = 1
		}
		if in.ID == 0 {
			var id int64
			if err := tx.Raw(`INSERT INTO wb_wecom_summary_rule
				(name, material_id, cutover_hour, push_time, enabled, version, create_by, update_by, create_time, update_time)
				VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?) RETURNING id`,
				in.Name, summaryNullableID(in.MaterialID), in.CutoverHour, in.PushTime, enabled, actorID, actorID, at, at).Scan(&id).Error; err != nil {
				return err
			}
			in.ID = id
		} else {
			result := tx.Exec(`UPDATE wb_wecom_summary_rule
				SET name = ?, material_id = ?, cutover_hour = ?, push_time = ?, enabled = ?,
				    version = version + 1, update_by = ?, update_time = ?
				WHERE id = ? AND version = ?`,
				in.Name, summaryNullableID(in.MaterialID), in.CutoverHour, in.PushTime, enabled, actorID, at, in.ID, in.Version)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return ErrConflict
			}
		}
		e.ResourceID = in.ID
		if err := audit.RecordOn(ctx, tx, e); err != nil {
			return err
		}
		rule, err := loadSummaryRule(tx, in.ID)
		if err != nil {
			return err
		}
		saved = rule
		return nil
	})
	if err != nil {
		return SummaryRule{}, err
	}
	return saved, nil
}

// DeleteSummaryRule deletes one rule with version checking and an audit record.
func (r *Repository) DeleteSummaryRule(ctx context.Context, id, version int64, at time.Time, e audit.Event) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec("DELETE FROM wb_wecom_summary_rule WHERE id = ? AND version = ?", id, version)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrConflict
		}
		e.ResourceID = id
		return audit.RecordOn(ctx, tx, e)
	})
}

// HasSummaryEvent reports whether a summary event with eventKey already exists.
func (r *Repository) HasSummaryEvent(ctx context.Context, eventKey string) (bool, error) {
	var exists bool
	err := r.db.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM wb_wecom_notify_event WHERE event_key = ?)", eventKey).Scan(&exists).Error
	return exists, err
}

type summaryPartyRow struct {
	Direction     string `gorm:"column:direction"`
	PartyName     string `gorm:"column:party_name"`
	TicketCount   int64  `gorm:"column:ticket_count"`
	NetMilliTonne int64  `gorm:"column:net_milli_tonne"`
}

// SummaryStats aggregates valid tickets issued inside [from, to) for the
// rule's material. Ticket business date uses issued_at, matching the cloud
// distiller-grains report.
func (r *Repository) SummaryStats(ctx context.Context, rule SummaryRule, from, to time.Time) (SummaryCard, error) {
	query := `SELECT t.direction AS direction,
		COALESCE(NULLIF(btrim(COALESCE(k.business_snapshot->>'partyName', '')), ''), '—') AS party_name,
		COUNT(*) AS ticket_count,
		COALESCE(SUM(k.final_gross_milli_tonne - k.final_tare_milli_tonne - k.net_adjustment_milli_tonne), 0) AS net_milli_tonne
		FROM wb_ticket k
		JOIN wb_transport_task t ON t.id = k.task_id
		WHERE k.status = 'valid' AND k.issued_at >= ? AND k.issued_at < ?`
	args := []any{from, to}
	if rule.MaterialID != nil {
		query += " AND t.material_id = ?"
		args = append(args, *rule.MaterialID)
	}
	query += " GROUP BY t.direction, COALESCE(NULLIF(btrim(COALESCE(k.business_snapshot->>'partyName', '')), ''), '—')"
	query += " ORDER BY net_milli_tonne DESC, party_name ASC"
	rows := []summaryPartyRow{}
	if err := r.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return SummaryCard{}, err
	}
	card := SummaryCard{}
	for _, row := range rows {
		if row.NetMilliTonne < 0 {
			return SummaryCard{}, ErrInvalid
		}
		card.TicketCount += row.TicketCount
		card.NetMilliTonne += row.NetMilliTonne
		switch row.Direction {
		case "outbound":
			card.OutboundCount += row.TicketCount
			card.OutboundNetMilliTonne += row.NetMilliTonne
		case "inbound":
			card.InboundCount += row.TicketCount
			card.InboundNetMilliTonne += row.NetMilliTonne
		default:
			return SummaryCard{}, ErrInvalid
		}
		if len(card.Parties) < summaryPartyLimit {
			card.Parties = append(card.Parties, SummaryParty{
				Name: row.PartyName, Direction: row.Direction,
				TicketCount: row.TicketCount, NetMilliTonne: row.NetMilliTonne,
			})
		}
	}
	return card, nil
}

// EnqueueSummaryEvent inserts the immutable summary event idempotently by
// event_key. Duplicate runs are ignored.
func (r *Repository) EnqueueSummaryEvent(ctx context.Context, rule SummaryRule, card SummaryCard, at time.Time) error {
	fact, err := json.Marshal(Fact{Version: FactVersion, Summary: &card})
	if err != nil {
		return err
	}
	now := at.UTC()
	eventKey := SummaryEventKey(rule.ID, card.BusinessDate)
	return r.db.WithContext(ctx).Exec(`INSERT INTO wb_wecom_notify_event
		(event_key, event_type, group_key, site_code, task_id, ticket_id, task_no, ticket_no, plate,
		 occurred_at, fact, status, attempts, next_attempt_at, created_at, updated_at)
		VALUES (?, ?, ?, COALESCE((SELECT site_code FROM wb_local_identity WHERE id = 1), ''),
			NULL, NULL, '', '', '', ?, ?::jsonb, 'pending', 0, ?, ?, ?)
		ON CONFLICT (event_key) DO NOTHING`,
		eventKey, EventSummary, eventKey, now, string(fact), now, now, now).Error
}
