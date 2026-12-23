package weighing

import (
	"strconv"
	"strings"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/sysconfig"
)

func printSheetTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return sysconfig.DefaultTicketTitle
	}
	return title
}

// ticketRecordTime formats the confirmed time of the selected basis record;
// manual supplement tickets use the original captured weighing time.
func ticketRecordTime(ticket TicketView, recordID int64) string {
	for _, record := range ticket.Basis {
		if record.ID == recordID && !record.ConfirmedAt.IsZero() {
			at := record.ConfirmedAt
			if ticket.EntryType == "manual_supplement" {
				at = record.CapturedAt
			}
			return at.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04:05")
		}
	}
	return ""
}

// PrintSheet is the compact paper view shared by Web and Agent. Layers describe
// carbonless paper, never the number of print jobs or printer copies.
type PrintSheet struct {
	Template string         `json:"template"`
	WidthMM  int            `json:"widthMm"`
	HeightMM int            `json:"heightMm"`
	Layers   int            `json:"layers"`
	Title    string         `json:"title"`
	Marks    []string       `json:"marks"`
	Rows     [][]PrintField `json:"rows"`
}

type PrintField struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Note is an optional full-width sentence under the row. weighing-compact-v3
	// uses it on the net-weight field for the deduction breakdown.
	Note string `json:"note,omitempty"`
}

func compactPrintSheet(ticket TicketView, title string) *PrintSheet {
	title = printSheetTitle(title)
	field := func(label, value string) PrintField {
		if strings.TrimSpace(value) == "" {
			value = "—"
		}
		return PrintField{Label: label, Value: value}
	}
	partyLabel, direction := "供货方", "入厂卸货"
	if ticket.Business.Direction == "outbound" {
		partyLabel, direction = "收货方", "出厂装货"
	}
	material := ticket.Business.MaterialName
	if ticket.Business.MaterialSpec != "" {
		material += " / " + ticket.Business.MaterialSpec
	}
	marks := []string{}
	for _, record := range ticket.Basis {
		if record.Source == "manual" {
			if ticket.EntryType == "manual_supplement" {
				marks = append(marks, "人工补单")
			} else {
				marks = append(marks, "回磅人工补录")
			}
			break
		}
	}
	if ticket.Mode == "test" {
		marks = append(marks, "历史测试单")
	}
	if ticket.Status == "void" {
		marks = append(marks, "已作废")
	}
	if ticket.ReprintCount > 0 {
		marks = append(marks, "补打第"+strconv.FormatInt(ticket.ReprintCount, 10)+"次")
	}
	netLabel, netNote := deductionPrint(ticket)
	netField := field(netLabel, ticket.FinalNet.String())
	netField.Note = netNote
	return &PrintSheet{
		Template: "weighing-compact-v3", WidthMM: 241, HeightMM: 93, Layers: 5,
		Title: title, Marks: marks,
		Rows: [][]PrintField{
			{field("单号", ticket.TicketNo)},
			{field("车牌", ticket.Business.Plate), field("业务", direction)},
			{field(partyLabel, ticket.Business.PartyName), field("物料", material)},
			{field("毛重（吨）", ticket.FinalGross.String()), field("皮重（吨）", ticket.FinalTare.String()), netField},
			{field("首次称重", ticketRecordTime(ticket, ticket.FirstRecordID)), field("二次称重", ticketRecordTime(ticket, ticket.SecondRecordID))},
			{field("操作员", ticket.IssuerName), field("司机签字", "________________")},
		},
	}
}

func netAdjustmentItemName(item NetAdjustmentItem) string {
	name := strings.TrimSpace(item.CategoryName)
	if name == "" {
		switch item.Category {
		case "WATER":
			name = "水分"
		case "IMPURITY":
			name = "杂质"
		case "OTHER":
			name = "其他"
		default:
			name = "扣减"
		}
	}
	if item.Category == "OTHER" && strings.TrimSpace(item.Remark) != "" {
		name = "其他（" + strings.TrimSpace(item.Remark) + "）"
	}
	return name
}

// netAdjustmentDisplay returns the notification-friendly deduction/uplift
// label, absolute amount and optional category breakdown for a ticket.
func netAdjustmentDisplay(ticket TicketView) (label, amount, detail string) {
	if ticket.NetAdjustment == 0 {
		return "", "", ""
	}
	label = "扣减"
	abs := Tonnes(ticket.NetAdjustment)
	if abs < 0 {
		label = "调增"
		abs = -abs
	}
	parts := make([]string, 0, len(ticket.NetAdjustmentItems))
	for _, item := range ticket.NetAdjustmentItems {
		itemAmount := Tonnes(item.AmountMilli)
		if itemAmount < 0 {
			itemAmount = -itemAmount
		}
		if itemAmount == 0 {
			continue
		}
		parts = append(parts, netAdjustmentItemName(item)+" "+itemAmount.String()+" 吨")
	}
	if len(parts) == 0 {
		if name := strings.TrimSpace(ticket.NetAdjustmentCategoryName); name != "" {
			parts = append(parts, name)
		}
	}
	return label, abs.String(), strings.Join(parts, "、")
}

// deductionPrint returns the net-weight label and the full-width note used by
// weighing-compact-v3. The note is a plain sentence rather than an equation so
// the printed ticket cannot be mistaken for a before/after calculation.
func deductionPrint(ticket TicketView) (label, note string) {
	if ticket.NetAdjustment == 0 {
		return "净重（吨）", ""
	}
	amount := Tonnes(ticket.NetAdjustment)
	sign, verb, beforeLabel, afterLabel := "扣", "已扣", "扣前净重", "扣后"
	if amount < 0 {
		sign, verb, beforeLabel, afterLabel = "增", "已增", "调整前净重", "调增后"
		amount = -amount
	}
	before := ticket.FinalGross - ticket.FinalTare
	reasons := make([]string, 0, len(ticket.NetAdjustmentItems))
	for _, item := range ticket.NetAdjustmentItems {
		itemAmount := Tonnes(item.AmountMilli)
		if itemAmount < 0 {
			itemAmount = -itemAmount
		}
		if itemAmount == 0 {
			continue
		}
		reasons = append(reasons, netAdjustmentItemName(item)+" "+itemAmount.String()+" 吨")
	}
	if len(reasons) == 0 {
		name := strings.TrimSpace(ticket.NetAdjustmentCategoryName)
		if name == "" {
			if sign == "增" {
				name = "调增"
			} else {
				name = "扣减"
			}
		}
		reasons = append(reasons, name+" "+amount.String()+" 吨")
	}
	note = beforeLabel + " " + before.String() + " 吨；" + verb + "：" + strings.Join(reasons, "、")
	if len(reasons) > 1 {
		note += "，合计 " + amount.String() + " 吨"
	}
	return "净重（" + afterLabel + "，吨）", note
}
