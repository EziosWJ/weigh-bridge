//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	p "github.com/EziosWJ/weighbridge/server/internal/agentproto"
	"github.com/EziosWJ/weighbridge/server/internal/app"
	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/camera"
	platformdatabase "github.com/EziosWJ/weighbridge/server/internal/platform/database"
	"github.com/EziosWJ/weighbridge/server/internal/wecomnotify"
	"github.com/EziosWJ/weighbridge/server/internal/weighing"
)

type wecomEventTestRow struct {
	ID            int64      `gorm:"column:id"`
	EventKey      string     `gorm:"column:event_key"`
	EventType     string     `gorm:"column:event_type"`
	GroupKey      string     `gorm:"column:group_key"`
	SiteCode      string     `gorm:"column:site_code"`
	TaskID        int64      `gorm:"column:task_id"`
	TicketID      int64      `gorm:"column:ticket_id"`
	TaskNo        string     `gorm:"column:task_no"`
	TicketNo      string     `gorm:"column:ticket_no"`
	Plate         string     `gorm:"column:plate"`
	OccurredAt    time.Time  `gorm:"column:occurred_at"`
	Fact          string     `gorm:"column:fact"`
	Status        string     `gorm:"column:status"`
	Attempts      int        `gorm:"column:attempts"`
	NextAttemptAt time.Time  `gorm:"column:next_attempt_at"`
	LockedBy      string     `gorm:"column:locked_by"`
	LockExpiresAt *time.Time `gorm:"column:lock_expires_at"`
	LastError     string     `gorm:"column:last_error"`
	SentAt        *time.Time `gorm:"column:sent_at"`
}

type wecomMediaTestRow struct {
	ID              int64      `gorm:"column:id"`
	EventID         int64      `gorm:"column:event_id"`
	Position        int        `gorm:"column:position"`
	Kind            string     `gorm:"column:kind"`
	ImageID         string     `gorm:"column:image_id"`
	View            string     `gorm:"column:view"`
	Source          string     `gorm:"column:source"`
	CameraName      string     `gorm:"column:camera_name"`
	FileName        string     `gorm:"column:file_name"`
	ContentType     string     `gorm:"column:content_type"`
	SizeBytes       int64      `gorm:"column:size_bytes"`
	Width           int        `gorm:"column:width"`
	Height          int        `gorm:"column:height"`
	SHA256          string     `gorm:"column:sha256"`
	MediaID         string     `gorm:"column:media_id"`
	BotID           string     `gorm:"column:bot_id"`
	MediaUploadedAt *time.Time `gorm:"column:media_uploaded_at"`
	ChatID          string     `gorm:"column:chat_id"`
	SentAt          *time.Time `gorm:"column:sent_at"`
	LastError       string     `gorm:"column:last_error"`
}

type wecomFieldTest struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Note  string `json:"note"`
}

type wecomSheetTest struct {
	Template string             `json:"template"`
	WidthMM  int                `json:"widthMm"`
	HeightMM int                `json:"heightMm"`
	Layers   int                `json:"layers"`
	Title    string             `json:"title"`
	Marks    []string           `json:"marks"`
	Rows     [][]wecomFieldTest `json:"rows"`
}

type weighCardTest struct {
	StageCode   string `json:"stageCode"`
	Stage       string `json:"stage"`
	Business    string `json:"business"`
	Plate       string `json:"plate"`
	Material    string `json:"material"`
	PartyLabel  string `json:"partyLabel"`
	PartyName   string `json:"partyName"`
	DocLabel    string `json:"docLabel"`
	DocNo       string `json:"docNo"`
	WeightLabel string `json:"weightLabel"`
	Reading     string `json:"reading"`
	Gross       string `json:"gross"`
	Tare        string `json:"tare"`
	Net         string `json:"net"`
	CapturedAt  string `json:"capturedAt"`
	SourceLabel string `json:"sourceLabel"`
}

type wecomFactTest struct {
	Version    int             `json:"version"`
	WeightCard *wecomSheetTest `json:"weightCard"`
	WeighCard  *weighCardTest  `json:"weighCard"`
	Ticket     *wecomSheetTest `json:"ticket"`
	Notice     *wecomSheetTest `json:"notice"`
}

func wecomEventRows(t *testing.T, db *platformdatabase.Database, where string, args ...any) []wecomEventTestRow {
	t.Helper()
	query := `SELECT id, event_key, event_type, group_key, site_code, task_id,
		COALESCE(ticket_id, 0) AS ticket_id, task_no, ticket_no, plate, occurred_at,
		fact::text AS fact, status, attempts, next_attempt_at, locked_by,
		lock_expires_at, last_error, sent_at
		FROM wb_wecom_notify_event`
	if where != "" {
		query += " WHERE " + where
	}
	query += " ORDER BY id"
	var rows []wecomEventTestRow
	if err := db.GORM.Raw(query, args...).Scan(&rows).Error; err != nil {
		t.Fatalf("query wecom notify events: %v", err)
	}
	return rows
}

func wecomMediaRows(t *testing.T, db *platformdatabase.Database, eventID int64) []wecomMediaTestRow {
	t.Helper()
	var rows []wecomMediaTestRow
	if err := db.GORM.Raw(`SELECT id, event_id, position, kind, image_id, view, source,
		camera_name, file_name, content_type, size_bytes, width, height, sha256,
		media_id, bot_id, media_uploaded_at, chat_id, sent_at, last_error
		FROM wb_wecom_notify_media WHERE event_id = ? ORDER BY position, id`, eventID).Scan(&rows).Error; err != nil {
		t.Fatalf("query wecom notify media: %v", err)
	}
	return rows
}

func decodeWecomFact(t *testing.T, raw string) (wecomFactTest, map[string]json.RawMessage) {
	t.Helper()
	var fact wecomFactTest
	if err := json.Unmarshal([]byte(raw), &fact); err != nil {
		t.Fatalf("decode fact %s: %v", raw, err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		t.Fatalf("decode fact keys %s: %v", raw, err)
	}
	return fact, keys
}

func requireWecomFactKeys(t *testing.T, keys map[string]json.RawMessage, want ...string) {
	t.Helper()
	allowed := map[string]bool{}
	for _, key := range append([]string{"version"}, want...) {
		allowed[key] = true
	}
	if len(keys) != len(allowed) {
		t.Fatalf("fact keys = %v, want only %v", keys, allowed)
	}
	for key := range keys {
		if !allowed[key] {
			t.Fatalf("unexpected fact key %q in %v", key, keys)
		}
	}
}

func wecomSheetValue(sheet *wecomSheetTest, label string) (string, bool) {
	if sheet == nil {
		return "", false
	}
	for _, row := range sheet.Rows {
		for _, field := range row {
			if field.Label == label {
				return field.Value, true
			}
		}
	}
	return "", false
}

func requireWecomSheetValue(t *testing.T, sheet *wecomSheetTest, label, want string) {
	t.Helper()
	got, ok := wecomSheetValue(sheet, label)
	if !ok || got != want {
		t.Fatalf("sheet field %q = %q (present=%v), want %q; sheet=%+v", label, got, ok, want, sheet)
	}
}

func requireTimeNear(t *testing.T, label string, got, want time.Time, tolerance time.Duration) {
	t.Helper()
	diff := got.Sub(want)
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance {
		t.Fatalf("%s = %s, want within %s of %s", label, got, tolerance, want)
	}
}

func wecomMediaKinds(media []wecomMediaTestRow) []string {
	kinds := make([]string, len(media))
	for i, item := range media {
		if item.Position != i {
			return append(kinds[:i], fmt.Sprintf("bad-position-%d", item.Position))
		}
		kinds[i] = item.Kind
	}
	return kinds
}

func requireWecomMediaKinds(t *testing.T, media []wecomMediaTestRow, want ...string) {
	t.Helper()
	got := wecomMediaKinds(media)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("media kinds = %v, want %v; rows=%+v", got, want, media)
	}
}

func evidenceImageIDs(t *testing.T, raw weighing.JSON) []string {
	t.Helper()
	var evidence struct {
		Images []p.Image `json:"images"`
	}
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatalf("decode record evidence: %v", err)
	}
	ids := make([]string, 0, len(evidence.Images))
	for _, image := range evidence.Images {
		if image.Status == "" || image.Status == "captured" {
			ids = append(ids, image.ID)
		}
	}
	return ids
}

