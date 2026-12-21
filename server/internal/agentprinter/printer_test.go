package agentprinter

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func sheet() *Sheet {
	return &Sheet{Template: "weighing-compact-v1", Width: 210, Height: 99, Title: "酒厂过磅单", Rows: [][]Field{{{Label: "单号", Value: "WB123"}, {Label: "净重（吨）", Value: "5.25"}}, {{Label: "物料", Value: "豌豆"}}, {{Label: "毛重", Value: "50"}}, {{Label: "时间", Value: "2026-10-19"}}, {{Label: "签字", Value: "___"}}}}
}
func TestPrepareChineseAndNoControlInjection(t *testing.T) {
	s := sheet()
	s.Title += "\x1b@\f"
	data, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Sheet
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Rows[0][1].Value != "5.25" || strings.ContainsAny(decoded.Title, "\x1b\f") {
		t.Fatalf("unexpected content %s", data)
	}
	if s.Title == decoded.Title {
		t.Fatal("original snapshot was mutated")
	}
}
func TestOversizeRefused(t *testing.T) {
	s := sheet()
	s.Rows[0][0].Value = strings.Repeat("长", 201)
	if _, err := Prepare(s); err == nil {
		t.Fatal("expected overflow rejection")
	}
}
func TestSubmitDoesNotRepeatAcrossCallsOrFailure(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "uncertain"}[failed], func(t *testing.T) {
			dir := t.TempDir()
			bin := t.TempDir()
			marker := filepath.Join(bin, "calls")
			script := "#!/bin/sh\ncat >/dev/null\necho called >> '" + marker + "'\necho request-id-123\n"
			if failed {
				script += "exit 1\n"
			}
			if err := os.WriteFile(filepath.Join(bin, "lp"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			req := Request{AttemptID: 12}
			req.Ticket.PrintSheet = sheet()
			_, err := Submit(context.Background(), dir, "test", req, []byte("rendered table"))
			if (err != nil) != failed {
				t.Fatalf("unexpected first outcome %v", err)
			}
			if _, err := Submit(context.Background(), dir, "test", req, []byte("rendered table")); err == nil {
				t.Fatal("duplicate accepted")
			}
			calls, err := os.ReadFile(marker)
			if err != nil || string(calls) != "called\n" {
				t.Fatalf("calls %q %v", calls, err)
			}
		})
	}
}

func TestCanonicalServerURLKeepsConnectionAddressStable(t *testing.T) {
	first, err := CanonicalServerURL("http://server.example/")
	if err != nil {
		t.Fatal(err)
	}
	same, err := CanonicalServerURL("http://SERVER.example:80")
	if err != nil || same != first {
		t.Fatalf("equivalent URL changed: %q %v", same, err)
	}
	if _, err := CanonicalServerURL("http://server.example/?new=1"); err == nil {
		t.Fatal("query parameters accepted")
	}
}

func TestPrepareContinuousPaperAndLegacyCompatibility(t *testing.T) {
	s := sheet()
	s.Template, s.Width, s.Height = "weighing-compact-v2", 241, 93
	s.Rows = append([][]Field{{{Label: "单号", Value: "GB-NEW-9a6735f61d3b803e078773473802c348"}}}, s.Rows...)
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	s.Template = "weighing-compact-v3"
	s.Rows[3][0].Note = "扣前净重 20 吨；已扣：水分 0.15 吨、杂质 0.09 吨，合计 0.24 吨"
	data, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Sheet
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Rows[3][0].Note != s.Rows[3][0].Note {
		t.Fatalf("note lost: %+v", decoded.Rows[3][0])
	}
	s.Height = 297
	if _, err := Prepare(s); err == nil {
		t.Fatal("A4 height accepted for one continuous-paper section")
	}
	if _, err := Prepare(sheet()); err != nil {
		t.Fatalf("legacy sheet no longer accepted: %v", err)
	}
}

func noticeSheet(reason string) *Sheet {
	return &Sheet{
		Template: "weighing-notice", Title: "过磅单已作废",
		Marks: []string{"系统自动通知", "作废通知"},
		Rows: [][]Field{
			{{Label: "磅单号", Value: "GB001"}},
			{{Label: "作废原因", Value: reason}},
		},
	}
}

func TestPrepareNoticeAllowsTwoThousandRuneReason(t *testing.T) {
	reason := strings.Repeat("因", 1999) + "\x1b"
	if utf8.RuneCountInString(reason) != 2000 {
		t.Fatalf("fixture rune count = %d", utf8.RuneCountInString(reason))
	}
	data, err := Prepare(noticeSheet(reason))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Sheet
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(decoded.Rows[1][0].Value, "\x1b") {
		t.Fatalf("control character not stripped: %q", decoded.Rows[1][0].Value)
	}
	if _, err := Prepare(noticeSheet(reason + "多")); err == nil {
		t.Fatal("overlong notice reason accepted")
	}
	multi := noticeSheet("原因")
	multi.Rows[0] = append(multi.Rows[0], Field{Label: "附加", Value: "x"})
	if _, err := Prepare(multi); err == nil {
		t.Fatal("multi-field notice row accepted")
	}
	// A zero-height notice is only valid for the notice template.
	bad := noticeSheet("原因")
	bad.Template = "weighing-compact-v3"
	if _, err := Prepare(bad); err == nil {
		t.Fatal("notice template escaped validation")
	}
}

