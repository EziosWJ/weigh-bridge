package wecomnotify

import (
	"errors"
	"strings"
	"testing"
)

func TestCustomWeightTextTemplateRendersBothStages(t *testing.T) {
	source := strings.Join([]string{
		"【{{stage}}】{{plate}} {{business}}",
		"{{partyLabel}}：{{partyName}}",
		"物料：{{material}}",
		"{{stageWeightLabel}}：{{stageWeight}}",
		"净重：{{net}}",
		"扣减：{{adjustment}}",
		"单号：{{ticketNo}}",
		"操作员：{{operator}}",
	}, "\n")
	plan, err := compileWeightTextPlan(TextTemplateCustom, source)
	if err != nil {
		t.Fatal(err)
	}
	first := plan.Render(previewWeighCard("first"))
	wantFirst := strings.Join([]string{
		"【首磅】晋A12345 入厂卸货",
		"供货方：供货方甲",
		"物料：高粱 / 一级",
		"毛重：30.125 吨",
		"操作员：张三",
	}, markdownHardBreak)
	if first != wantFirst {
		t.Fatalf("first custom text = %q, want %q", first, wantFirst)
	}
	second := plan.Render(previewWeighCard("second"))
	wantSecond := strings.Join([]string{
		"【回磅】晋A12345 入厂卸货",
		"供货方：供货方甲",
		"物料：高粱 / 一级",
		"皮重：12.5 吨",
		"净重：17 吨",
		"扣减：1.5 吨",
		"单号：GB20261221-0001",
		"操作员：张三",
	}, markdownHardBreak)
	if second != wantSecond {
		t.Fatalf("second custom text = %q, want %q", second, wantSecond)
	}
}

func TestDefaultCustomTextTemplateRendersBothStages(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, DefaultCustomTextTemplate)
	if err != nil {
		t.Fatal(err)
	}
	first := plan.Render(previewWeighCard("first"))
	wantFirst := strings.Join([]string{
		"各位，晋A12345 已完成首磅：",
		"物料：高粱",
		"毛重：30.125 吨",
	}, markdownHardBreak)
	if first != wantFirst {
		t.Fatalf("default first text = %q, want %q", first, wantFirst)
	}
	second := plan.Render(previewWeighCard("second"))
	wantSecond := strings.Join([]string{
		"各位，晋A12345 已完成回磅：",
		"物料：高粱",
		"皮重：12.5 吨",
		"净重：17 吨",
	}, markdownHardBreak)
	if second != wantSecond {
		t.Fatalf("default second text = %q, want %q", second, wantSecond)
	}
}

func TestDefaultCustomTextTemplateFollowsDirectionAndOmitsMissingLines(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, DefaultCustomTextTemplate)
	if err != nil {
		t.Fatal(err)
	}
	outboundFirst := previewWeighCard("first")
	outboundFirst.Business = "出厂装货"
	outboundFirst.MaterialName = ""
	outboundFirst.Material = ""
	outboundFirst.WeightLabel = "皮重"
	outboundFirst.Reading = "12.5"
	outboundFirst.StageWeightLabel = "皮重"
	outboundFirst.StageWeight = "12.5"
	outboundFirst.Gross = "—"
	outboundFirst.Tare = "12.5"
	if got, want := plan.Render(outboundFirst), strings.Join([]string{
		"各位，晋A12345 已完成首磅：",
		"皮重：12.5 吨",
	}, markdownHardBreak); got != want {
		t.Fatalf("outbound first default = %q, want %q", got, want)
	}

	outboundSecond := previewWeighCard("second")
	outboundSecond.Business = "出厂装货"
	outboundSecond.StageWeightLabel = "毛重"
	outboundSecond.StageWeight = "31"
	if got, want := plan.Render(outboundSecond), strings.Join([]string{
		"各位，晋A12345 已完成回磅：",
		"物料：高粱",
		"毛重：31 吨",
		"净重：17 吨",
	}, markdownHardBreak); got != want {
		t.Fatalf("outbound second default = %q, want %q", got, want)
	}
}

func TestCustomTemplateOmitsLinesWhoseValuesAreMissing(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, "车牌：{{plate}}\n当前扣减：{{adjustment}}\n净重：{{net}}")
	if err != nil {
		t.Fatal(err)
	}
	card := &WeighCard{Plate: "晋A12345"}
	if got, want := plan.Render(card), "车牌：晋A12345"; got != want {
		t.Fatalf("missing line labels should be omitted: got %q, want %q", got, want)
	}
}