func requireWecomPhotoMediaMatches(t *testing.T, media []wecomMediaTestRow, start int, ids []string) {
	t.Helper()
	if len(ids) == 0 {
		t.Fatalf("expected captured photos in record evidence")
	}
	if len(media) < start+len(ids) {
		t.Fatalf("media rows = %+v, missing %d photos", media, len(ids))
	}
	for i, id := range ids {
		item := media[start+i]
		if item.Kind != wecomnotify.MediaPhoto || item.ImageID != id || item.Source != "server" {
			t.Fatalf("photo media[%d] = %+v, want image %q from server", start+i, item, id)
		}
	}
}

type wecomFixture struct {
	t        *testing.T
	db       *platformdatabase.Database
	api      *measurementAPI
	clientID string
	session  weighing.SessionResult
	checks   map[string]bool
	seq      int
}

func newWecomFixture(t *testing.T) *wecomFixture {
	t.Helper()
	db := openTemporaryDatabase(t, startBusinessPostgres(t).dsn)
	t.Cleanup(func() { _ = db.Close() })
	api := newMeasurementAPI(t, db)
	clientID := "wecom-media-browser"
	session := weighingData[weighing.SessionResult](t, api.router, "POST", "/api/weighing/scales/WB01/session/acquire", encodeJSON(t, map[string]any{"clientId": clientID}), api.token)
	return &wecomFixture{
		t: t, db: db, api: api, clientID: clientID, session: session,
		checks: map[string]bool{"plate": true, "business": true, "weight": true, "evidence": true, "fullyOnScale": true},
	}
}

func (f *wecomFixture) req(prefix string) string {
	f.seq++
	return fmt.Sprintf("wecom-%s-%d-%d", prefix, time.Now().UnixNano(), f.seq)
}

func (f *wecomFixture) captureFirst(plate, direction, weight string, business map[string]any) weighing.CommandResult {
	f.t.Helper()
	f.api.device.weight(weight)
	sample := weighingData[weighing.Sample](f.t, f.api.router, "POST", "/api/weighing/samples", f.api.encode(f.t, map[string]any{
		"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken, "business": business,
	}), f.api.token)
	if sample.Weight.String() != weight {
		f.t.Fatalf("first sample weight = %s, want %s", sample.Weight.String(), weight)
	}
	result := weighingData[weighing.CommandResult](f.t, f.api.router, "POST", "/api/weighing/tasks/first-confirmation", f.api.encode(f.t, map[string]any{
		"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken,
		"business": business, "sampleId": sample.ID, "requestId": f.req("first"), "checks": f.checks,
	}), f.api.token)
	if result.TaskID == 0 || result.RecordID == 0 || result.TaskVersion != 1 {
		f.t.Fatalf("first confirmation result: %+v", result)
	}
	return result
}

func (f *wecomFixture) captureSecond(taskID int64, version int64, weight string, business map[string]any) weighing.CommandResult {
	f.t.Helper()
	f.api.device.weight(weight)
	sample := weighingData[weighing.Sample](f.t, f.api.router, "POST", "/api/weighing/samples", f.api.encode(f.t, map[string]any{
		"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken,
		"taskId": taskID, "business": business,
	}), f.api.token)
	return weighingData[weighing.CommandResult](f.t, f.api.router, "POST", "/api/weighing/tasks/"+itoa(taskID)+"/second-confirmation", f.api.encode(f.t, map[string]any{
		"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken,
		"sampleId": sample.ID, "requestId": f.req("second"), "version": version, "checks": f.checks,
	}), f.api.token)
}

func (f *wecomFixture) manualSupplement(plate, direction string, firstWeight, secondWeight string) weighing.CommandResult {
	f.t.Helper()
	business := f.api.business(f.t, plate, direction)
	firstAt := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	secondAt := firstAt.Add(time.Hour)
	result := weighingData[weighing.CommandResult](f.t, f.api.router, "POST", "/api/weighing/manual-supplements", f.api.encode(f.t, map[string]any{
		"requestId": f.req("supplement"), "business": business,
		"firstWeight": firstWeight, "secondWeight": secondWeight,
		"firstWeighedAt": firstAt.Format(time.RFC3339), "secondWeighedAt": secondAt.Format(time.RFC3339),
		"reason": "power_failure",
	}), f.api.token)
	if result.TaskID == 0 || result.TicketID == 0 {
		f.t.Fatalf("manual supplement result: %+v", result)
	}
	return result
}

