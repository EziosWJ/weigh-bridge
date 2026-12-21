package wecomnotify

import "strings"

// markdownHardBreak forces a visible line break in WeCom markdown on mobile.
// A single newline is treated as a soft break and collapses into a space.
const markdownHardBreak = "  \n"

// formatWeightText creates the configured text template for first/second weigh
// notifications. Detailed keeps the complete useful fields; simple produces a
// single bold sentence with key weights.
func formatWeightText(card *WeighCard, template string) string {
	if card == nil {
		return ""
	}
	clean := func(raw string) string {
		return strings.Join(strings.Fields(raw), " ")
	}
	hasValue := func(v string) bool { return v != "" && v != "—" }
	if normalizeTextTemplate(template) == TextTemplateSimple {
		return formatSimpleWeightText(card, clean, hasValue)
	}
	stage := clean(card.Stage)
	if stage == "" {
		stage = "过磅"
	}
	headline := "【" + stage + "完成】"
	if source := clean(card.SourceLabel); strings.Contains(source, "人工") {
		headline = "【" + stage + "完成·" + source + "】"
	}
	if plate := clean(card.Plate); hasValue(plate) {
		headline += plate
	}
	lines := []string{headline}
	if value := clean(card.Business); hasValue(value) {
		lines = append(lines, "业务方向："+value)
	}
	if label := clean(card.PartyLabel); hasValue(label) {
		if value := clean(card.PartyName); hasValue(value) {
			lines = append(lines, label+"："+value)
		}
	}
	material := clean(card.MaterialName)
	if material == "" {
		material = clean(strings.SplitN(card.Material, " / ", 2)[0])
	}
	if hasValue(material) {
		lines = append(lines, "物料："+material)
	}
	if card.StageCode == "second" {
		// Return-weigh weights keep the top-down subtraction order without
		// arithmetic symbols: gross, tare, optional deduction, final net.
		gross := clean(card.Gross)
		tare := clean(card.Tare)
		if hasValue(gross) {
			lines = append(lines, "毛重："+gross+" 吨")
		}
		if hasValue(tare) {
			lines = append(lines, "皮重："+tare+" 吨")
		}
		if adjustment := clean(card.Adjustment); hasValue(adjustment) {
			adjLabel := clean(card.AdjustmentLabel)
			if !hasValue(adjLabel) {
				adjLabel = "扣减"
			}
			lines = append(lines, adjLabel+"："+adjustment+" 吨")
		}
		netLabel := clean(card.WeightLabel)
		if !hasValue(netLabel) {
			netLabel = "净重"
		}
		net := clean(card.Net)
		if !hasValue(net) {
			net = clean(card.Reading)
		}
		if hasValue(net) {
			lines = append(lines, netLabel+"："+net+" 吨")
		}
		return strings.Join(lines, markdownHardBreak)
	}
	label := clean(card.WeightLabel)
	if !hasValue(label) {
		label = "本次读数"
	}
	if value := clean(card.Reading); hasValue(value) {
		lines = append(lines, label+"："+value+" 吨")
	}
	return strings.Join(lines, markdownHardBreak)
}

func formatSimpleWeightText(card *WeighCard, clean func(string) string, hasValue func(string) bool) string {
	stage := clean(card.Stage)
	if stage == "" {
		if card.StageCode == "second" {
			stage = "回磅"
		} else {
			stage = "首磅"
		}
	}
	if !strings.HasSuffix(stage, "完成") {
		stage += "完成"
	}
	plate := clean(card.Plate)
	if !hasValue(plate) {
		plate = "车辆"
	}
	if card.StageCode == "second" {
		netLabel := clean(card.WeightLabel)
		if !hasValue(netLabel) {
			netLabel = "净重"
		}
		net := clean(card.Net)
		if !hasValue(net) {
			net = clean(card.Reading)
		}
		stageWeight := clean(card.StageWeight)
		stageWeightLabel := clean(card.StageWeightLabel)
		if !hasValue(stageWeight) {
			// Older queued events may not carry the stage reading; derive it
			// from direction and final weights as a safe fallback.
			if strings.Contains(clean(card.Business), "出厂") {
				stageWeight = clean(card.Gross)
				if !hasValue(stageWeightLabel) {
					stageWeightLabel = "毛重"
				}
			} else {
				stageWeight = clean(card.Tare)
				if !hasValue(stageWeightLabel) {
					stageWeightLabel = "皮重"
				}
			}
			if !hasValue(stageWeight) {
				stageWeight = net
				stageWeightLabel = ""
			}
		}
		clauses := []string{"**" + plate + "** " + stage}
		if hasValue(stageWeight) {
			label := "回磅重量"
			if hasValue(stageWeightLabel) {
				label += "（" + stageWeightLabel + "）"
			}
			clauses = append(clauses, "**"+label+" "+stageWeight+" 吨**")
		}
		if hasValue(net) {
			clauses = append(clauses, "**"+netLabel+" "+net+" 吨**")
		}
		return strings.Join(clauses, "，") + "。"
	}
	label := clean(card.WeightLabel)
	if !hasValue(label) {
		label = "重量"
	}
	reading := clean(card.Reading)
	if !hasValue(reading) {
		reading = clean(card.Gross)
	}
	if !hasValue(reading) {
		reading = clean(card.Tare)
	}
	if !hasValue(reading) {
		return "**" + plate + "** " + stage + "。"
	}
	return "**" + plate + "** " + stage + "，**" + label + " " + reading + " 吨**。"
}
