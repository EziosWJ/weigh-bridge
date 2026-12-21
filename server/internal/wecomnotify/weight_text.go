package wecomnotify

import "strings"

// markdownHardBreak forces a visible line break in WeCom markdown on mobile.
// A single newline is treated as a soft break and collapses into a space.
const markdownHardBreak = "  \n"

// conciseTextSpec declares one one-sentence template and which optional blocks
// it appends. The slice order is the simple-to-detailed order shown in the
// configuration page.
type conciseTextSpec struct {
	ID              string
	IncludeMaterial bool
	IncludeParty    bool
}

var conciseTextSpecs = []conciseTextSpec{
	{ID: TextTemplateSimple},
	{ID: TextTemplateSimpleMaterial, IncludeMaterial: true},
	{ID: TextTemplateSimpleMaterialParty, IncludeMaterial: true, IncludeParty: true},
}

// lookupTextTemplate resolves a configured template ID and reports whether it
// is valid. Detailed is always valid.
func lookupTextTemplate(value string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == TextTemplateDetailed {
		return TextTemplateDetailed, true
	}
	for _, spec := range conciseTextSpecs {
		if trimmed == spec.ID {
			return spec.ID, true
		}
	}
	return "", false
}

func conciseTextSpecFor(template string) (conciseTextSpec, bool) {
	for _, spec := range conciseTextSpecs {
		if spec.ID == template {
			return spec, true
		}
	}
	return conciseTextSpec{}, false
}

