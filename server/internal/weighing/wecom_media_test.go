package weighing

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
	p "github.com/EziosWJ/weighbridge/server/internal/agentproto"
	"github.com/EziosWJ/weighbridge/server/internal/wecomnotify"
)

func sampleWecomFixture() (Task, Ticket, WeighRecord) {
	captured := time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)
	task := Task{
		ID: 7, SiteCode: "SITE01", TaskNo: "RW-0007", Plate: "晋A12345", Version: 2,
		Business: BusinessInfo{
			BusinessInput: BusinessInput{Plate: "晋A12345", Direction: "inbound"},
			MaterialName:  "高粱", MaterialSpec: "一级", PartyName: "供货方甲",
		},
	}
	record := WeighRecord{
		ID: 12, TaskID: 7, Source: "collected", Kind: "gross", Weight: Tonnes(12500),
		CapturedAt: captured, ConfirmedAt: captured, ActorName: "张三",
	}
	issued := captured.Add(5 * time.Minute)
	ticket := Ticket{
		ID: 21, TaskID: 7, SiteCode: "SITE01", TicketNo: "GB0021", Status: "valid",
		FirstRecordID: 11, SecondRecordID: 12,
		Business:      task.Business,
		Basis:         []WeighRecord{{ID: 11, Stage: "first", ConfirmedAt: captured.Add(-30 * time.Minute)}, {ID: 12, Stage: "second", ConfirmedAt: issued}},
		OriginalGross: 31000, OriginalTare: 12500, FinalGross: 31000, FinalTare: 12500,
		IssuedAt: issued, IssuerName: "李四", TicketTitle: "酒厂过磅单",
	}
	return task, ticket, record
}

