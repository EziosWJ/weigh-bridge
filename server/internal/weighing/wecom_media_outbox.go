package weighing

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	p "github.com/EziosWJ/weighbridge/server/internal/agentproto"
	"github.com/EziosWJ/weighbridge/server/internal/wecomnotify"
	"gorm.io/gorm"
)

// wecomMediaFact is the immutable snapshot captured when the business command
// commits. The factory-local notification worker renders it on demand, so
// retries keep identical pixels.
type wecomMediaFact struct {
	Version   int                    `json:"version"`
	WeighCard *wecomnotify.WeighCard `json:"weighCard,omitempty"`
	Ticket    *PrintSheet            `json:"ticket,omitempty"`
	Notice    *PrintSheet            `json:"notice,omitempty"`
}

type wecomMediaEvent struct {
	EventKey   string
	EventType  string
	GroupKey   string
	SiteCode   string
	TaskID     int64
	TicketID   *int64
	TaskNo     string
	TicketNo   string
	Plate      string
	OccurredAt time.Time
}

type wecomMediaItem struct {
	Position    int
	Kind        string
	ImageID     string
	View        string
	Source      string
	CameraName  string
	FileName    string
	ContentType string
	SizeBytes   int64
	Width       int
	Height      int
	SHA256      string
}

func wecomTaskGroupKey(taskID int64) string { return fmt.Sprintf("task:%d", taskID) }

func wecomFirstEventKey(siteCode, taskNo string, recordID int64) string {
	return fmt.Sprintf("first:%s:%s:%d", siteCode, taskNo, recordID)
}

func wecomSecondEventKey(siteCode, taskNo string, recordID int64) string {
	return fmt.Sprintf("second:%s:%s:%d", siteCode, taskNo, recordID)
}

func wecomTicketEventKey(prefix, siteCode, ticketNo string) string {
	return fmt.Sprintf("%s:%s:%s", prefix, siteCode, ticketNo)
}

func wecomTerminateEventKey(siteCode, taskNo string) string {
	return fmt.Sprintf("task.terminate:%s:%s", siteCode, taskNo)
}