func TestRenderPNGProducesDecodableImages(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	if err := exec.Command("python3", "-c", "import PIL").Run(); err != nil {
		t.Skip("Pillow not installed for python3")
	}
	font := os.Getenv("WEIGHBRIDGE_PRINT_FONT")
	if font == "" {
		font = "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"
	}
	if _, err := os.Stat(font); err != nil {
		t.Skipf("CJK font not available: %s", font)
	}
	weightCard := &Sheet{
		Template: "weighing-compact-v3", Width: 241, Height: 93, Title: "过磅重量读数",
		Marks:       []string{"系统采集数据", "首磅"},
		Calibration: Calibration{WidthMM: 175, FormLengthMM: 93, Scale: 1},
		Rows: [][]Field{
			{{Label: "单号", Value: "RW001"}},
			{{Label: "车牌", Value: "晋A12345"}, {Label: "业务", Value: "入厂卸货"}, {Label: "阶段", Value: "首磅"}},
			{{Label: "供货方", Value: "某厂"}, {Label: "物料", Value: "高粱 / 一级"}},
			{{Label: "本次读数（吨）", Value: "30.12"}},
			{{Label: "毛重（吨）", Value: "30.12"}, {Label: "皮重（吨）", Value: "—"}, {Label: "净重（吨）", Value: "—"}},
			{{Label: "采集时间", Value: "2026-10-19 20:29:05"}, {Label: "操作员", Value: "管理员"}},
		},
	}
	chatCard := &Sheet{
		Template: "weighing-chat-card", Title: "过磅重量读数",
		Marks: []string{"系统采集数据", "首磅完成"},
		Rows: [][]Field{
			{{Label: "单号", Value: "RW001"}},
			{{Label: "车牌", Value: "晋A12345"}, {Label: "业务", Value: "入厂卸货"}, {Label: "阶段", Value: "首磅"}},
			{{Label: "本次读数（吨）", Value: "30.12"}},
		},
	}
	notice := noticeSheet(strings.Repeat("原因说明", 500))
	for name, sheet := range map[string]*Sheet{"weight-card": weightCard, "chat-card": chatCard, "notice": notice} {
		t.Run(name, func(t *testing.T) {
			data, err := RenderPNG(context.Background(), sheet)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
				t.Fatalf("output is not a PNG (%d bytes)", len(data))
			}
			if len(data) > 2<<20 {
				t.Fatalf("PNG exceeds cloud media limit: %d bytes", len(data))
			}
		})
	}
}

func TestPrepareWeightCardValidatesAndCleansFields(t *testing.T) {
	card := &WeightCard{
		StageCode: "first", Stage: "首磅", Business: "入厂卸货", Plate: "晋A12345",
		Material: "高粱 / 一级", PartyLabel: "供货方", PartyName: "供货方甲",
		DocLabel: "任务单号", DocNo: "RW-001\x1b", WeightLabel: "毛重", Reading: "30.125",
		Gross: "30.125", Tare: "—", Net: "—", AdjustmentLabel: "扣减", Adjustment: "1.5",
		AdjustmentDetail: "水分 1 吨、杂质 0.5 吨", CapturedAt: "2026-12-21 08:00:00",
		SourceLabel: "系统采集数据",
	}
	data, err := PrepareWeightCard(card)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Template   string `json:"template"`
		StageCode  string `json:"stageCode"`
		DocNo      string `json:"docNo"`
		SourceText string `json:"sourceLabel"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Template != "weighing-weight-card" || decoded.StageCode != "first" || decoded.DocNo != "RW-001 " {
		t.Fatalf("decoded = %+v", decoded)
	}
	bad := *card
	bad.StageCode = "unknown"
	if _, err := PrepareWeightCard(&bad); err == nil {
		t.Fatal("unknown stage code accepted")
	}
	bad = *card
	bad.Reading = ""
	if _, err := PrepareWeightCard(&bad); err == nil {
		t.Fatal("missing reading accepted")
	}
	bad = *card
	bad.Material = strings.Repeat("料", 161)
	if _, err := PrepareWeightCard(&bad); err == nil {
		t.Fatal("overlong material accepted")
	}
	bad = *card
	bad.AdjustmentDetail = strings.Repeat("扣", 501)
	if _, err := PrepareWeightCard(&bad); err == nil {
		t.Fatal("overlong adjustment detail accepted")
	}
}

func TestRenderWeightCardPNGProducesDecodableImage(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	if err := exec.Command("python3", "-c", "import PIL").Run(); err != nil {
		t.Skip("Pillow not installed for python3")
	}
	font := os.Getenv("WEIGHBRIDGE_PRINT_FONT")
	if font == "" {
		for _, candidate := range []string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			os.Getenv("HOME") + "/.fonts/NotoSansCJK-Regular.ttc",
			os.Getenv("HOME") + "/.fonts/NotoSansSC-Regular.ttf",
		} {
			if _, err := os.Stat(candidate); err == nil {
				font = candidate
				break
			}
		}
	}
	if font == "" {
		t.Skip("CJK font not available")
	}
	card := &WeightCard{
		StageCode: "second", Stage: "回磅", Business: "出厂装货", Plate: "晋A12345",
		Material: "高粱 / 一级", PartyLabel: "收货方", PartyName: "收货方甲",
		DocLabel: "磅单号", DocNo: "GB001", WeightLabel: "净重", Reading: "17",
		Gross: "31", Tare: "12.5", AdjustmentLabel: "扣减", Adjustment: "1.5",
		AdjustmentDetail: "水分 1 吨、杂质 0.5 吨", Net: "17", CapturedAt: "2026-12-21 09:00:00",
		SourceLabel: "系统采集数据",
	}
	data, err := RenderWeightCardPNG(context.Background(), card)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("output is not a PNG (%d bytes)", len(data))
	}
	if len(data) > 2<<20 {
		t.Fatalf("PNG exceeds media limit: %d bytes", len(data))
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 1240 || config.Height <= 600 {
		t.Fatalf("weight card PNG config = %+v, err=%v", config, err)
	}
}
