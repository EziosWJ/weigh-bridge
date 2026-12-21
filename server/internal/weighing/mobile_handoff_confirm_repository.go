package weighing

import (
	"context"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"gorm.io/gorm"
)

// MobileConfirmInput is the mobile handoff confirmation payload. Evidence and
// the session token are deliberately excluded from the command hash so a
// retry with a fresh camera set or a renewed session remains idempotent.
type MobileConfirmInput struct {
	ScaleCode     string        `json:"scaleCode"`
	ClientID      string        `json:"clientId"`
	Reason        string        `json:"reason"`
	SessionToken  string        `json:"-"`
	RequestID     string        `json:"requestId"`
	HandoffID     int64         `json:"handoffId"`
	Business      BusinessInput `json:"business"`
	Weight        Tonnes        `json:"weight"`
	WeighedAt     time.Time     `json:"weighedAt"`
	Evidence      JSON          `json:"-"`
	PlateEvidence JSON          `json:"-"`
}

func (in MobileConfirmInput) sessionInput() SessionInput {
	return SessionInput{ClientID: in.ClientID, SessionToken: in.SessionToken, Reason: in.Reason}
}

// ConfirmMobileFirst creates the first weighing record from the mobile-locked
// value. It intentionally does not create or consume a D12 Sample.
func (r *Repository) ConfirmMobileFirst(ctx context.Context, in MobileConfirmInput, e audit.Event) (CommandResult, error) {
	var session ScaleSession
	var task Task
	return r.command(ctx, in.RequestID, "mobile.first.confirm", in, e, func(tx *gorm.DB) error {
		var err error
		session, err = lockSession(tx, in.ScaleCode)
		return err
	}, func(tx *gorm.DB, name string) (commandOutcome, error) {
		out := commandOutcome{}
		if !validSession(session, e.Metadata.ActorID, in.sessionInput()) {
			return out, ErrSession
		}
		if in.Weight <= 0 || in.WeighedAt.IsZero() {
			return out, ErrWeight
		}
		business, err := resolveBusiness(tx, in.Business, nil)
		if err != nil {
			return out, err
		}
		var active int64
		if err := tx.Model(&Task{}).Where("plate=? AND status='awaiting_second'", business.Plate).Count(&active).Error; err != nil {
			return out, err
		}
		if active > 0 {
			return out, ErrConflict
		}
		var scale Scale
		if err := tx.Where("code=?", in.ScaleCode).Take(&scale).Error; err != nil {
			return out, err
		}
		number, err := nextNumber(tx, "task", "RW", r.dataDir, time.Now().UTC())
		if err != nil {
			return out, err
		}
		now := time.Now().UTC()
		task = Task{
			SiteCode: scale.SiteCode, TaskNo: number, Mode: "normal",
			Plate: business.Plate, Direction: business.Direction, Status: "awaiting_second",
			ScaleCode: in.ScaleCode, MaterialID: business.MaterialID, PartyID: business.PartyID,
			CarrierID: business.CarrierID, Business: business, Version: 1,
			CreateTime: now, UpdateTime: now, ActorID: e.Metadata.ActorID, ActorName: name,
		}
		if err := tx.Create(&task).Error; err != nil {
			return out, err
		}
		record := WeighRecord{
			TaskID: task.ID, Source: mobileLockedSource, Stage: "first",
			Kind: weighingKind(business.Direction, "first"), Weight: in.Weight,
			CapturedAt: in.WeighedAt, ConfirmedAt: now, ScaleCode: in.ScaleCode,
			ActorID: e.Metadata.ActorID, ActorName: name,
			Evidence: in.Evidence, PlateEvidence: in.PlateEvidence,
		}
		if err := tx.Create(&record).Error; err != nil {
			return out, err
		}
		if err := tx.Model(&task).Update("current_first_record_id", record.ID).Error; err != nil {
			return out, err
		}
		task.CurrentFirstRecordID = ptr(record.ID)
		if err := enqueueWecomFirstWeigh(tx, task, record); err != nil {
			return out, err
		}
		out.result = CommandResult{TaskID: task.ID, RecordID: record.ID, TaskVersion: task.Version, Status: task.Status}
		out.event.After = snapshot(task.Business)
		return out, nil
	})
}

// ConfirmMobileSecond creates the official ticket from the mobile-locked second
// value. The first record was created by ConfirmMobileFirst; normal D12
// confirmation remains untouched.
func (r *Repository) ConfirmMobileSecond(ctx context.Context, taskID int64, in MobileConfirmInput, e audit.Event) (CommandResult, error) {
	var session ScaleSession
	var task Task
	var ticket Ticket
	return r.command(ctx, in.RequestID, "mobile.second.confirm", in, e, func(tx *gorm.DB) error {
		var err error
		session, err = lockSession(tx, in.ScaleCode)
		if err != nil {
			return err
		}
		task, err = lockRow[Task](tx, taskID)
		return err
	}, func(tx *gorm.DB, name string) (commandOutcome, error) {
		out := commandOutcome{result: CommandResult{TaskID: taskID, TaskVersion: task.Version, Status: task.Status}}
		if !validSession(session, e.Metadata.ActorID, in.sessionInput()) {
			return out, ErrSession
		}
		if task.Status != "awaiting_second" || task.CurrentFirstRecordID == nil {
			return out, ErrConflict
		}
		if task.Direction != "outbound" || task.ScaleCode != in.ScaleCode {
			return out, ErrForbidden
		}
		if in.Weight <= 0 || in.WeighedAt.IsZero() {
			return out, ErrWeight
		}
		first, err := findOne[WeighRecord](tx, *task.CurrentFirstRecordID)
		if err != nil {
			return out, err
		}
		now := time.Now().UTC()
		second := WeighRecord{
			TaskID: task.ID, Source: mobileLockedSource, Stage: "second",
			Kind: weighingKind(task.Direction, "second"), Weight: in.Weight,
			CapturedAt: in.WeighedAt, ConfirmedAt: now, ScaleCode: in.ScaleCode,
			ActorID: e.Metadata.ActorID, ActorName: name,
			Evidence: in.Evidence, PlateEvidence: in.PlateEvidence,
		}
		if err := tx.Create(&second).Error; err != nil {
			return out, err
		}
		ticket, err = makeTicketWithItems(task, first, second, nil, nil, "", false, e.Metadata.ActorID, name, nil)
		if err != nil {
			return out, err
		}
		ticket.EntryType = "mobile_scan"
		if err := insertTicket(ctx, tx, &ticket, r.dataDir); err != nil {
			return out, err
		}
		if err := r.bindTripTicket(tx, task.ID, ticket.ID); err != nil {
			return out, err
		}
		if err := enqueueTicketChange(tx, ticket, nil, "issue", name); err != nil {
			return out, err
		}
		task.CurrentSecondRecordID = ptr(second.ID)
		task.Status = "completed"
		task.CompletedAt = &now
		task.UpdateTime = now
		task.Version++
		if err := tx.Save(&task).Error; err != nil {
			return out, err
		}
		if err := enqueueWecomSecondWeigh(tx, task, ticket, second); err != nil {
			return out, err
		}
		out.result = CommandResult{TaskID: task.ID, RecordID: second.ID, TicketID: ticket.ID, TaskVersion: task.Version, Status: task.Status}
		out.event.Before = snapshot(task.Business)
		out.event.After = snapshot(ticketView(ticket))
		return out, nil
	})
}
