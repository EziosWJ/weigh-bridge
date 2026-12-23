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
// is valid. Detailed and custom are always valid; custom source validation is
// handled by compileWeightTextPlan.
func lookupTextTemplate(value string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == TextTemplateDetailed || trimmed == TextTemplateCustom {
		return trimmed, true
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

func weightCardStageName(card *WeighCard) string {
	if stage := cleanWeightText(card.Stage); hasWeightTextValue(stage) {
		return stage
	}
	if card.StageCode == "second" {
		return "回磅"
	}
	return "首磅"
}

func weightCardStageIsSecond(card *WeighCard) bool {
	if card.StageCode != "" {
		return card.StageCode == "second"
	}
	return cleanWeightText(card.Stage) == "回磅"
}

func weightCardDirectionIsOutbound(card *WeighCard) bool {
	return strings.Contains(cleanWeightText(card.Business), "出厂")
}

func weightCardStageWeightLabel(card *WeighCard) string {
	outbound := weightCardDirectionIsOutbound(card)
	second := weightCardStageIsSecond(card)
	if (outbound && second) || (!outbound && !second) {
		return "毛重"
	}
	return "皮重"
}

// weightCardStageWeights resolves the actual reading label and value for the
// current weighing stage. Newer snapshots carry stageWeight directly; older
// queued events fall back using the stage, business direction and stored
// weights.
func weightCardStageWeights(card *WeighCard) (label, value string) {
	label = cleanWeightText(card.StageWeightLabel)
	value = cleanWeightText(card.StageWeight)
	if hasWeightTextValue(value) {
		if !hasWeightTextValue(label) {
			label = weightCardStageWeightLabel(card)
		}
		return label, value
	}
	if !weightCardStageIsSecond(card) {
		// A first-weigh legacy snapshot stores its reading in WeightLabel and
		// Reading; derive the label from direction when it was not recorded.
		label = cleanWeightText(card.WeightLabel)
		if !hasWeightTextValue(label) {
			label = weightCardStageWeightLabel(card)
		}
		value = cleanWeightText(card.Reading)
		if !hasWeightTextValue(value) {
			if weightCardStageWeightLabel(card) == "毛重" {
				value = cleanWeightText(card.Gross)
			} else {
				value = cleanWeightText(card.Tare)
			}
		}
		if !hasWeightTextValue(value) {
			return "", ""
		}
		return label, value
	}
	net := cleanWeightText(card.Net)
	if !hasWeightTextValue(net) {
		net = cleanWeightText(card.Reading)
	}
	if weightCardDirectionIsOutbound(card) {
		value = cleanWeightText(card.Gross)
		if !hasWeightTextValue(label) {
			label = "毛重"
		}
	} else {
		value = cleanWeightText(card.Tare)
		if !hasWeightTextValue(label) {
			label = "皮重"
		}
	}
	if !hasWeightTextValue(value) {
		value = net
		label = ""
	}
	return label, value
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
	stage := weightCardStageName(card)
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
		stageWeightLabel, stageWeight := weightCardStageWeights(card)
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
