package wecomnotify

// missingPlaceholderValue is the display value for a field unavailable at the
// current weighing stage, matching the print sheet convention.
const missingPlaceholderValue = "—"

// TextPlaceholder describes one supported custom-template placeholder for the
// configuration page. Sample is rendered from the return-weigh preview card.
type TextPlaceholder struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Sample string `json:"sample"`
}

type placeholderDef struct {
	Key   string
	Label string
	Value func(*WeighCard) string
}

func placeholderText(value string) string {
	cleaned := cleanWeightText(value)
	if !hasWeightTextValue(cleaned) {
		return missingPlaceholderValue
	}
	return cleaned
}

func placeholderWeight(value string) string {
	cleaned := cleanWeightText(value)
	if !hasWeightTextValue(cleaned) {
		return missingPlaceholderValue
	}
	return cleaned + " 吨"
}

func weightCardMaterialFull(card *WeighCard) string {
	material := cleanWeightText(card.Material)
	if hasWeightTextValue(material) {
		return material
	}
	return cleanWeightText(card.MaterialName)
}

// weightTextPlaceholders is the single registry for placeholder keys, display
// labels, rendering values and the admin page catalog.
var weightTextPlaceholders = []placeholderDef{
	{Key: "stage", Label: "阶段", Value: func(c *WeighCard) string { return placeholderText(weightCardStageName(c)) }},
	{Key: "business", Label: "业务方向", Value: func(c *WeighCard) string { return placeholderText(c.Business) }},
	{Key: "plate", Label: "车牌", Value: func(c *WeighCard) string { return placeholderText(c.Plate) }},
	{Key: "material", Label: "物料（含规格）", Value: func(c *WeighCard) string { return placeholderText(weightCardMaterialFull(c)) }},
	{Key: "materialName", Label: "基础物料名称", Value: func(c *WeighCard) string { return placeholderText(weightCardMaterial(c)) }},
	{Key: "partyLabel", Label: "往来方类型", Value: func(c *WeighCard) string { return placeholderText(c.PartyLabel) }},
	{Key: "partyName", Label: "往来方名称", Value: func(c *WeighCard) string { return placeholderText(c.PartyName) }},
	{Key: "sourceLabel", Label: "数据来源", Value: func(c *WeighCard) string { return placeholderText(c.SourceLabel) }},
	{Key: "title", Label: "磅单标题", Value: func(c *WeighCard) string { return placeholderText(c.Title) }},
	{Key: "docLabel", Label: "单号类型", Value: func(c *WeighCard) string { return placeholderText(c.DocLabel) }},
	{Key: "docNo", Label: "当前单号", Value: func(c *WeighCard) string { return placeholderText(c.DocNo) }},
	{Key: "taskNo", Label: "任务单号", Value: func(c *WeighCard) string { return placeholderText(c.TaskNo) }},
	{Key: "ticketNo", Label: "磅单号", Value: func(c *WeighCard) string { return placeholderText(c.TicketNo) }},
	{Key: "stageWeightLabel", Label: "本次称重名称", Value: func(c *WeighCard) string {
		label, _ := weightCardStageWeights(c)
		return placeholderText(label)
	}},
	{Key: "stageWeight", Label: "本次称重重量", Value: func(c *WeighCard) string {
		_, value := weightCardStageWeights(c)
		return placeholderWeight(value)
	}},
	{Key: "net", Label: "最终净重", Value: func(c *WeighCard) string { return placeholderWeight(c.Net) }},
	{Key: "netBeforeAdjustment", Label: "调整前净重", Value: func(c *WeighCard) string { return placeholderWeight(c.NetBeforeAdjustment) }},
	{Key: "adjustmentLabel", Label: "扣减/调增", Value: func(c *WeighCard) string { return placeholderText(c.AdjustmentLabel) }},
	{Key: "adjustment", Label: "扣减/调增数量", Value: func(c *WeighCard) string { return placeholderWeight(c.Adjustment) }},
	{Key: "adjustmentDetail", Label: "扣减/调增明细", Value: func(c *WeighCard) string { return placeholderText(c.AdjustmentDetail) }},
	{Key: "capturedAt", Label: "本次过磅时间", Value: func(c *WeighCard) string { return placeholderText(c.CapturedAt) }},
	{Key: "firstWeighedAt", Label: "首次称重时间", Value: func(c *WeighCard) string { return placeholderText(c.FirstWeighedAt) }},
	{Key: "secondWeighedAt", Label: "二次称重时间", Value: func(c *WeighCard) string { return placeholderText(c.SecondWeighedAt) }},
	{Key: "operator", Label: "操作员", Value: func(c *WeighCard) string { return placeholderText(c.Operator) }},
}

var placeholderByKey = func() map[string]placeholderDef {
	index := make(map[string]placeholderDef, len(weightTextPlaceholders))
	for _, def := range weightTextPlaceholders {
		index[def.Key] = def
	}
	return index
}()

// WeightTextPlaceholders returns the placeholder catalog shown on the admin
// page, including a sample value from the return-weigh preview card.
func WeightTextPlaceholders() []TextPlaceholder {
	card := previewWeighCard("second")
	out := make([]TextPlaceholder, len(weightTextPlaceholders))
	for i, def := range weightTextPlaceholders {
		out[i] = TextPlaceholder{Key: def.Key, Label: def.Label, Sample: def.Value(card)}
	}
	return out
}
