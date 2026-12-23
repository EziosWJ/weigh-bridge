package wecomnotify

// previewWeighCard returns deterministic sample data for the configuration
// page preview, including a deduction case on return weigh.
func previewWeighCard(stage string) *WeighCard {
	if stage == "first" {
		return &WeighCard{
			StageCode: "first", Stage: "首磅", Business: "入厂卸货", Plate: "晋A12345",
			Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
			DocLabel: "任务单号", DocNo: "RW-20261221-0001",
			WeightLabel: "毛重", Reading: "30.125", StageWeightLabel: "毛重", StageWeight: "30.125",
			Gross: "30.125", Tare: "—", Net: "—",
			CapturedAt: "2026-12-21 08:00:00", SourceLabel: "系统采集数据",
			TaskNo: "RW-20261221-0001", Operator: "张三", FirstWeighedAt: "2026-12-21 08:00:00",
		}
	}
	return &WeighCard{
		StageCode: "second", Stage: "回磅", Business: "入厂卸货", Plate: "晋A12345",
		Material: "高粱 / 一级", MaterialName: "高粱", PartyLabel: "供货方", PartyName: "供货方甲",
		DocLabel: "磅单号", DocNo: "GB20261221-0001",
		WeightLabel: "净重", Reading: "17", StageWeightLabel: "皮重", StageWeight: "12.5",
		Gross: "31", Tare: "12.5", NetBeforeAdjustment: "18.5",
		AdjustmentLabel: "扣减", Adjustment: "1.5",
		AdjustmentDetail: "水分 1 吨、杂质 0.5 吨", Net: "17",
		CapturedAt: "2026-12-21 08:30:00", SourceLabel: "系统采集数据",
		TaskNo: "RW-20261221-0001", TicketNo: "GB20261221-0001", Title: "酒厂过磅单",
		Operator: "张三", FirstWeighedAt: "2026-12-21 08:00:00", SecondWeighedAt: "2026-12-21 08:30:00",
	}
}