func TestPostgresWecomNotifyOutboxForBusinessCommands(t *testing.T) {
	f := newWecomFixture(t)
	rows := func(taskID int64) []wecomEventTestRow {
		return wecomEventRows(t, f.db, "task_id = ?", taskID)
	}
	getTask := func(taskID int64) weighing.TaskDetail {
		return weighingData[weighing.TaskDetail](t, f.api.router, "GET", "/api/weighing/tasks/"+itoa(taskID), "", f.api.token)
	}
	getTicket := func(ticketID int64) weighing.TicketView {
		return weighingData[weighing.TicketView](t, f.api.router, "GET", "/api/weighing/tickets/"+itoa(ticketID), "", f.api.token)
	}

	t.Run("first second correct reweigh void reopen", func(t *testing.T) {
		plate := "川A12345"
		business := f.api.business(t, plate, "inbound")
		first := f.captureFirst(plate, "inbound", "30", business)
		firstTask := getTask(first.TaskID)
		firstPhotos := evidenceImageIDs(t, firstTask.Records[0].Evidence)
		if len(firstPhotos) != 2 {
			t.Fatalf("first captured photos = %v", firstPhotos)
		}

		taskRows := rows(first.TaskID)
		if len(taskRows) != 1 {
			t.Fatalf("first confirmation events = %d: %+v", len(taskRows), taskRows)
		}
		firstRow := taskRows[0]
		if firstRow.EventType != "first_weigh" || firstRow.EventKey != fmt.Sprintf("first:F001:%s:%d", firstTask.TaskNo, first.RecordID) ||
			firstRow.GroupKey != fmt.Sprintf("task:%d", first.TaskID) || firstRow.SiteCode != "F001" ||
			firstRow.TaskID != first.TaskID || firstRow.TicketID != 0 ||
			firstRow.TaskNo != firstTask.TaskNo || firstRow.TicketNo != "" || firstRow.Plate != plate ||
			firstRow.Status != "pending" || firstRow.Attempts != 0 || firstRow.LastError != "" || firstRow.SentAt != nil {
			t.Fatalf("first event row = %+v", firstRow)
		}
		requireTimeNear(t, "first occurredAt", firstRow.OccurredAt, firstTask.Records[0].ConfirmedAt, 2*time.Millisecond)
		firstFact, firstKeys := decodeWecomFact(t, firstRow.Fact)
		requireWecomFactKeys(t, firstKeys, "weighCard")
		if firstFact.Version != wecomnotify.FactVersion || firstFact.WeighCard == nil || firstFact.WeightCard != nil || firstFact.Ticket != nil || firstFact.Notice != nil {
			t.Fatalf("first fact = %+v", firstFact)
		}
		card := firstFact.WeighCard
		if card.StageCode != "first" || card.Stage != "首磅" || card.Business != "入厂卸货" ||
			card.Plate != plate || card.Material != "测量物料" ||
			card.PartyLabel != "供货方" || card.PartyName != "测量供收方" ||
			card.DocLabel != "任务单号" || card.DocNo != firstTask.TaskNo ||
			card.WeightLabel != "毛重" || card.Reading != "30" || card.Gross != "30" || card.Tare != "—" || card.Net != "—" ||
			card.SourceLabel != "系统采集数据" || card.CapturedAt == "" {
			t.Fatalf("first weight card = %+v", card)
		}
		firstMedia := wecomMediaRows(t, f.db, firstRow.ID)
		requireWecomMediaKinds(t, firstMedia, "weight_card", "photo", "photo")
		requireWecomPhotoMediaMatches(t, firstMedia, 1, firstPhotos)
		if firstMedia[0].MediaID != "" || firstMedia[1].SentAt != nil {
			t.Fatalf("first media should still be pending: %+v", firstMedia)
		}

		// CorrectTask bumps the version but must not enqueue a notification.
		corrected := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tasks/"+itoa(first.TaskID)+"/corrections", f.api.encode(t, map[string]any{
			"requestId": f.req("correct"), "version": first.TaskVersion, "reason": "复核业务资料", "business": business,
		}), f.api.token)
		if corrected.TaskVersion != 2 {
			t.Fatalf("corrected version = %d, want 2", corrected.TaskVersion)
		}
		if len(rows(first.TaskID)) != 1 {
			t.Fatalf("CorrectTask must not enqueue notifications: %+v", rows(first.TaskID))
		}

		second := f.captureSecond(first.TaskID, corrected.TaskVersion, "10", business)
		if second.Status != "completed" || second.TicketID == 0 {
			t.Fatalf("second confirmation result = %+v", second)
		}
		completedTask := getTask(first.TaskID)
		ticket := getTicket(second.TicketID)
		var secondRecord weighing.WeighRecord
		for _, record := range completedTask.Records {
			if record.ID == second.RecordID {
				secondRecord = record
			}
		}
		secondPhotos := evidenceImageIDs(t, secondRecord.Evidence)
		if len(secondPhotos) != 2 {
			t.Fatalf("second captured photos = %v", secondPhotos)
		}
		for _, id := range secondPhotos {
			for _, firstID := range firstPhotos {
				if id == firstID {
					t.Fatalf("second capture reused first photo %q", id)
				}
			}
		}
		taskRows = rows(first.TaskID)
		if len(taskRows) != 2 {
			t.Fatalf("second confirmation events = %d: %+v", len(taskRows), taskRows)
		}
		secondRow := taskRows[1]
		if secondRow.EventType != "second_weigh" ||
			secondRow.EventKey != fmt.Sprintf("second:F001:%s:%d", completedTask.TaskNo, second.RecordID) ||
			secondRow.GroupKey != firstRow.GroupKey || secondRow.SiteCode != ticket.SiteCode ||
			secondRow.TaskID != first.TaskID || secondRow.TicketID != ticket.ID ||
			secondRow.TaskNo != completedTask.TaskNo || secondRow.TicketNo != ticket.TicketNo ||
			secondRow.Plate != plate || secondRow.Status != "pending" {
			t.Fatalf("second event row = %+v (task=%+v ticket=%+v)", secondRow, completedTask, ticket)
		}
		requireTimeNear(t, "second occurredAt", secondRow.OccurredAt, ticket.IssuedAt, 2*time.Millisecond)
		secondFact, secondKeys := decodeWecomFact(t, secondRow.Fact)
		requireWecomFactKeys(t, secondKeys, "weighCard", "ticket")
		if secondFact.Version != wecomnotify.FactVersion || secondFact.WeighCard == nil || secondFact.WeightCard != nil || secondFact.Ticket == nil || secondFact.Notice != nil {
			t.Fatalf("second fact = %+v", secondFact)
		}
		card = secondFact.WeighCard
		if card.StageCode != "second" || card.Stage != "回磅" || card.Business != "入厂卸货" ||
			card.Plate != plate || card.Material != "测量物料" || card.SourceLabel != "系统采集数据" ||
			card.DocLabel != "磅单号" || card.DocNo != ticket.TicketNo ||
			card.WeightLabel != "净重" || card.Reading != "20" || card.Gross != "30" || card.Tare != "10" || card.Net != "20" {
			t.Fatalf("second weight card = %+v", card)
		}
		if secondFact.Ticket.Template != "weighing-compact-v3" || secondFact.Ticket.Layers == 0 {
			t.Fatalf("second ticket sheet = %+v", secondFact.Ticket)
		}
		if secondFact.Ticket.Rows[0][0].Value != ticket.TicketNo {
			t.Fatalf("second ticket sheet doc no = %+v", secondFact.Ticket.Rows[0][0])
		}
		requireWecomSheetValue(t, secondFact.Ticket, "毛重（吨）", "30")
		requireWecomSheetValue(t, secondFact.Ticket, "皮重（吨）", "10")
		requireWecomSheetValue(t, secondFact.Ticket, "净重（吨）", "20")
		secondMedia := wecomMediaRows(t, f.db, secondRow.ID)
		requireWecomMediaKinds(t, secondMedia, "weight_card", "photo", "photo", "ticket")
		requireWecomPhotoMediaMatches(t, secondMedia, 1, secondPhotos)

		voided := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tickets/"+itoa(second.TicketID)+"/void", f.api.encode(t, map[string]any{
			"requestId": f.req("void"), "reason": "更正皮重读数",
		}), f.api.token)
		taskRows = rows(first.TaskID)
		if len(taskRows) != 3 {
			t.Fatalf("void events = %d: %+v", len(taskRows), taskRows)
		}
		voidRow := taskRows[2]
		if voidRow.EventType != "ticket_void" || voidRow.EventKey != fmt.Sprintf("ticket.void:%s:%s", ticket.SiteCode, ticket.TicketNo) ||
			voidRow.GroupKey != firstRow.GroupKey || voidRow.SiteCode != ticket.SiteCode ||
			voidRow.TaskID != first.TaskID || voidRow.TicketID != ticket.ID ||
			voidRow.TaskNo != completedTask.TaskNo || voidRow.TicketNo != ticket.TicketNo || voidRow.Plate != plate {
			t.Fatalf("void event row = %+v", voidRow)
		}
		voidFact, voidKeys := decodeWecomFact(t, voidRow.Fact)
		requireWecomFactKeys(t, voidKeys, "notice")
		if voidFact.Version != wecomnotify.FactVersion || voidFact.Notice == nil || voidFact.WeighCard != nil || voidFact.WeightCard != nil || voidFact.Ticket != nil {
			t.Fatalf("void fact = %+v", voidFact)
		}
		if voidFact.Notice.Template != "weighing-notice" || voidFact.Notice.WidthMM != 0 || voidFact.Notice.HeightMM != 0 ||
			voidFact.Notice.Title != "过磅单已作废" || strings.Join(voidFact.Notice.Marks, ",") != "系统自动通知,作废通知" {
			t.Fatalf("void notice = %+v", voidFact.Notice)
		}
		requireWecomSheetValue(t, voidFact.Notice, "磅单号", ticket.TicketNo)
		requireWecomSheetValue(t, voidFact.Notice, "作废原因", "更正皮重读数")
		requireWecomSheetValue(t, voidFact.Notice, "车牌", plate)
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, voidRow.ID), "notice")

		// Reweigh after void replaces the second record but emits no event of its own.
		f.api.device.weight("12")
		replacementSample := weighingData[weighing.Sample](t, f.api.router, "POST", "/api/weighing/samples", f.api.encode(t, map[string]any{
			"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken,
			"taskId": first.TaskID, "targetRecordId": second.RecordID, "business": business,
		}), f.api.token)
		reweighed := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tasks/"+itoa(first.TaskID)+"/reweighs", f.api.encode(t, map[string]any{
			"requestId": f.req("reweigh"), "version": voided.TaskVersion,
			"scaleCode": "WB01", "clientId": f.clientID, "sessionToken": f.session.SessionToken,
			"sampleId": replacementSample.ID, "targetRecordId": second.RecordID, "checks": f.checks,
			"sameLoadConfirmed": true, "otherBasisValid": true, "reason": "作废后重新称重",
		}), f.api.token)
		if reweighed.RecordID == 0 || reweighed.RecordID == second.RecordID {
			t.Fatalf("reweigh result = %+v", reweighed)
		}
		if len(rows(first.TaskID)) != 3 {
			t.Fatalf("Reweigh must not enqueue notifications: %+v", rows(first.TaskID))
		}

		reopened := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tickets/"+itoa(second.TicketID)+"/reopen", f.api.encode(t, map[string]any{
			"requestId": f.req("reopen"), "taskVersion": reweighed.TaskVersion,
			"reason": "按新重量重新出单", "business": ticket.Business.BusinessInput, "basisValid": true,
		}), f.api.token)
		if reopened.TicketID == 0 || reopened.TicketID == second.TicketID {
			t.Fatalf("reopen result = %+v", reopened)
		}
		newTicket := getTicket(reopened.TicketID)
		taskRows = rows(first.TaskID)
		if len(taskRows) != 4 {
			t.Fatalf("reopen events = %d: %+v", len(taskRows), taskRows)
		}
		reopenRow := taskRows[3]
		if reopenRow.EventType != "ticket_reopen" || reopenRow.EventKey != fmt.Sprintf("ticket.reopen:%s:%s", newTicket.SiteCode, newTicket.TicketNo) ||
			reopenRow.GroupKey != firstRow.GroupKey || reopenRow.SiteCode != newTicket.SiteCode ||
			reopenRow.TaskID != first.TaskID || reopenRow.TicketID != newTicket.ID ||
			reopenRow.TaskNo != completedTask.TaskNo || reopenRow.TicketNo != newTicket.TicketNo || reopenRow.Plate != plate {
			t.Fatalf("reopen event row = %+v (newTicket=%+v)", reopenRow, newTicket)
		}
		requireTimeNear(t, "reopen occurredAt", reopenRow.OccurredAt, newTicket.IssuedAt, 2*time.Millisecond)
		reopenFact, reopenKeys := decodeWecomFact(t, reopenRow.Fact)
		requireWecomFactKeys(t, reopenKeys, "ticket")
		if reopenFact.Version != wecomnotify.FactVersion || reopenFact.Ticket == nil || reopenFact.WeighCard != nil || reopenFact.WeightCard != nil || reopenFact.Notice != nil {
			t.Fatalf("reopen fact = %+v", reopenFact)
		}
		if reopenFact.Ticket.Rows[0][0].Value != newTicket.TicketNo {
			t.Fatalf("reopen ticket sheet = %+v", reopenFact.Ticket)
		}
		requireWecomSheetValue(t, reopenFact.Ticket, "毛重（吨）", "30")
		requireWecomSheetValue(t, reopenFact.Ticket, "皮重（吨）", "12")
		requireWecomSheetValue(t, reopenFact.Ticket, "净重（吨）", "18")
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, reopenRow.ID), "ticket")
	})

	t.Run("manual return sends weight card and ticket without photos", func(t *testing.T) {
		plate := "川B12345"
		business := f.api.business(t, plate, "inbound")
		first := f.captureFirst(plate, "inbound", "30", business)
		returnedAt := time.Now().UTC()
		manual := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tasks/"+itoa(first.TaskID)+"/manual-returns", f.api.encode(t, map[string]any{
			"requestId": f.req("manual-return"), "version": first.TaskVersion, "weight": "10",
			"returnedAt": returnedAt.Format(time.RFC3339Nano), "reason": "现场核对后补录",
		}), f.api.token)
		if manual.Status != "completed" || manual.RecordID == 0 || manual.TicketID == 0 {
			t.Fatalf("manual return result = %+v", manual)
		}
		task := getTask(first.TaskID)
		ticket := getTicket(manual.TicketID)
		taskRows := rows(first.TaskID)
		if len(taskRows) != 2 {
			t.Fatalf("manual return events = %d: %+v", len(taskRows), taskRows)
		}
		row := taskRows[1]
		if row.EventType != "second_weigh" || row.EventKey != fmt.Sprintf("second:F001:%s:%d", task.TaskNo, manual.RecordID) ||
			row.GroupKey != fmt.Sprintf("task:%d", first.TaskID) || row.SiteCode != ticket.SiteCode ||
			row.TaskID != first.TaskID || row.TicketID != ticket.ID ||
			row.TaskNo != task.TaskNo || row.TicketNo != ticket.TicketNo || row.Plate != plate {
			t.Fatalf("manual return event row = %+v", row)
		}
		fact, keys := decodeWecomFact(t, row.Fact)
		requireWecomFactKeys(t, keys, "weighCard", "ticket")
		if fact.Version != wecomnotify.FactVersion || fact.WeighCard == nil || fact.WeightCard != nil || fact.Ticket == nil || fact.Notice != nil {
			t.Fatalf("manual return fact = %+v", fact)
		}
		card := fact.WeighCard
		if card.StageCode != "second" || card.Stage != "回磅" || card.SourceLabel != "人工回录" ||
			card.DocLabel != "磅单号" || card.DocNo != ticket.TicketNo ||
			card.WeightLabel != "净重" || card.Reading != "20" || card.Gross != "30" || card.Tare != "10" || card.Net != "20" {
			t.Fatalf("manual return weight card = %+v", card)
		}
		if !containsString(fact.Ticket.Marks, "回磅人工补录") {
			t.Fatalf("manual return ticket marks = %v", fact.Ticket.Marks)
		}
		requireWecomSheetValue(t, fact.Ticket, "净重（吨）", "20")
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, row.ID), "weight_card", "ticket")
	})

	t.Run("manual supplement sends ticket issue", func(t *testing.T) {
		res := f.manualSupplement("川C12345", "outbound", "10", "30")
		task := getTask(res.TaskID)
		ticket := getTicket(res.TicketID)
		taskRows := rows(res.TaskID)
		if len(taskRows) != 1 {
			t.Fatalf("manual supplement events = %d: %+v", len(taskRows), taskRows)
		}
		row := taskRows[0]
		if row.EventType != "ticket_issue" || row.EventKey != fmt.Sprintf("ticket.issue:%s:%s", ticket.SiteCode, ticket.TicketNo) ||
			row.GroupKey != fmt.Sprintf("task:%d", res.TaskID) || row.SiteCode != ticket.SiteCode ||
			row.TaskID != res.TaskID || row.TicketID != ticket.ID ||
			row.TaskNo != task.TaskNo || row.TicketNo != ticket.TicketNo || row.Plate != "川C12345" {
			t.Fatalf("manual supplement event row = %+v", row)
		}
		requireTimeNear(t, "manual supplement occurredAt", row.OccurredAt, ticket.IssuedAt, 2*time.Millisecond)
		fact, keys := decodeWecomFact(t, row.Fact)
		requireWecomFactKeys(t, keys, "ticket")
		if fact.Ticket == nil || fact.WeighCard != nil || fact.WeightCard != nil || fact.Notice != nil {
			t.Fatalf("manual supplement fact = %+v", fact)
		}
		if !containsString(fact.Ticket.Marks, "人工补单") {
			t.Fatalf("manual supplement ticket marks = %v", fact.Ticket.Marks)
		}
		if fact.Ticket.Rows[0][0].Value != ticket.TicketNo {
			t.Fatalf("manual supplement ticket sheet doc no = %+v", fact.Ticket.Rows[0][0])
		}
		requireWecomSheetValue(t, fact.Ticket, "毛重（吨）", "30")
		requireWecomSheetValue(t, fact.Ticket, "皮重（吨）", "10")
		requireWecomSheetValue(t, fact.Ticket, "净重（吨）", "20")
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, row.ID), "ticket")
		var v5 int64
		if err := f.db.GORM.Table("wb_ticket_sync_change_v5").Where("ticket_id = ? AND change_type = 'issue'", ticket.ID).Count(&v5).Error; err != nil || v5 != 1 {
			t.Fatalf("manual supplement v5 sync rows = %d, err=%v", v5, err)
		}
	})

	t.Run("terminate sends notice with first weight", func(t *testing.T) {
		plate := "川D12345"
		business := f.api.business(t, plate, "inbound")
		first := f.captureFirst(plate, "inbound", "30", business)
		terminated := weighingData[weighing.CommandResult](t, f.api.router, "POST", "/api/weighing/tasks/"+itoa(first.TaskID)+"/termination", f.api.encode(t, map[string]any{
			"requestId": f.req("terminate"), "version": first.TaskVersion, "reason": "车辆不再回磅",
		}), f.api.token)
		if terminated.Status != "terminated" {
			t.Fatalf("terminate result = %+v", terminated)
		}
		task := getTask(first.TaskID)
		taskRows := rows(first.TaskID)
		if len(taskRows) != 2 {
			t.Fatalf("terminate events = %d: %+v", len(taskRows), taskRows)
		}
		row := taskRows[1]
		if row.EventType != "task_terminate" || row.EventKey != fmt.Sprintf("task.terminate:F001:%s", task.TaskNo) ||
			row.GroupKey != fmt.Sprintf("task:%d", first.TaskID) || row.SiteCode != "F001" ||
			row.TaskID != first.TaskID || row.TicketID != 0 ||
			row.TaskNo != task.TaskNo || row.TicketNo != "" || row.Plate != plate {
			t.Fatalf("terminate event row = %+v (task=%+v)", row, task)
		}
		if task.TerminatedAt == nil {
			t.Fatal("terminated task has no terminatedAt")
		}
		requireTimeNear(t, "terminate occurredAt", row.OccurredAt, *task.TerminatedAt, 2*time.Millisecond)
		fact, keys := decodeWecomFact(t, row.Fact)
		requireWecomFactKeys(t, keys, "notice")
		if fact.Version != wecomnotify.FactVersion || fact.Notice == nil || fact.WeighCard != nil || fact.WeightCard != nil || fact.Ticket != nil {
			t.Fatalf("terminate fact = %+v", fact)
		}
		if fact.Notice.Template != "weighing-notice" || fact.Notice.Title != "过磅任务已终止" ||
			strings.Join(fact.Notice.Marks, ",") != "系统自动通知,终止通知" {
			t.Fatalf("terminate notice = %+v", fact.Notice)
		}
		requireWecomSheetValue(t, fact.Notice, "任务单号", task.TaskNo)
		requireWecomSheetValue(t, fact.Notice, "首磅重量（吨）", "30")
		requireWecomSheetValue(t, fact.Notice, "终止原因", "车辆不再回磅")
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, row.ID), "notice")
	})

	t.Run("mobile first and second confirmations without photos", func(t *testing.T) {
		plate := "川E12345"
		business := f.api.business(t, plate, "outbound")
		materialID, _ := business["materialId"].(int64)
		partyID, _ := business["partyId"].(int64)
		if materialID == 0 || partyID == 0 {
			t.Fatalf("business ids = %+v", business)
		}
		repo := weighing.NewRepository(f.db.GORM)
		ctx := context.Background()
		event := audit.Event{Metadata: audit.Metadata{ActorID: 1}}
		firstAt := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
		secondAt := firstAt.Add(time.Hour)
		firstInput := weighing.MobileConfirmInput{
			ScaleCode: "WB01", ClientID: f.clientID, Reason: "手机称重测试",
			SessionToken: f.session.SessionToken, RequestID: f.req("mobile-first"), HandoffID: 9001,
			Business: weighing.BusinessInput{Plate: plate, Direction: "outbound", MaterialID: materialID, PartyID: partyID},
			Weight:   10000, WeighedAt: firstAt,
			Evidence:      weighing.JSON(`{"imageStatus":"complete","source":"mobile_scan"}`),
			PlateEvidence: weighing.JSON(`{"source":"manual","confirmedPlate":"川E12345"}`),
		}
		first, err := repo.ConfirmMobileFirst(ctx, firstInput, event)
		if err != nil {
			t.Fatalf("ConfirmMobileFirst: %v", err)
		}
		if first.TaskID == 0 || first.RecordID == 0 || first.TaskVersion != 1 {
			t.Fatalf("mobile first result = %+v", first)
		}
		firstTask := getTask(first.TaskID)
		taskRows := rows(first.TaskID)
		if len(taskRows) != 1 {
			t.Fatalf("mobile first events = %d: %+v", len(taskRows), taskRows)
		}
		firstRow := taskRows[0]
		if firstRow.EventType != "first_weigh" || firstRow.EventKey != fmt.Sprintf("first:F001:%s:%d", firstTask.TaskNo, first.RecordID) ||
			firstRow.GroupKey != fmt.Sprintf("task:%d", first.TaskID) || firstRow.SiteCode != "F001" ||
			firstRow.TaskID != first.TaskID || firstRow.TicketID != 0 ||
			firstRow.TaskNo != firstTask.TaskNo || firstRow.Plate != plate {
			t.Fatalf("mobile first event row = %+v", firstRow)
		}
		firstFact, firstKeys := decodeWecomFact(t, firstRow.Fact)
		requireWecomFactKeys(t, firstKeys, "weighCard")
		if firstFact.Version != wecomnotify.FactVersion || firstFact.WeighCard == nil || firstFact.WeightCard != nil || firstFact.Ticket != nil || firstFact.Notice != nil {
			t.Fatalf("mobile first fact = %+v", firstFact)
		}
		card := firstFact.WeighCard
		if card.StageCode != "first" || card.Stage != "首磅" || card.Business != "出厂装货" ||
			card.Plate != plate || card.Material != "测量物料" || card.PartyLabel != "收货方" ||
			card.DocLabel != "任务单号" || card.DocNo != firstTask.TaskNo ||
			card.WeightLabel != "皮重" || card.Reading != "10" || card.Gross != "—" ||
			card.Tare != "10" || card.Net != "—" || card.SourceLabel != "系统采集数据" {
			t.Fatalf("mobile first weight card = %+v", card)
		}
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, firstRow.ID), "weight_card")

		secondInput := weighing.MobileConfirmInput{
			ScaleCode: "WB01", ClientID: f.clientID, Reason: "手机称重测试",
			SessionToken: f.session.SessionToken, RequestID: f.req("mobile-second"), HandoffID: 9001,
			Weight: 32000, WeighedAt: secondAt,
			Evidence:      weighing.JSON(`{"imageStatus":"complete","source":"mobile_scan"}`),
			PlateEvidence: weighing.JSON(`{"source":"manual","confirmedPlate":"川E12345"}`),
		}
		second, err := repo.ConfirmMobileSecond(ctx, first.TaskID, secondInput, event)
		if err != nil {
			t.Fatalf("ConfirmMobileSecond: %v", err)
		}
		if second.TicketID == 0 || second.Status != "completed" {
			t.Fatalf("mobile second result = %+v", second)
		}
		completedTask := getTask(first.TaskID)
		ticket := getTicket(second.TicketID)
		if ticket.EntryType != "mobile_scan" {
			t.Fatalf("mobile ticket entry type = %q", ticket.EntryType)
		}
		taskRows = rows(first.TaskID)
		if len(taskRows) != 2 {
			t.Fatalf("mobile second events = %d: %+v", len(taskRows), taskRows)
		}
		secondRow := taskRows[1]
		if secondRow.EventType != "second_weigh" || secondRow.EventKey != fmt.Sprintf("second:F001:%s:%d", completedTask.TaskNo, second.RecordID) ||
			secondRow.GroupKey != firstRow.GroupKey || secondRow.SiteCode != ticket.SiteCode ||
			secondRow.TaskID != first.TaskID || secondRow.TicketID != ticket.ID ||
			secondRow.TaskNo != completedTask.TaskNo || secondRow.TicketNo != ticket.TicketNo || secondRow.Plate != plate {
			t.Fatalf("mobile second event row = %+v (task=%+v ticket=%+v)", secondRow, completedTask, ticket)
		}
		secondFact, secondKeys := decodeWecomFact(t, secondRow.Fact)
		requireWecomFactKeys(t, secondKeys, "weighCard", "ticket")
		if secondFact.Version != wecomnotify.FactVersion || secondFact.WeighCard == nil || secondFact.WeightCard != nil || secondFact.Ticket == nil || secondFact.Notice != nil {
			t.Fatalf("mobile second fact = %+v", secondFact)
		}
		card = secondFact.WeighCard
		if card.StageCode != "second" || card.Stage != "回磅" || card.Business != "出厂装货" ||
			card.Plate != plate || card.Material != "测量物料" || card.PartyLabel != "收货方" ||
			card.SourceLabel != "系统采集数据" || card.DocLabel != "磅单号" || card.DocNo != ticket.TicketNo ||
			card.WeightLabel != "净重" || card.Reading != "22" || card.Gross != "32" || card.Tare != "10" || card.Net != "22" {
			t.Fatalf("mobile second weight card = %+v", card)
		}
		requireWecomSheetValue(t, secondFact.Ticket, "毛重（吨）", "32")
		requireWecomSheetValue(t, secondFact.Ticket, "皮重（吨）", "10")
		requireWecomSheetValue(t, secondFact.Ticket, "净重（吨）", "22")
		requireWecomMediaKinds(t, wecomMediaRows(t, f.db, secondRow.ID), "weight_card", "ticket")
	})
}