func sheetField(sheet *PrintSheet, label string) (string, bool) {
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

func toAgentPrintSheet(sheet *PrintSheet) *agentprinter.Sheet {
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

func TestBuildWeighingWeightCardBuildsStructuredCard(t *testing.T) {
	task, ticket, record := sampleWecomFixture()
	first := buildWeighingWeightCard(task, record, nil, wecomnotify.EventFirstWeigh)
	if first.StageCode != "first" || first.Stage != "首磅" || first.Business != "入厂卸货" {
		t.Fatalf("first stage/business = %+v", first)
	}
	if first.Plate != "晋A12345" || first.Material != "高粱 / 一级" || first.MaterialName != "高粱" {
		t.Fatalf("first identity = %+v", first)
	}
	if first.PartyLabel != "供货方" || first.PartyName != "供货方甲" {
		t.Fatalf("first party = %+v", first)
	}
	if first.DocLabel != "任务单号" || first.DocNo != "RW-0007" {
		t.Fatalf("first doc = %+v", first)
	}
	if first.WeightLabel != "毛重" || first.Reading != "12.5" || first.Gross != "12.5" || first.Tare != "—" || first.Net != "—" ||
		first.StageWeightLabel != "毛重" || first.StageWeight != "12.5" {
		t.Fatalf("first weights = %+v", first)
	}
	if first.SourceLabel != "系统采集数据" || first.CapturedAt != "2026-12-18 09:02:03" {
		t.Fatalf("first meta = %+v", first)
	}
	if first.TaskNo != "RW-0007" || first.TicketNo != "" || first.Title != "" || first.Operator != "张三" ||
		first.FirstWeighedAt != "2026-12-18 09:02:03" || first.SecondWeighedAt != "" || first.NetBeforeAdjustment != "" {
		t.Fatalf("first print-slip snapshot = %+v", first)
	}

	manual := record
	manual.Kind = "tare"
	manual.Source = "manual"
	manual.ActorName = "手工员"
	view := ticketView(ticket)
	second := buildWeighingWeightCard(task, manual, &view, wecomnotify.EventSecondWeigh)
	if second.StageCode != "second" || second.Stage != "回磅" || second.SourceLabel != "人工回录" {
		t.Fatalf("second stage/source = %+v", second)
	}
	if second.DocLabel != "磅单号" || second.DocNo != "GB0021" {
		t.Fatalf("second doc = %+v", second)
	}
	if second.WeightLabel != "净重" || second.Reading != "18.5" || second.Gross != "31" || second.Tare != "12.5" || second.Net != "18.5" || second.NetBeforeAdjustment != "18.5" ||
		second.StageWeightLabel != "皮重" || second.StageWeight != "12.5" {
		t.Fatalf("second weights = %+v", second)
	}
	if second.TaskNo != "RW-0007" || second.TicketNo != "GB0021" || second.Title != "酒厂过磅单" || second.Operator != "李四" ||
		second.FirstWeighedAt != "2026-12-18 08:32:03" || second.SecondWeighedAt != "2026-12-18 09:07:03" {
		t.Fatalf("second print-slip snapshot = %+v", second)
	}
	if second.AdjustmentLabel != "" || second.Adjustment != "" || second.AdjustmentDetail != "" {
		t.Fatalf("no-adjustment card should not show deduction: %+v", second)
	}
	deducted := ticket
	deducted.NetAdjustment = 1500
	deducted.NetAdjustmentItems = []NetAdjustmentItem{
		{Category: "WATER", CategoryName: "水分", AmountMilli: 1000},
		{Category: "IMPURITY", CategoryName: "杂质", AmountMilli: 500},
	}
	deductedView := ticketView(deducted)
	deductedCard := buildWeighingWeightCard(task, manual, &deductedView, wecomnotify.EventSecondWeigh)
	if deductedCard.Gross != "31" || deductedCard.Tare != "12.5" || deductedCard.Net != "17" ||
		deductedCard.AdjustmentLabel != "扣减" || deductedCard.Adjustment != "1.5" ||
		deductedCard.AdjustmentDetail != "水分 1 吨、杂质 0.5 吨" || deductedCard.Reading != "17" {
		t.Fatalf("deducted second card = %+v", deductedCard)
	}
	uplift := ticket
	uplift.NetAdjustment = -1500
	uplift.NetAdjustmentCategoryName = "复磅调增"
	upliftView := ticketView(uplift)
	upliftCard := buildWeighingWeightCard(task, manual, &upliftView, wecomnotify.EventSecondWeigh)
	if upliftCard.AdjustmentLabel != "调增" || upliftCard.Adjustment != "1.5" || upliftCard.Net != "20" {
		t.Fatalf("uplift second card = %+v", upliftCard)
	}
	// Outbound first weigh records tare (empty vehicle), not gross; the card
	// must label and emphasize the actual recorded primary weight.
	outboundTask := task
	outboundTask.Business.Direction = "outbound"
	outboundRecord := record
	outboundRecord.Kind = "tare"
	outboundFirst := buildWeighingWeightCard(outboundTask, outboundRecord, nil, wecomnotify.EventFirstWeigh)
	if outboundFirst.Business != "出厂装货" || outboundFirst.PartyLabel != "收货方" ||
		outboundFirst.WeightLabel != "皮重" || outboundFirst.Reading != "12.5" ||
		outboundFirst.StageWeightLabel != "皮重" || outboundFirst.StageWeight != "12.5" ||
		outboundFirst.Gross != "—" || outboundFirst.Tare != "12.5" || outboundFirst.Net != "—" {
		t.Fatalf("outbound first weights = %+v", outboundFirst)
	}
	// A legacy first-weigh record without kind still derives its stage weight
	// label from the business direction.
	outboundLegacy := record
	outboundLegacy.Kind = ""
	outboundLegacyWeight := buildWeighingWeightCard(outboundTask, outboundLegacy, nil, wecomnotify.EventFirstWeigh)
	if outboundLegacyWeight.StageWeightLabel != "皮重" || outboundLegacyWeight.StageWeight != "12.5" ||
		outboundLegacyWeight.WeightLabel != "皮重" || outboundLegacyWeight.Tare != "12.5" {
		t.Fatalf("outbound first without kind = %+v", outboundLegacyWeight)
	}
	// Outbound return weigh is the gross reading, not tare.
	outboundTicket := ticket
	outboundTicket.Business = outboundTask.Business
	outboundSecondView := ticketView(outboundTicket)
	outboundSecond := buildWeighingWeightCard(outboundTask, WeighRecord{
		ID: 22, TaskID: 7, Source: "collected", Kind: "gross", Weight: Tonnes(31000),
		CapturedAt: record.CapturedAt, ConfirmedAt: record.ConfirmedAt, ActorName: "张三",
	}, &outboundSecondView, wecomnotify.EventSecondWeigh)
	if outboundSecond.Business != "出厂装货" || outboundSecond.StageWeightLabel != "毛重" || outboundSecond.StageWeight != "31" {
		t.Fatalf("outbound second stage weight = %+v", outboundSecond)
	}
	if _, err := agentprinter.PrepareWeightCard(&agentprinter.WeightCard{
		StageCode: second.StageCode, Stage: second.Stage, Business: second.Business, Plate: second.Plate,
		Material: second.Material, PartyLabel: second.PartyLabel, PartyName: second.PartyName,
		DocLabel: second.DocLabel, DocNo: second.DocNo, WeightLabel: second.WeightLabel, Reading: second.Reading,
		Gross: second.Gross, Tare: second.Tare, Net: second.Net,
		AdjustmentLabel: second.AdjustmentLabel, Adjustment: second.Adjustment, AdjustmentDetail: second.AdjustmentDetail,
		CapturedAt: second.CapturedAt, SourceLabel: second.SourceLabel,
	}); err != nil {
		t.Fatalf("structured weight card must pass preparation: %v", err)
	}
}

func TestBuildTicketAndNoticeSheets(t *testing.T) {
	task, ticket, record := sampleWecomFixture()
	sheet := buildTicketPrintSheet(ticket)
	if sheet.Template != "weighing-compact-v3" || sheet.Layers == 0 {
		t.Fatalf("ticket sheet = %+v", sheet)
	}
	if _, err := agentprinter.Prepare(toAgentPrintSheet(sheet)); err != nil {
		t.Fatalf("ticket sheet must pass printer preparation: %v", err)
	}

	voided := ticket
	voidedAt := ticket.IssuedAt.Add(time.Hour)
	voided.Status = "void"
	voided.VoidedAt = &voidedAt
	voided.VoidReason = "录错车牌"
	voidNotice := buildVoidNotice(voided, "王五")
	if voidNotice.Template != "weighing-notice" {
		t.Fatalf("void notice template = %q", voidNotice.Template)
	}
	if value, _ := sheetField(voidNotice, "作废原因"); value != "录错车牌" {
		t.Fatalf("void reason = %q", value)
	}
	if value, _ := sheetField(voidNotice, "操作员"); value != "王五" {
		t.Fatalf("void actor = %q", value)
	}
	if _, err := agentprinter.Prepare(toAgentPrintSheet(voidNotice)); err != nil {
		t.Fatalf("void notice must pass printer preparation: %v", err)
	}

	terminated := task
	terminatedAt := record.ConfirmedAt.Add(time.Hour)
	terminated.Status = "terminated"
	terminated.TerminatedAt = &terminatedAt
	terminated.TerminateReason = "车辆离场"
	terminateNotice := buildTerminateNotice(terminated, &record, "赵六")
	if terminateNotice.Template != "weighing-notice" {
		t.Fatalf("terminate notice template = %q", terminateNotice.Template)
	}
	if value, _ := sheetField(terminateNotice, "终止原因"); value != "车辆离场" {
		t.Fatalf("terminate reason = %q", value)
	}
	if value, _ := sheetField(terminateNotice, "首磅重量（吨）"); value != "12.5" {
		t.Fatalf("terminate first weight = %q", value)
	}
	if _, err := agentprinter.Prepare(toAgentPrintSheet(terminateNotice)); err != nil {
		t.Fatalf("terminate notice must pass printer preparation: %v", err)
	}
	withoutFirst := buildTerminateNotice(terminated, nil, "赵六")
	if _, ok := sheetField(withoutFirst, "首磅重量（吨）"); ok {
		t.Fatal("terminate notice without first record must omit first weight")
	}
}

func TestEvidencePhotosFiltersAndOrdersCapturedImages(t *testing.T) {
	evidence := map[string]any{"images": []p.Image{
		{ID: "rear-1.jpg", View: "rear", Source: "agent", Status: "captured"},
		{ID: "failed-1.jpg", View: "front", Source: "agent", Status: "failed"},
		{ID: "front-1.jpg", View: "front", Source: "server", Status: "captured"},
		{ID: "front-1.jpg", View: "front", Source: "server", Status: "captured"},
		{ID: "other-1.jpg", Source: "other", Status: "captured"},
		{ID: "", View: "front", Source: "agent", Status: "captured"},
		{ID: "plain-1.png", Source: "agent"},
		{ID: "rear-2.jpg", View: "rear", Source: "server", Status: "captured"},
	}}
	data, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	photos := evidencePhotos(JSON(data))
	if len(photos) != 4 {
		t.Fatalf("photos = %+v", photos)
	}
	got := []string{photos[0].ID, photos[1].ID, photos[2].ID, photos[3].ID}
	want := []string{"front-1.jpg", "plain-1.png", "rear-1.jpg", "rear-2.jpg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("photo order = %v, want %v", got, want)
	}
	if photos[0].View != "front" || photos[1].View != "" || photos[2].View != "rear" {
		t.Fatalf("detected views = %q %q %q", photos[0].View, photos[1].View, photos[2].View)
	}
	if photos[0].Source != "server" || photos[1].Source != "agent" {
		t.Fatalf("photo sources = %q %q", photos[0].Source, photos[1].Source)
	}
	if evidencePhotos(nil) != nil || evidencePhotos(JSON("not-json")) != nil {
		t.Fatal("nil or invalid evidence must yield no photos")
	}
}

func TestPhotoMediaItemsAssignOrderedPositions(t *testing.T) {
	photos := []p.Image{
		{ID: "front.jpg", View: "front", Source: "server", CameraName: "前", Width: 100, Height: 80, Bytes: 1234, SHA256: "abc"},
		{ID: "rear.jpg", View: "rear", Source: "agent", CameraName: "后"},
	}
	items := photoMediaItems(photos, 1)
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].Position != 1 || items[1].Position != 2 {
		t.Fatalf("positions = %d %d", items[0].Position, items[1].Position)
	}
	for _, item := range items {
		if item.Kind != wecomnotify.MediaPhoto {
			t.Fatalf("kind = %q", item.Kind)
		}
	}
	if items[0].ImageID != "front.jpg" || items[0].CameraName != "前" || items[0].SizeBytes != 1234 || items[0].SHA256 != "abc" {
		t.Fatalf("first item = %+v", items[0])
	}
	if items[1].Source != "agent" || items[1].View != "rear" {
		t.Fatalf("second item = %+v", items[1])
	}
}

func TestWecomPhotoPolicyFiltersCapturedPhotos(t *testing.T) {
	photos := []p.Image{
		{ID: "a.jpg", CameraID: 11, CameraName: "一号"},
		{ID: "b.jpg", CameraID: 22, CameraName: "二号"},
	}
	all := wecomPhotoPolicy{mode: wecomnotify.PhotoModeAll}.filterPhotos(photos)
	if len(all) != 2 {
		t.Fatalf("all photos = %+v", all)
	}
	none := wecomPhotoPolicy{mode: wecomnotify.PhotoModeNone}.filterPhotos(photos)
	if len(none) != 0 {
		t.Fatalf("none photos = %+v", none)
	}
	selected := wecomPhotoPolicy{mode: wecomnotify.PhotoModeSelected, cameraIDs: map[int64]bool{22: true}}.filterPhotos(photos)
	if len(selected) != 1 || selected[0].ID != "b.jpg" {
		t.Fatalf("selected photos = %+v", selected)
	}
}

func TestWecomEventKeyHelpers(t *testing.T) {
	if got := wecomTaskGroupKey(42); got != "task:42" {
		t.Fatalf("group key = %q", got)
	}
	if got := wecomFirstEventKey("SITE01", "RW-1", 9); got != "first:SITE01:RW-1:9" {
		t.Fatalf("first key = %q", got)
	}
	if got := wecomSecondEventKey("SITE01", "RW-1", 10); got != "second:SITE01:RW-1:10" {
		t.Fatalf("second key = %q", got)
	}
	if got := wecomTicketEventKey("ticket.issue", "SITE01", "GB-1"); got != "ticket.issue:SITE01:GB-1" {
		t.Fatalf("ticket key = %q", got)
	}
	if got := wecomTerminateEventKey("SITE01", "RW-1"); got != "task.terminate:SITE01:RW-1" {
		t.Fatalf("terminate key = %q", got)
	}
}

func TestWeighingPartyAndMaterialTextHelpers(t *testing.T) {
	task, _, _ := sampleWecomFixture()
	if got := weighingPartyLabel(task.Business.Direction); got != "供货方" {
		t.Fatalf("inbound party label = %q", got)
	}
	if got := weighingPartyLabel("outbound"); got != "收货方" {
		t.Fatalf("outbound party label = %q", got)
	}
	if got := weighingMaterialText(task.Business); got != "高粱 / 一级" {
		t.Fatalf("material text = %q", got)
	}
	if got := weighingDirectionText("outbound"); !strings.Contains(got, "出厂") {
		t.Fatalf("direction text = %q", got)
	}
	if got := weighingTimeTextPtr(nil); got != "—" {
		t.Fatalf("nil time = %q", got)
	}
}