func nullableID(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// insertWecomMediaEvent writes the event and its ordered media in the same
// transaction as the business command. Duplicate event keys are ignored
// idempotently.
func insertWecomMediaEvent(tx *gorm.DB, event wecomMediaEvent, fact wecomMediaFact, media []wecomMediaItem) error {
	if fact.Version == 0 {
		fact.Version = wecomnotify.FactVersion
	}
	data, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if event.OccurredAt.IsZero() {
		event.OccurredAt = now
	}
	event.OccurredAt = event.OccurredAt.UTC()
	var id int64
	if err := tx.Raw(`INSERT INTO wb_wecom_notify_event
		(event_key, event_type, group_key, site_code, task_id, ticket_id, task_no, ticket_no, plate,
		 occurred_at, fact, status, attempts, next_attempt_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, 'pending', 0, ?, ?, ?)
		ON CONFLICT (event_key) DO NOTHING
		RETURNING id`,
		event.EventKey, event.EventType, event.GroupKey, event.SiteCode, event.TaskID,
		nullableID(event.TicketID), event.TaskNo, event.TicketNo, event.Plate,
		event.OccurredAt, string(data), now, now, now).Scan(&id).Error; err != nil {
		return err
	}
	if id == 0 {
		return nil
	}
	for _, item := range media {
		if err := tx.Exec(`INSERT INTO wb_wecom_notify_media
			(event_id, position, kind, image_id, view, source, camera_name, file_name,
			 content_type, size_bytes, width, height, sha256, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, item.Position, item.Kind, item.ImageID, item.View, item.Source, item.CameraName,
			item.FileName, item.ContentType, item.SizeBytes, item.Width, item.Height, item.SHA256,
			now, now).Error; err != nil {
			return err
		}
	}
	return nil
}

func printFieldOrDash(label, value string) PrintField {
	if strings.TrimSpace(value) == "" {
		value = "—"
	}
	return PrintField{Label: label, Value: value}
}

func weighingTimeText(at time.Time) string {
	if at.IsZero() {
		return "—"
	}
	return at.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05")
}

func weighingDirectionText(direction string) string {
	if direction == "outbound" {
		return "出厂装货"
	}
	return "入厂卸货"
}

func weighingPartyLabel(direction string) string {
	if direction == "outbound" {
		return "收货方"
	}
	return "供货方"
}

func weighingMaterialText(business BusinessInfo) string {
	material := strings.TrimSpace(business.MaterialName)
	if business.MaterialSpec != "" {
		if material != "" {
			material += " / " + business.MaterialSpec
		} else {
			material = business.MaterialSpec
		}
	}
	return material
}

// buildWeighingWeightCard builds the structured snapshot for a single
// weighing notification card. It is based on the captured record, never on an
// instrument photo; presentation belongs to the card renderer.
func buildWeighingWeightCard(task Task, record WeighRecord, ticket *TicketView, eventType string) *wecomnotify.WeighCard {
	stageCode, stage := "first", "首磅"
	if eventType == wecomnotify.EventSecondWeigh {
		stageCode, stage = "second", "回磅"
	}
	sourceLabel := "系统采集数据"
	if record.Source == "manual" {
		sourceLabel = "人工回录"
	}
	business := task.Business
	if ticket != nil {
		business = ticket.Business
	}
	docLabel, docNo := "任务单号", task.TaskNo
	if ticket != nil && strings.TrimSpace(ticket.TicketNo) != "" {
		docLabel, docNo = "磅单号", ticket.TicketNo
	}
	gross, tare, net := "—", "—", "—"
	netBeforeAdjustment := ""
	adjustmentLabel, adjustment, adjustmentDetail := "", "", ""
	stageKind := strings.TrimSpace(record.Kind)
	if stageKind == "" {
		stageKind = weighingKind(business.Direction, stageCode)
	}
	stageWeightLabel, stageWeight := "毛重", record.Weight.String()
	if stageKind != "gross" {
		stageWeightLabel = "皮重"
	}
	weightLabel, reading := "毛重", record.Weight.String()
	if eventType == wecomnotify.EventSecondWeigh {
		weightLabel = "净重"
		if ticket != nil {
			gross, tare, net = ticket.FinalGross.String(), ticket.FinalTare.String(), ticket.FinalNet.String()
			netBeforeAdjustment = (ticket.FinalGross - ticket.FinalTare).String()
			reading = net
			adjustmentLabel, adjustment, adjustmentDetail = netAdjustmentDisplay(*ticket)
		} else {
			reading = "—"
		}
	} else if stageKind == "gross" {
		gross = record.Weight.String()
		weightLabel = "毛重"
	} else {
		tare = record.Weight.String()
		weightLabel = "皮重"
	}
	card := &wecomnotify.WeighCard{
		StageCode:           stageCode,
		Stage:               stage,
		Business:            weighingDirectionText(business.Direction),
		Plate:               business.Plate,
		Material:            weighingMaterialText(business),
		MaterialName:        strings.TrimSpace(business.MaterialName),
		PartyLabel:          weighingPartyLabel(business.Direction),
		PartyName:           business.PartyName,
		DocLabel:            docLabel,
		DocNo:               docNo,
		WeightLabel:         weightLabel,
		Reading:             reading,
		StageWeightLabel:    stageWeightLabel,
		StageWeight:         stageWeight,
		Gross:               gross,
		Tare:                tare,
		NetBeforeAdjustment: netBeforeAdjustment,
		AdjustmentLabel:     adjustmentLabel,
		Adjustment:          adjustment,
		AdjustmentDetail:    adjustmentDetail,
		Net:                 net,
		CapturedAt:          weighingTimeText(record.CapturedAt),
		SourceLabel:         sourceLabel,
		TaskNo:              strings.TrimSpace(task.TaskNo),
		Operator:            strings.TrimSpace(record.ActorName),
	}
	if ticket != nil {
		if issuer := strings.TrimSpace(ticket.IssuerName); issuer != "" {
			card.Operator = issuer
		}
		card.TicketNo = strings.TrimSpace(ticket.TicketNo)
		card.Title = printSheetTitle(ticket.TicketTitle)
		card.FirstWeighedAt = ticketRecordTime(*ticket, ticket.FirstRecordID)
		card.SecondWeighedAt = ticketRecordTime(*ticket, ticket.SecondRecordID)
		return card
	}
	if eventType == wecomnotify.EventFirstWeigh {
		confirmedAt := record.ConfirmedAt
		if confirmedAt.IsZero() {
			confirmedAt = record.CapturedAt
		}
		card.FirstWeighedAt = weighingTimeText(confirmedAt)
	}
	return card
}

func buildTicketPrintSheet(ticket Ticket) *PrintSheet {
	return compactPrintSheet(ticketView(ticket), ticket.TicketTitle)
}

func noticeSheet(title string, marks []string, fields []PrintField) *PrintSheet {
	rows := make([][]PrintField, 0, len(fields))
	for _, field := range fields {
		rows = append(rows, []PrintField{field})
	}
	return &PrintSheet{Template: "weighing-notice", WidthMM: 0, HeightMM: 0, Layers: 1, Title: title, Marks: marks, Rows: rows}
}

func buildVoidNotice(ticket Ticket, actor string) *PrintSheet {
	view := ticketView(ticket)
	party := ticket.Business.PartyName
	return noticeSheet("过磅单已作废", []string{"系统自动通知", "作废通知"}, []PrintField{
		printFieldOrDash("磅单号", ticket.TicketNo),
		printFieldOrDash("车牌", ticket.Business.Plate),
		printFieldOrDash("业务", weighingDirectionText(ticket.Business.Direction)),
		printFieldOrDash(weighingPartyLabel(ticket.Business.Direction), party),
		printFieldOrDash("物料", weighingMaterialText(ticket.Business)),
		printFieldOrDash("净重（吨）", view.FinalNet.String()),
		printFieldOrDash("作废时间", weighingTimeTextPtr(ticket.VoidedAt)),
		printFieldOrDash("操作员", actor),
		printFieldOrDash("作废原因", ticket.VoidReason),
		printFieldOrDash("提示", "该磅单已作废，原磅单不再作为有效凭证。"),
	})
}

func buildTerminateNotice(task Task, first *WeighRecord, actor string) *PrintSheet {
	fields := []PrintField{
		printFieldOrDash("任务单号", task.TaskNo),
		printFieldOrDash("车牌", task.Plate),
		printFieldOrDash("业务", weighingDirectionText(task.Business.Direction)),
		printFieldOrDash(weighingPartyLabel(task.Business.Direction), task.Business.PartyName),
		printFieldOrDash("物料", weighingMaterialText(task.Business)),
	}
	if first != nil {
		fields = append(fields, printFieldOrDash("首磅重量（吨）", first.Weight.String()))
	}
	fields = append(fields,
		printFieldOrDash("终止时间", weighingTimeTextPtr(task.TerminatedAt)),
		printFieldOrDash("操作员", actor),
		printFieldOrDash("终止原因", task.TerminateReason),
		printFieldOrDash("提示", "该任务已终止，不会生成正式磅单。"),
	)
	return noticeSheet("过磅任务已终止", []string{"系统自动通知", "终止通知"}, fields)
}

func weighingTimeTextPtr(at *time.Time) string {
	if at == nil {
		return "—"
	}
	return weighingTimeText(*at)
}

func evidenceImageView(image p.Image) string {
	view := strings.ToLower(strings.TrimSpace(image.View))
	if view == "front" || view == "rear" {
		return view
	}
	lower := strings.ToLower(image.ID)
	if strings.Contains(lower, "_front.") || strings.HasSuffix(lower, "_front") {
		return "front"
	}
	if strings.Contains(lower, "_rear.") || strings.HasSuffix(lower, "_rear") {
		return "rear"
	}
	return ""
}

// evidencePhotos extracts captured camera photos from a record evidence
// snapshot. Non-captured or invalid references are skipped; photos are ordered
// front, rear, then original order.
func evidencePhotos(raw JSON) []p.Image {
	if len(raw) == 0 {
		return nil
	}
	var evidence struct {
		Images []p.Image `json:"images"`
	}
	if json.Unmarshal(raw, &evidence) != nil {
		return nil
	}
	seen := map[string]bool{}
	photos := make([]p.Image, 0, len(evidence.Images))
	for _, image := range evidence.Images {
		id := strings.TrimSpace(image.ID)
		if id == "" || seen[id] {
			continue
		}
		if image.Status != "" && image.Status != "captured" {
			continue
		}
		source := strings.TrimSpace(image.Source)
		if source == "" {
			source = "agent"
		}
		if source != "server" && source != "agent" {
			continue
		}
		seen[id] = true
		image.ID = id
		image.Source = source
		image.View = evidenceImageView(image)
		photos = append(photos, image)
	}
	rank := func(view string) int {
		switch view {
		case "front":
			return 0
		case "rear":
			return 2
		default:
			return 1
		}
	}
	sort.SliceStable(photos, func(i, j int) bool {
		return rank(photos[i].View) < rank(photos[j].View)
	})
	return photos
}

func photoMediaItems(photos []p.Image, startPosition int) []wecomMediaItem {
	items := make([]wecomMediaItem, 0, len(photos))
	for index, image := range photos {
		items = append(items, wecomMediaItem{
			Position:   startPosition + index,
			Kind:       wecomnotify.MediaPhoto,
			ImageID:    image.ID,
			View:       image.View,
			Source:     image.Source,
			CameraName: image.CameraName,
			Width:      image.Width,
			Height:     image.Height,
			SizeBytes:  image.Bytes,
			SHA256:     image.SHA256,
		})
	}
	return items
}

type wecomPhotoPolicy struct {
	mode      string
	cameraIDs map[int64]bool
}

// loadWecomPhotoPolicy reads the bot's photo delivery policy in the same
// business transaction so the event snapshot is deterministic.
func loadWecomPhotoPolicy(tx *gorm.DB) (wecomPhotoPolicy, error) {
	var row struct {
		PhotoMode      string `gorm:"column:photo_mode"`
		PhotoCameraIDs string `gorm:"column:photo_camera_ids"`
	}
	if err := tx.Raw(`SELECT photo_mode, photo_camera_ids::text AS photo_camera_ids
		FROM wb_wecom_bot_config WHERE id = 1`).Scan(&row).Error; err != nil {
		return wecomPhotoPolicy{}, err
	}
	switch strings.TrimSpace(row.PhotoMode) {
	case wecomnotify.PhotoModeNone:
		return wecomPhotoPolicy{mode: wecomnotify.PhotoModeNone}, nil
	case wecomnotify.PhotoModeSelected:
		var ids []int64
		if err := json.Unmarshal([]byte(row.PhotoCameraIDs), &ids); err != nil {
			return wecomPhotoPolicy{}, err
		}
		selected := make(map[int64]bool, len(ids))
		for _, id := range ids {
			selected[id] = true
		}
		return wecomPhotoPolicy{mode: wecomnotify.PhotoModeSelected, cameraIDs: selected}, nil
	default:
		return wecomPhotoPolicy{mode: wecomnotify.PhotoModeAll}, nil
	}
}

func (policy wecomPhotoPolicy) filterPhotos(photos []p.Image) []p.Image {
	switch policy.mode {
	case wecomnotify.PhotoModeNone:
		return nil
	case wecomnotify.PhotoModeSelected:
		filtered := make([]p.Image, 0, len(photos))
		for _, image := range photos {
			if policy.cameraIDs[image.CameraID] {
				filtered = append(filtered, image)
			}
		}
		return filtered
	default:
		return photos
	}
}

func enqueueWecomFirstWeigh(tx *gorm.DB, task Task, record WeighRecord) error {
	card := buildWeighingWeightCard(task, record, nil, wecomnotify.EventFirstWeigh)
	policy, err := loadWecomPhotoPolicy(tx)
	if err != nil {
		return err
	}
	media := []wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaWeightCard}}
	media = append(media, photoMediaItems(policy.filterPhotos(evidencePhotos(record.Evidence)), 1)...)
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomFirstEventKey(task.SiteCode, task.TaskNo, record.ID),
		EventType:  wecomnotify.EventFirstWeigh,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   task.SiteCode,
		TaskID:     task.ID,
		TaskNo:     task.TaskNo,
		Plate:      task.Plate,
		OccurredAt: record.ConfirmedAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, WeighCard: card}, media)
}

func enqueueWecomSecondWeigh(tx *gorm.DB, task Task, ticket Ticket, record WeighRecord) error {
	view := ticketView(ticket)
	card := buildWeighingWeightCard(task, record, &view, wecomnotify.EventSecondWeigh)
	ticketSheet := buildTicketPrintSheet(ticket)
	policy, err := loadWecomPhotoPolicy(tx)
	if err != nil {
		return err
	}
	photos := policy.filterPhotos(evidencePhotos(record.Evidence))
	media := []wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaWeightCard}}
	media = append(media, photoMediaItems(photos, 1)...)
	media = append(media, wecomMediaItem{Position: 1 + len(photos), Kind: wecomnotify.MediaTicket})
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomSecondEventKey(ticket.SiteCode, task.TaskNo, record.ID),
		EventType:  wecomnotify.EventSecondWeigh,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   ticket.SiteCode,
		TaskID:     task.ID,
		TicketID:   ptr(ticket.ID),
		TaskNo:     task.TaskNo,
		TicketNo:   ticket.TicketNo,
		Plate:      task.Plate,
		OccurredAt: ticket.IssuedAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, WeighCard: card, Ticket: ticketSheet}, media)
}

func enqueueWecomTicketIssue(tx *gorm.DB, task Task, ticket Ticket) error {
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomTicketEventKey("ticket.issue", ticket.SiteCode, ticket.TicketNo),
		EventType:  wecomnotify.EventTicketIssue,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   ticket.SiteCode,
		TaskID:     task.ID,
		TicketID:   ptr(ticket.ID),
		TaskNo:     task.TaskNo,
		TicketNo:   ticket.TicketNo,
		Plate:      task.Plate,
		OccurredAt: ticket.IssuedAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, Ticket: buildTicketPrintSheet(ticket)},
		[]wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaTicket}})
}

func enqueueWecomTicketReopen(tx *gorm.DB, task Task, ticket Ticket) error {
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomTicketEventKey("ticket.reopen", ticket.SiteCode, ticket.TicketNo),
		EventType:  wecomnotify.EventTicketReopen,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   ticket.SiteCode,
		TaskID:     task.ID,
		TicketID:   ptr(ticket.ID),
		TaskNo:     task.TaskNo,
		TicketNo:   ticket.TicketNo,
		Plate:      task.Plate,
		OccurredAt: ticket.IssuedAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, Ticket: buildTicketPrintSheet(ticket)},
		[]wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaTicket}})
}

func enqueueWecomTicketVoid(tx *gorm.DB, task Task, ticket Ticket, actor string) error {
	occurredAt := time.Now().UTC()
	if ticket.VoidedAt != nil {
		occurredAt = *ticket.VoidedAt
	}
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomTicketEventKey("ticket.void", ticket.SiteCode, ticket.TicketNo),
		EventType:  wecomnotify.EventTicketVoid,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   ticket.SiteCode,
		TaskID:     task.ID,
		TicketID:   ptr(ticket.ID),
		TaskNo:     task.TaskNo,
		TicketNo:   ticket.TicketNo,
		Plate:      task.Plate,
		OccurredAt: occurredAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, Notice: buildVoidNotice(ticket, actor)},
		[]wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaNotice}})
}

func enqueueWecomTaskTerminate(tx *gorm.DB, task Task, first *WeighRecord, actor string) error {
	occurredAt := time.Now().UTC()
	if task.TerminatedAt != nil {
		occurredAt = *task.TerminatedAt
	}
	return insertWecomMediaEvent(tx, wecomMediaEvent{
		EventKey:   wecomTerminateEventKey(task.SiteCode, task.TaskNo),
		EventType:  wecomnotify.EventTaskTerminate,
		GroupKey:   wecomTaskGroupKey(task.ID),
		SiteCode:   task.SiteCode,
		TaskID:     task.ID,
		TaskNo:     task.TaskNo,
		Plate:      task.Plate,
		OccurredAt: occurredAt,
	}, wecomMediaFact{Version: wecomnotify.FactVersion, Notice: buildTerminateNotice(task, first, actor)},
		[]wecomMediaItem{{Position: 0, Kind: wecomnotify.MediaNotice}})
}