func TestStageWeightPlaceholderUsesStageAndDirectionForLegacyCards(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, "{{stageWeightLabel}}：{{stageWeight}}")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		card *WeighCard
		want string
	}{
		{"inbound first", &WeighCard{StageCode: "first", Business: "入厂卸货", WeightLabel: "毛重", Reading: "30.125", Gross: "30.125", Tare: "—"}, "毛重：30.125 吨"},
		{"outbound first", &WeighCard{StageCode: "first", Business: "出厂装货", WeightLabel: "皮重", Reading: "12.5", Gross: "—", Tare: "12.5"}, "皮重：12.5 吨"},
		{"outbound first without label", &WeighCard{StageCode: "first", Business: "出厂装货", Tare: "12.5"}, "皮重：12.5 吨"},
		{"inbound second", &WeighCard{StageCode: "second", Business: "入厂卸货", Gross: "31", Tare: "12.5", Net: "17", Reading: "17", WeightLabel: "净重"}, "皮重：12.5 吨"},
		{"outbound second", &WeighCard{StageCode: "second", Business: "出厂装货", Gross: "31", Tare: "12.5", Net: "17", Reading: "17", WeightLabel: "净重"}, "毛重：31 吨"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := plan.Render(tc.card); got != tc.want {
				t.Fatalf("legacy stage weight = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCustomWeightTextTemplateNormalizesAndPreservesMarkdown(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, "\r\n  \n**{{ plate }}**  \n\n物料：{{material}}\r\n\n")
	if err != nil {
		t.Fatal(err)
	}
	card := &WeighCard{Plate: "晋A12345", Material: "高粱 / 一级"}
	want := "**晋A12345**  \n  \n物料：高粱 / 一级"
	if got := plan.Render(card); got != want {
		t.Fatalf("normalized custom text = %q, want %q", got, want)
	}
}

func TestCustomWeightTextTemplateKeepsPartialLinesAndFallsBackWhenEmpty(t *testing.T) {
	plan, err := compileWeightTextPlan(TextTemplateCustom, "{{plate}} / {{net}}")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Render(previewWeighCard("first")), "晋A12345 / —"; got != want {
		t.Fatalf("partial line = %q, want %q", got, want)
	}

	onlyTicketNo, err := compileWeightTextPlan(TextTemplateCustom, "{{ticketNo}}")
	if err != nil {
		t.Fatal(err)
	}
	firstCard := previewWeighCard("first")
	if got, want := onlyTicketNo.Render(firstCard), formatDetailedWeightText(firstCard); got != want {
		t.Fatalf("empty custom render fallback = %q, want %q", got, want)
	}
}

func TestCustomWeightTextTemplateValidation(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"empty", "  \n\t ", "请填写自定义文字模板"},
		{"unknown placeholder", "车牌：{{platee}}", "未知占位符：{{platee}}"},
		{"bad key", "车牌：{{ plate-1 }}", "占位符格式错误"},
		{"unclosed", "车牌：{{plate", "占位符未闭合"},
		{"too long", strings.Repeat("长", maxCustomTextTemplateRunes+1), "不能超过 2000 个字符"},
		{"control char", "车牌\u0000", "非法控制字符"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := compileWeightTextPlan(TextTemplateCustom, tc.source)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("compile err = %v, want ErrInvalid containing %q", err, tc.want)
			}
		})
	}
	if _, err := compileWeightTextPlan("weird", ""); !errors.Is(err, ErrInvalid) || err.Error() != ErrInvalid.Error() {
		t.Fatalf("unknown preset err = %v", err)
	}
	// A broken draft stored while a preset is active must not block preset
	// saving, previewing or delivery.
	plan, err := compileWeightTextPlan(TextTemplateSimple, "{{broken}}")
	if err != nil {
		t.Fatal(err)
	}
	card := &WeighCard{StageCode: "first", Stage: "首磅", Plate: "晋A12345", WeightLabel: "毛重", Reading: "30"}
	if got, want := plan.Render(card), "**晋A12345** 首磅完成，**毛重 30 吨**。"; got != want {
		t.Fatalf("preset render with broken draft = %q, want %q", got, want)
	}
}

func TestPlaceholderCatalogAndFullTemplateRender(t *testing.T) {
	catalog := WeightTextPlaceholders()
	if len(catalog) != len(weightTextPlaceholders) {
		t.Fatalf("catalog length = %d, want %d", len(catalog), len(weightTextPlaceholders))
	}
	seen := map[string]bool{}
	tokens := make([]string, 0, len(catalog))
	for _, item := range catalog {
		if item.Key == "" || item.Label == "" || item.Sample == "" || item.Sample == missingPlaceholderValue {
			t.Fatalf("incomplete placeholder catalog entry: %+v", item)
		}
		if seen[item.Key] {
			t.Fatalf("duplicate placeholder key %q", item.Key)
		}
		seen[item.Key] = true
		tokens = append(tokens, "{{"+item.Key+"}}")
	}
	plan, err := compileWeightTextPlan(TextTemplateCustom, strings.Join(tokens, " | "))
	if err != nil {
		t.Fatal(err)
	}
	rendered := plan.Render(previewWeighCard("second"))
	if strings.Contains(rendered, missingPlaceholderValue) {
		t.Fatalf("all placeholders should have preview values on return weigh: %q", rendered)
	}
	byKey := map[string]TextPlaceholder{}
	for _, item := range catalog {
		byKey[item.Key] = item
	}
	if byKey["plate"].Sample != "晋A12345" || byKey["net"].Sample != "17 吨" ||
		byKey["ticketNo"].Sample != "GB20261221-0001" || byKey["operator"].Sample != "张三" ||
		byKey["adjustmentDetail"].Sample != "水分 1 吨、杂质 0.5 吨" {
		t.Fatalf("unexpected placeholder samples: %+v", byKey)
	}
	if _, ok := byKey["weightLabel"]; ok {
		t.Fatal("ambiguous weightLabel placeholder must not be exposed")
	}
	if _, ok := byKey["reading"]; ok {
		t.Fatal("ambiguous reading placeholder must not be exposed")
	}
	if _, ok := byKey["gross"]; ok {
		t.Fatal("ambiguous gross placeholder must not be exposed")
	}
	if _, ok := byKey["tare"]; ok {
		t.Fatal("ambiguous tare placeholder must not be exposed")
	}
	if byKey["stageWeightLabel"].Label != "本次称重名称" || byKey["stageWeight"].Label != "本次称重重量" ||
		byKey["net"].Label != "最终净重" || byKey["netBeforeAdjustment"].Label != "调整前净重" {
		t.Fatalf("unexpected placeholder labels: %+v", byKey)
	}
	for _, key := range []string{"weightLabel", "reading", "gross", "tare"} {
		if _, err := compileWeightTextPlan(TextTemplateCustom, "{{"+key+"}}"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "未知占位符") {
			t.Fatalf("removed placeholder %s err = %v", key, err)
		}
	}
}