func cleanWeightText(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

func hasWeightTextValue(v string) bool { return v != "" && v != "—" }

func weightCardMaterial(card *WeighCard) string {
	material := cleanWeightText(card.MaterialName)
	if material == "" {
		material = cleanWeightText(strings.SplitN(card.Material, " / ", 2)[0])
	}
	return material
}

// formatWeightText creates the configured text template for first/second weigh
// notifications. Detailed keeps the complete useful fields; concise templates
// produce a single bold sentence with optional material and party blocks.
func formatWeightText(card *WeighCard, template string) string {
	if card == nil {
		return ""
	}
	if spec, ok := conciseTextSpecFor(normalizeTextTemplate(template)); ok {
		return formatConciseWeightText(card, spec)
	}
	return formatDetailedWeightText(card)
}

func formatDetailedWeightText(card *WeighCard) string {
	stage := cleanWeightText(card.Stage)
	if stage == "" {
		stage = "过磅"
	}
	headline := "【" + stage + "完成】"
	if source := cleanWeightText(card.SourceLabel); strings.Contains(source, "人工") {
		headline = "【" + stage + "完成·" + source + "】"
	}
	if plate := cleanWeightText(card.Plate); hasWeightTextValue(plate) {
		headline += plate
	}
	lines := []string{headline}
	if value := cleanWeightText(card.Business); hasWeightTextValue(value) {
		lines = append(lines, "业务方向："+value)
	}
	if label := cleanWeightText(card.PartyLabel); hasWeightTextValue(label) {
		if value := cleanWeightText(card.PartyName); hasWeightTextValue(value) {
			lines = append(lines, label+"："+value)
		}
	}
	if material := weightCardMaterial(card); hasWeightTextValue(material) {
		lines = append(lines, "物料："+material)
	}
	if card.StageCode == "second" {
		// Return-weigh weights keep the top-down subtraction order without
		// arithmetic symbols: gross, tare, optional deduction, final net.
		gross := cleanWeightText(card.Gross)
		tare := cleanWeightText(card.Tare)
		if hasWeightTextValue(gross) {
			lines = append(lines, "毛重："+gross+" 吨")
		}
		if hasWeightTextValue(tare) {
			lines = append(lines, "皮重："+tare+" 吨")
		}
		if adjustment := cleanWeightText(card.Adjustment); hasWeightTextValue(adjustment) {
			adjLabel := cleanWeightText(card.AdjustmentLabel)
			if !hasWeightTextValue(adjLabel) {
				adjLabel = "扣减"
			}
			lines = append(lines, adjLabel+"："+adjustment+" 吨")
		}
		netLabel := cleanWeightText(card.WeightLabel)
		if !hasWeightTextValue(netLabel) {
			netLabel = "净重"
		}
		net := cleanWeightText(card.Net)
		if !hasWeightTextValue(net) {
			net = cleanWeightText(card.Reading)
		}
		if hasWeightTextValue(net) {
			lines = append(lines, netLabel+"："+net+" 吨")
		}
		return strings.Join(lines, markdownHardBreak)
	}
	label := cleanWeightText(card.WeightLabel)
	if !hasWeightTextValue(label) {
		label = "本次读数"
	}
	if value := cleanWeightText(card.Reading); hasWeightTextValue(value) {
		lines = append(lines, label+"："+value+" 吨")
	}
	return strings.Join(lines, markdownHardBreak)
}

func formatConciseWeightText(card *WeighCard, spec conciseTextSpec) string {
	stage := cleanWeightText(card.Stage)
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
	plate := cleanWeightText(card.Plate)
	if !hasWeightTextValue(plate) {
		plate = "车辆"
	}
	clauses := []string{"**" + plate + "** " + stage}
	if spec.IncludeMaterial {
		if material := weightCardMaterial(card); hasWeightTextValue(material) {
			clauses = append(clauses, "物料 "+material)
		}
	}
	if spec.IncludeParty {
		label := cleanWeightText(card.PartyLabel)
		name := cleanWeightText(card.PartyName)
		if hasWeightTextValue(label) && hasWeightTextValue(name) {
			clauses = append(clauses, label+" "+name)
		}
	}
	if card.StageCode == "second" {
		netLabel := cleanWeightText(card.WeightLabel)
		if !hasWeightTextValue(netLabel) {
			netLabel = "净重"
		}
		net := cleanWeightText(card.Net)
		if !hasWeightTextValue(net) {
			net = cleanWeightText(card.Reading)
		}
		stageWeight := cleanWeightText(card.StageWeight)
		stageWeightLabel := cleanWeightText(card.StageWeightLabel)
		if !hasWeightTextValue(stageWeight) {
			// Older queued events may not carry the stage reading; derive it
			// from direction and final weights as a safe fallback.
			if strings.Contains(cleanWeightText(card.Business), "出厂") {
				stageWeight = cleanWeightText(card.Gross)
				if !hasWeightTextValue(stageWeightLabel) {
					stageWeightLabel = "毛重"
				}
			} else {
				stageWeight = cleanWeightText(card.Tare)
				if !hasWeightTextValue(stageWeightLabel) {
					stageWeightLabel = "皮重"
				}
			}
			if !hasWeightTextValue(stageWeight) {
				stageWeight = net
				stageWeightLabel = ""
			}
		}
		if hasWeightTextValue(stageWeight) {
			label := "回磅重量"
			if hasWeightTextValue(stageWeightLabel) {
				label += "（" + stageWeightLabel + "）"
			}
			clauses = append(clauses, "**"+label+" "+stageWeight+" 吨**")
		}
		if hasWeightTextValue(net) {
			clauses = append(clauses, "**"+netLabel+" "+net+" 吨**")
		}
		return strings.Join(clauses, "，") + "。"
	}
	label := cleanWeightText(card.WeightLabel)
	if !hasWeightTextValue(label) {
		label = "重量"
	}
	reading := cleanWeightText(card.Reading)
	if !hasWeightTextValue(reading) {
		reading = cleanWeightText(card.Gross)
	}
	if !hasWeightTextValue(reading) {
		reading = cleanWeightText(card.Tare)
	}
	if !hasWeightTextValue(reading) {
		return strings.Join(clauses, "，") + "。"
	}
	clauses = append(clauses, "**"+label+" "+reading+" 吨**")
	return strings.Join(clauses, "，") + "。"
}