func TestPostgresWecomPhotoPolicyFiltersOutboxPhotos(t *testing.T) {
	f := newWecomFixture(t)
	var cameras []struct {
		ID   int64  `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	if err := f.db.GORM.Raw(`SELECT id, name FROM wb_camera WHERE deleted=0 ORDER BY id`).Scan(&cameras).Error; err != nil {
		t.Fatal(err)
	}
	if len(cameras) < 2 {
		t.Fatalf("capture cameras = %+v", cameras)
	}
	eventForTask := func(taskID int64) (wecomEventTestRow, []wecomMediaTestRow) {
		rows := wecomEventRows(t, f.db, "task_id = ?", taskID)
		if len(rows) != 1 {
			t.Fatalf("task %d events = %+v", taskID, rows)
		}
		return rows[0], wecomMediaRows(t, f.db, rows[0].ID)
	}
	setPolicy := func(mode string, ids []int64) {
		t.Helper()
		if ids == nil {
			ids = []int64{}
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.db.GORM.Exec(`UPDATE wb_wecom_bot_config SET photo_mode = ?, photo_camera_ids = ?::jsonb WHERE id = 1`, mode, string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	getTask := func(taskID int64) weighing.TaskDetail {
		return weighingData[weighing.TaskDetail](t, f.api.router, "GET", "/api/weighing/tasks/"+itoa(taskID), "", f.api.token)
	}

	// none: first weigh sends only the weight card, no camera photo.
	setPolicy(wecomnotify.PhotoModeNone, nil)
	business := f.api.business(t, "川H10001", "inbound")
	firstNone := f.captureFirst("川H10001", "inbound", "30", business)
	_, mediaNone := eventForTask(firstNone.TaskID)
	requireWecomMediaKinds(t, mediaNone, "weight_card")

	// selected: only the chosen camera's photo is attached to the event.
	setPolicy(wecomnotify.PhotoModeSelected, []int64{cameras[1].ID})
	business = f.api.business(t, "川H10002", "inbound")
	firstSelected := f.captureFirst("川H10002", "inbound", "31", business)
	_, mediaSelected := eventForTask(firstSelected.TaskID)
	requireWecomMediaKinds(t, mediaSelected, "weight_card", "photo")
	if mediaSelected[1].CameraName != cameras[1].Name || mediaSelected[1].Source != "server" {
		t.Fatalf("selected photo media = %+v, want camera %q", mediaSelected[1], cameras[1].Name)
	}
	selectedTask := getTask(firstSelected.TaskID)
	if got := evidenceImageIDs(t, selectedTask.Records[0].Evidence); len(got) != 2 {
		t.Fatalf("sample evidence should still contain all captured photos: %v", got)
	}

	// all: both captured photos are sent as before.
	setPolicy(wecomnotify.PhotoModeAll, []int64{cameras[0].ID})
	business = f.api.business(t, "川H10003", "inbound")
	firstAll := f.captureFirst("川H10003", "inbound", "32", business)
	_, mediaAll := eventForTask(firstAll.TaskID)
	requireWecomMediaKinds(t, mediaAll, "weight_card", "photo", "photo")

	// View exposes the active camera choices for the bot configuration page.
	cameraService := camera.NewServiceWithDefaults(camera.NewRepository(f.db.GORM), t.TempDir())
	service := wecomnotify.NewService(wecomnotify.NewRepository(f.db.GORM), make([]byte, 32), cameraService, nil)
	view, err := service.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if view.PhotoMode != wecomnotify.PhotoModeAll || len(view.PhotoCameras) != len(cameras) {
		t.Fatalf("photo config view = %+v", view)
	}
}

func TestPostgresWecomNotifyRepositoryQueueAndGroupOrder(t *testing.T) {
	f := newWecomFixture(t)
	repo := wecomnotify.NewRepository(f.db.GORM)
	ctx := context.Background()
	plate := "川F12345"
	business := f.api.business(t, plate, "inbound")
	first := f.captureFirst(plate, "inbound", "30", business)
	second := f.captureSecond(first.TaskID, first.TaskVersion, "10", business)
	if second.TicketID == 0 {
		t.Fatalf("second confirmation result = %+v", second)
	}
	events := wecomEventRows(t, f.db, "task_id = ?", first.TaskID)
	if len(events) != 2 || events[0].GroupKey != events[1].GroupKey {
		t.Fatalf("events = %+v", events)
	}

	// Both events are due; group serialization returns only the earliest one.
	if err := f.db.GORM.Exec(`UPDATE wb_wecom_notify_event SET next_attempt_at = CURRENT_TIMESTAMP - INTERVAL '1 minute' WHERE task_id = ?`, first.TaskID).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err := repo.ClaimEvents(ctx, "worker-a", time.Now().UTC(), time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != events[0].ID || claimed[0].Status != "sending" || claimed[0].LockedBy != "worker-a" {
		t.Fatalf("first claim = %+v", claimed)
	}
	// Leased event cannot be claimed again before lock expiry.
	if again, err := repo.ClaimEvents(ctx, "worker-b", time.Now().UTC(), time.Minute, 10); err != nil || len(again) != 0 {
		t.Fatalf("claim while locked = %+v err=%v", again, err)
	}

	media, err := repo.LoadMedia(ctx, events[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	requireWecomMediaKinds(t, mediaRowsFromModel(media), "weight_card", "photo", "photo")
	uploadedAt := time.Now().UTC()
	if err := repo.SaveMediaUpload(ctx, media[0].ID, "card.png", "image/png", 100, 10, 20, strings.Repeat("a", 64), "media-1", "bot-1", uploadedAt); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveMediaSent(ctx, media[0].ID, "chat-1", uploadedAt); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveMediaError(ctx, media[1].ID, "temporary failure"); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReleaseEvent(ctx, events[0].ID, "worker-a", time.Now().UTC().Add(30*time.Second), "temporary failure", true); err != nil {
		t.Fatal(err)
	}
	reloaded := wecomMediaRows(t, f.db, events[0].ID)
	if reloaded[0].MediaID != "media-1" || reloaded[0].BotID != "bot-1" || reloaded[0].SentAt == nil || reloaded[0].ChatID != "chat-1" {
		t.Fatalf("uploaded/sent media = %+v", reloaded[0])
	}
	if reloaded[1].LastError != "temporary failure" || reloaded[2].LastError != "" {
		t.Fatalf("media errors = %+v", reloaded)
	}
	released := wecomEventRows(t, f.db, "id = ?", events[0].ID)[0]
	if released.Status != "pending" || released.Attempts != 1 || released.LockedBy != "" || released.LastError != "temporary failure" {
		t.Fatalf("released event = %+v", released)
	}

	// Complete after re-claiming, then the next event in the group becomes claimable.
	if err := f.db.GORM.Exec(`UPDATE wb_wecom_notify_event SET next_attempt_at = CURRENT_TIMESTAMP - INTERVAL '1 minute' WHERE id = ?`, events[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err = repo.ClaimEvents(ctx, "worker-a", time.Now().UTC(), time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != events[0].ID {
		t.Fatalf("reclaim = %+v err=%v", claimed, err)
	}
	if err := repo.CompleteEvent(ctx, events[0].ID, "worker-a", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	claimed, err = repo.ClaimEvents(ctx, "worker-a", time.Now().UTC(), time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != events[1].ID {
		t.Fatalf("second group claim = %+v err=%v", claimed, err)
	}
	if err := repo.FailEvent(ctx, events[1].ID, "worker-a", "invalid media"); err != nil {
		t.Fatal(err)
	}
	failed := wecomEventRows(t, f.db, "id = ?", events[1].ID)[0]
	if failed.Status != "failed" || failed.LastError != "invalid media" || failed.LockedBy != "" {
		t.Fatalf("failed event = %+v", failed)
	}

	stats, err := repo.SentStats(ctx, "chat-1", time.Now().UTC())
	if err != nil || stats.MinuteCount != 1 || stats.HourCount != 1 || stats.OldestMinute == nil || stats.OldestHour == nil {
		t.Fatalf("sent stats = %+v err=%v", stats, err)
	}
	queue, err := repo.QueueStats(ctx)
	if err != nil || queue.Sent != 1 || queue.Failed != 1 {
		t.Fatalf("queue stats = %+v err=%v", queue, err)
	}

	// Chat hints upsert by chat id; newer message time wins and order is newest first.
	later := time.Now().UTC().Truncate(time.Microsecond)
	earlier := later.Add(-time.Hour)
	if err := repo.RecordChatHint(ctx, wecomnotify.ChatHint{ChatID: "chat-b", ChatType: "group", LastSender: "u1", LastMessageAt: later}); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordChatHint(ctx, wecomnotify.ChatHint{ChatID: "chat-a", ChatType: "single", LastSender: "u2", LastMessageAt: earlier}); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordChatHint(ctx, wecomnotify.ChatHint{ChatID: "chat-a", ChatType: "group", LastSender: "u3", LastMessageAt: earlier.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	hints, err := repo.ListChatHints(ctx, 10)
	if err != nil || len(hints) != 2 || hints[0].ChatID != "chat-b" || hints[1].ChatID != "chat-a" {
		t.Fatalf("chat hints = %+v err=%v", hints, err)
	}
	if hints[1].LastSender != "u3" || hints[1].ChatType != "group" || !hints[1].LastMessageAt.Equal(earlier) {
		t.Fatalf("upserted chat hint = %+v", hints[1])
	}
	hints, err = repo.ListChatHints(ctx, 10)
	if err != nil || hints[1].LastSender != "u3" || hints[1].ChatType != "group" || !hints[1].LastMessageAt.Equal(earlier) {
		t.Fatalf("chat hint after repeat update = %+v err=%v", hints, err)
	}
}

func mediaRowsFromModel(media []wecomnotify.Media) []wecomMediaTestRow {
	rows := make([]wecomMediaTestRow, len(media))
	for i, item := range media {
		rows[i] = wecomMediaTestRow{ID: item.ID, EventID: item.EventID, Position: item.Position, Kind: item.Kind}
	}
	return rows
}

func TestPostgresWecomBotHTTPConfigEncryptionAndAudit(t *testing.T) {
	db := openTemporaryDatabase(t, startBusinessPostgres(t).dsn)
	t.Cleanup(func() { _ = db.Close() })
	deps := testDependencies(t, db, t.TempDir())
	t.Cleanup(deps.Notification.Close)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	repo := wecomnotify.NewRepository(db.GORM)
	service := wecomnotify.NewService(repo, key, nil, nil)
	deps.WeComNotify = service
	router, err := app.Build(testAPIConfig(), db, deps)
	if err != nil {
		t.Fatal(err)
	}
	token := loginAdmin(t, router)
	path := "/api/weighing/wecom-bot"
	secretValue := "wecom-secret-plaintext-123456"

	type envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	call := func(method, body, auth string) (*httptest.ResponseRecorder, envelope) {
		t.Helper()
		resp := serveJSON(router, method, path, body, auth)
		var env envelope
		if err := json.Unmarshal(resp.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode %s %s: %v body=%s", method, path, err, resp.Body.String())
		}
		return resp, env
	}

	_, env := call("GET", "", token)
	if env.Code != 200 {
		t.Fatalf("initial GET = %+v", env)
	}
	var view wecomnotify.BotConfigView
	if err := json.Unmarshal(env.Data, &view); err != nil {
		t.Fatal(err)
	}
	placeholders := map[string]wecomnotify.TextPlaceholder{}
	for _, item := range view.TextPlaceholders {
		placeholders[item.Key] = item
	}
	if view.Enabled || view.Version != 1 || !view.KeyConfigured || view.SecretConfigured || view.WeightNotifyFormat != "image" ||
		view.TextTemplate != "detailed" || view.TextCustomTemplate != "" || view.TextCustomDefault != wecomnotify.DefaultCustomTextTemplate || view.PhotoMode != "all" || len(view.PhotoCameraIDs) != 0 || len(view.PhotoCameras) != 0 || view.Connection.State != "disabled" ||
		len(view.TextPlaceholders) == 0 || placeholders["plate"].Label == "" || placeholders["plate"].Sample != "晋A12345" {
		t.Fatalf("initial view = %+v", view)
	}

	// Save disabled config with a Secret: encrypted in DB, never returned or audited.
	saveBody := fmt.Sprintf(`{"enabled":false,"botId":" bot-1 ","secretAction":"set","secret":%q,"chatId":" chat-1 ","displayName":" 汾池春 ","weightNotifyFormat":"text","textTemplate":"simple-material-party","textCustomTemplate":"{{plate}} 草稿","photoMode":"selected","photoCameraIds":[2,1,1],"version":1}`, secretValue)
	_, env = call("PUT", saveBody, token)
	if env.Code != 200 {
		t.Fatalf("save = %+v", env)
	}
	if strings.Contains(string(env.Data), secretValue) || strings.Contains(string(env.Data), "secret_ciphertext") {
		t.Fatalf("save response leaked secret material: %s", env.Data)
	}
	if err := json.Unmarshal(env.Data, &view); err != nil {
		t.Fatal(err)
	}
	if view.Version != 2 || !view.SecretConfigured || view.SecretMasked == "" || view.BotID != "bot-1" || view.ChatID != "chat-1" ||
		view.DisplayName != "汾池春" || view.WeightNotifyFormat != "text" || view.TextTemplate != "simple-material-party" ||
		view.TextCustomTemplate != "{{plate}} 草稿" || view.PhotoMode != "selected" ||
		len(view.PhotoCameraIDs) != 2 || view.PhotoCameraIDs[0] != 1 || view.PhotoCameraIDs[1] != 2 {
		t.Fatalf("saved view = %+v", view)
	}
	cfg, err := repo.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WeightNotifyFormat != "text" || cfg.TextTemplate != "simple-material-party" || cfg.TextCustomTemplate != "{{plate}} 草稿" ||
		cfg.PhotoMode != "selected" || len(cfg.PhotoCameraIDs) != 2 {
		t.Fatalf("stored notify/photo config = %+v", cfg)
	}
	if cfg.SecretCiphertext == "" || cfg.SecretCiphertext == secretValue || strings.Contains(cfg.SecretCiphertext, secretValue) {
		t.Fatalf("stored ciphertext is unsafe: %q", cfg.SecretCiphertext)
	}
	decrypted, err := wecomnotify.DecryptSecret(key, cfg.SecretCiphertext)
	if err != nil || decrypted != secretValue {
		t.Fatalf("stored secret decrypt = %q, %v", decrypted, err)
	}

	// Invalid notification format is rejected without changing the version.
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"voice","version":2}`), token)
	if env.Code != 400 || env.Message != wecomnotify.ErrInvalid.Error() {
		t.Fatalf("invalid format save = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","textTemplate":"weird","version":2}`), token)
	if env.Code != 400 || env.Message != wecomnotify.ErrInvalid.Error() {
		t.Fatalf("invalid text template save = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","textTemplate":"custom","textCustomTemplate":" ","version":2}`), token)
	if env.Code != 400 || !strings.Contains(env.Message, "请填写自定义文字模板") {
		t.Fatalf("empty custom text template save = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","textTemplate":"custom","textCustomTemplate":"{{missing}}","version":2}`), token)
	if env.Code != 400 || !strings.Contains(env.Message, "未知占位符：{{missing}}") {
		t.Fatalf("invalid custom text template save = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","photoMode":"bad","version":2}`), token)
	if env.Code != 400 || env.Message != wecomnotify.ErrInvalid.Error() {
		t.Fatalf("invalid photo mode save = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","photoMode":"selected","photoCameraIds":[],"version":2}`), token)
	if env.Code != 400 || env.Message != wecomnotify.ErrInvalid.Error() {
		t.Fatalf("selected mode without cameras save = %+v", env)
	}
	// Optimistic version conflict is rejected.
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","version":1}`), token)
	if env.Code != 400 || env.Message != wecomnotify.ErrConflict.Error() {
		t.Fatalf("stale save = %+v", env)
	}

	// A custom template is stored and returned with its editable draft.
	wantCustom := "【{{stage}}】{{plate}}\n净重：{{net}}"
	_, env = call("PUT", `{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","textTemplate":"custom","textCustomTemplate":"【{{stage}}】{{plate}}\n净重：{{net}}","photoMode":"selected","photoCameraIds":[2,1],"version":2}`, token)
	if env.Code != 200 {
		t.Fatalf("custom save = %+v", env)
	}
	if err := json.Unmarshal(env.Data, &view); err != nil {
		t.Fatal(err)
	}
	if view.Version != 3 || view.TextTemplate != "custom" || view.TextCustomTemplate != wantCustom || len(view.TextPlaceholders) == 0 {
		t.Fatalf("custom view = %+v", view)
	}
	cfg, err = repo.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TextTemplate != "custom" || cfg.TextCustomTemplate != wantCustom {
		t.Fatalf("stored custom template = %+v", cfg)
	}

	// Operator role can view but cannot modify.
	assertEnvelopeCode(t, serveJSON(router, "POST", "/api/system/user", `{"username":"wecom-viewer","nickname":"企微只读","status":1}`, token), 200, 200, "success")
	if err := db.GORM.Exec("INSERT INTO sys_user_role (user_id,role_id) SELECT u.id,r.id FROM sys_user u,sys_role r WHERE u.username=? AND r.role_code='WEIGHING_OPERATOR'", "wecom-viewer").Error; err != nil {
		t.Fatal(err)
	}
	viewer := loginUser(t, router, "wecom-viewer", "admin123")
	_, env = call("GET", "", viewer)
	if env.Code != 200 {
		t.Fatalf("viewer GET = %+v", env)
	}
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"keep","chatId":"chat-1","displayName":"汾池春","version":3}`), viewer)
	if env.Code != 403 {
		t.Fatalf("viewer PUT = %+v", env)
	}

	// Text preview is readable by view permission and never sends a message.
	previewResp := serveJSON(router, "GET", path+"/preview?stage=second&format=text&textTemplate=simple", "", viewer)
	var previewEnv struct {
		Code    int                       `json:"code"`
		Message string                    `json:"message"`
		Data    wecomnotify.PreviewResult `json:"data"`
	}
	if err := json.Unmarshal(previewResp.Body.Bytes(), &previewEnv); err != nil || previewEnv.Code != 200 {
		t.Fatalf("preview = %+v err=%v body=%s", previewEnv, err, previewResp.Body.String())
	}
	if previewEnv.Data.Format != "text" || previewEnv.Data.Stage != "second" || previewEnv.Data.TextTemplate != "simple" ||
		previewEnv.Data.Text != "**晋A12345** 回磅完成，**回磅重量（皮重） 12.5 吨**，**净重 17 吨**。" {
		t.Fatalf("preview data = %+v", previewEnv.Data)
	}
	assertEnvelopeCode(t, serveJSON(router, "GET", path+"/preview?stage=second&format=text&textTemplate=bad", "", viewer), 200, 400, wecomnotify.ErrInvalid.Error())

	// POST preview renders an unsaved custom template and validates its placeholders.
	previewResp = serveJSON(router, "POST", path+"/preview", `{"stage":"second","format":"text","textTemplate":"custom","textCustomTemplate":"【{{stage}}】{{plate}} 净重 {{net}}"}`, viewer)
	if err := json.Unmarshal(previewResp.Body.Bytes(), &previewEnv); err != nil || previewEnv.Code != 200 {
		t.Fatalf("custom preview = %+v err=%v body=%s", previewEnv, err, previewResp.Body.String())
	}
	if previewEnv.Data.Format != "text" || previewEnv.Data.Stage != "second" || previewEnv.Data.TextTemplate != "custom" ||
		previewEnv.Data.Text != "【回磅】晋A12345 净重 17 吨" {
		t.Fatalf("custom preview data = %+v", previewEnv.Data)
	}
	invalidPreview := serveJSON(router, "POST", path+"/preview", `{"stage":"second","format":"text","textTemplate":"custom","textCustomTemplate":"{{missing}}"}`, viewer)
	if err := json.Unmarshal(invalidPreview.Body.Bytes(), &previewEnv); err != nil || previewEnv.Code != 400 ||
		!strings.Contains(previewEnv.Message, "未知占位符：{{missing}}") {
		t.Fatalf("invalid custom preview = %+v err=%v body=%s", previewEnv, err, invalidPreview.Body.String())
	}
	assertEnvelopeCode(t, serveJSON(router, "POST", path+"/preview", `{"stage":"second","format":"image","textTemplate":"custom","textCustomTemplate":"{{missing}}"}`, viewer), 200, 200, "success")

	// Test send requires a connected bot while reconnect on disabled config is idempotent.
	testResp := serveJSON(router, "POST", path+"/test", `{}`, token)
	var testEnv envelope
	if err := json.Unmarshal(testResp.Body.Bytes(), &testEnv); err != nil || testEnv.Code != 400 || testEnv.Message != wecomnotify.ErrNotReady.Error() {
		t.Fatalf("test send while disabled = %+v err=%v body=%s", testEnv, err, testResp.Body.String())
	}
	reconnectResp := serveJSON(router, "POST", path+"/reconnect", `{}`, token)
	var reconnectEnv envelope
	if err := json.Unmarshal(reconnectResp.Body.Bytes(), &reconnectEnv); err != nil || reconnectEnv.Code != 200 {
		t.Fatalf("reconnect = %+v err=%v body=%s", reconnectEnv, err, reconnectResp.Body.String())
	}

	// Chat hints are returned to the admin page for selection.
	if err := repo.RecordChatHint(context.Background(), wecomnotify.ChatHint{ChatID: "chat-1", ChatType: "group", LastSender: "op", LastMessageAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	_, env = call("GET", "", token)
	if env.Code != 200 {
		t.Fatalf("GET with hints = %+v", env)
	}
	if err := json.Unmarshal(env.Data, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.ChatHints) != 1 || view.ChatHints[0].ChatID != "chat-1" {
		t.Fatalf("chat hints view = %+v", view)
	}
	// Test-send accepts an optional chatId override, validates the body and
	// stays unavailable while the bot is disabled; operators cannot test-send.
	testResp = serveJSON(router, "POST", path+"/test", `{"chatId":"chat-1"}`, token)
	if err := json.Unmarshal(testResp.Body.Bytes(), &testEnv); err != nil || testEnv.Code != 400 || testEnv.Message != wecomnotify.ErrNotReady.Error() {
		t.Fatalf("test send explicit chat while disabled = %+v err=%v body=%s", testEnv, err, testResp.Body.String())
	}
	testResp = serveJSON(router, "POST", path+"/test", `{"chatId":`, token)
	if err := json.Unmarshal(testResp.Body.Bytes(), &testEnv); err != nil || testEnv.Code != 400 || testEnv.Message != wecomnotify.ErrInvalid.Error() {
		t.Fatalf("test send malformed body = %+v err=%v body=%s", testEnv, err, testResp.Body.String())
	}
	assertEnvelopeCode(t, serveJSON(router, "POST", path+"/test", `{"chatId":"chat-1"}`, viewer), 403, 403, "无权执行此操作")
	// Clear the Secret; explicit empty ciphertext is stored.
	_, env = call("PUT", fmt.Sprintf(`{"enabled":false,"botId":"bot-1","secretAction":"clear","chatId":"chat-1","displayName":"汾池春","weightNotifyFormat":"text","textTemplate":"detailed","photoMode":"none","photoCameraIds":[1,2],"version":%d}`, view.Version), token)
	if env.Code != 200 {
		t.Fatalf("clear = %+v", env)
	}
	if strings.Contains(string(env.Data), secretValue) {
		t.Fatal("clear response leaked old secret")
	}
	if err := json.Unmarshal(env.Data, &view); err != nil {
		t.Fatal(err)
	}
	if view.SecretConfigured || view.SecretMasked != "" || view.Version != 4 || view.WeightNotifyFormat != "text" ||
		view.TextTemplate != "detailed" || view.PhotoMode != "none" || len(view.PhotoCameraIDs) != 2 {
		t.Fatalf("cleared view = %+v", view)
	}
	cfg, err = repo.LoadConfig(context.Background())
	if err != nil || cfg.SecretCiphertext != "" {
		t.Fatalf("cleared config = %+v err=%v", cfg, err)
	}

	// A service without the local key cannot save a new Secret.
	noKey := wecomnotify.NewService(repo, nil, nil, nil)
	if _, err := noKey.SaveConfig(context.Background(), wecomnotify.BotConfigInput{
		Enabled: false, BotID: "bot-1", SecretAction: "set", Secret: "new-secret", ChatID: "chat-1", DisplayName: "汾池春", Version: 4,
	}, audit.Event{}); !errors.Is(err, wecomnotify.ErrKeyMissing) {
		t.Fatalf("save without key err = %v", err)
	}

	// Database constraints reject empty, blank and oversized custom templates.
	for name, value := range map[string]string{"empty": "", "blank": "  ", "oversized": strings.Repeat("长", 2001)} {
		if err := db.GORM.Exec("UPDATE wb_wecom_bot_config SET text_template = 'custom', text_template_custom = ? WHERE id = 1", value).Error; err == nil {
			t.Fatalf("database accepted invalid custom template: %s", name)
		}
	}

	var saves, reconnects int64
	if err := db.GORM.Table("sys_oper_log").Where("module_name = 'weighing.wecom.bot' AND operation_type = 'wecom-bot.save'").Count(&saves).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.GORM.Table("sys_oper_log").Where("module_name = 'weighing.wecom.bot' AND operation_type = 'wecom-bot.reconnect'").Count(&reconnects).Error; err != nil {
		t.Fatal(err)
	}
	if saves != 3 || reconnects != 1 {
		t.Fatalf("audit counts saves=%d reconnects=%d", saves, reconnects)
	}
}
