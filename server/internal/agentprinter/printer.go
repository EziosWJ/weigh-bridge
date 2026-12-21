// Package agentprinter renders and submits the compact SK-820 paper view.
package agentprinter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	_ "embed"
)

type Field struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Note is only used by weighing-compact-v3; it is ignored by older layouts.
	Note string `json:"note,omitempty"`
}
type Sheet struct {
	CalibrationPattern bool        `json:"calibrationPattern,omitempty"`
	Template           string      `json:"template"`
	Width              int         `json:"widthMm"`
	Height             int         `json:"heightMm"`
	Title              string      `json:"title"`
	Marks              []string    `json:"marks"`
	Rows               [][]Field   `json:"rows"`
	Calibration        Calibration `json:"calibration,omitzero"`
}
type Calibration struct {
	WidthMM      int     `json:"printWidthMm"`
	OffsetXMM    int     `json:"offsetXmm"`
	OffsetYMM    int     `json:"offsetYmm"`
	FormLengthMM float64 `json:"formLengthMm"`
	Scale        float64 `json:"printScale,omitempty"`
}

// WeightCard is the structured input for the WeCom weighing notification card.
type WeightCard struct {
	StageCode        string `json:"stageCode"`
	Stage            string `json:"stage"`
	Business         string `json:"business"`
	Plate            string `json:"plate"`
	Material         string `json:"material"`
	PartyLabel       string `json:"partyLabel"`
	PartyName        string `json:"partyName"`
	DocLabel         string `json:"docLabel"`
	DocNo            string `json:"docNo"`
	WeightLabel      string `json:"weightLabel"`
	Reading          string `json:"reading"`
	Gross            string `json:"gross"`
	Tare             string `json:"tare"`
	AdjustmentLabel  string `json:"adjustmentLabel,omitempty"`
	Adjustment       string `json:"adjustment,omitempty"`
	AdjustmentDetail string `json:"adjustmentDetail,omitempty"`
	Net              string `json:"net"`
	CapturedAt       string `json:"capturedAt"`
	SourceLabel      string `json:"sourceLabel"`
}
type Request struct {
	AttemptID int64 `json:"attemptId"`
	Ticket    struct {
		PrintSheet *Sheet `json:"printSheet"`
	} `json:"ticket"`
}

//go:embed render.py
var renderScript string

// Prepare validates the view and strips control characters before rendering.
func Prepare(s *Sheet) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("unsupported print sheet")
	}
	legacy := s.Template == "weighing-compact-v1" && s.Width == 210 && s.Height == 99 && len(s.Rows) == 5
	v2 := s.Template == "weighing-compact-v2" && s.Width == 241 && s.Height == 93 && (len(s.Rows) == 6 || s.CalibrationPattern && len(s.Rows) == 5)
	v3 := s.Template == "weighing-compact-v3" && s.Width == 241 && s.Height == 93 && len(s.Rows) == 6
	notice := s.Template == "weighing-notice" && s.Width == 0 && s.Height == 0 && len(s.Rows) >= 1 && len(s.Rows) <= 20 && len(s.Marks) <= 4
	chatCard := s.Template == "weighing-chat-card" && s.Width == 0 && s.Height == 0 && len(s.Rows) >= 1 && len(s.Rows) <= 20 && len(s.Marks) <= 4
	if !legacy && !v2 && !v3 && !notice && !chatCard {
		return nil, fmt.Errorf("unsupported print sheet")
	}
	if (notice || chatCard) && (len([]rune(s.Title)) > 200 || len([]rune(strings.Join(s.Marks, ""))) > 400) {
		return nil, fmt.Errorf("card heading too long")
	}
	clean := func(text string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, text)
	}
	copySheet := *s
	copySheet.Title = clean(s.Title)
	copySheet.Marks = append([]string{}, s.Marks...)
	for i := range copySheet.Marks {
		copySheet.Marks[i] = clean(copySheet.Marks[i])
	}
	copySheet.Rows = make([][]Field, len(s.Rows))
	for i, row := range s.Rows {
		if len(row) < 1 || len(row) > 3 {
			return nil, fmt.Errorf("unsupported cell count")
		}
		if notice && len(row) != 1 {
			return nil, fmt.Errorf("unsupported cell count")
		}
		copySheet.Rows[i] = make([]Field, len(row))
		for j, f := range row {
			switch {
			case notice:
				if len([]rune(f.Label)) > 100 || len([]rune(f.Value)) > 2000 || len([]rune(f.Note)) > 500 {
					return nil, fmt.Errorf("field too long")
				}
			case chatCard:
				if len([]rune(f.Label)) > 100 || len([]rune(f.Value)) > 1000 || len([]rune(f.Note)) > 500 {
					return nil, fmt.Errorf("field too long")
				}
			default:
				if len([]rune(f.Label))+len([]rune(f.Value)) > 200 || len([]rune(f.Note)) > 500 {
					return nil, fmt.Errorf("field too long")
				}
			}
			copySheet.Rows[i][j] = Field{Label: clean(f.Label), Value: clean(f.Value), Note: clean(f.Note)}
		}
	}
	return json.Marshal(copySheet)
}

// Render rasterizes text and solid table borders together so CJK device font
// metrics cannot misalign the columns. Pillow/font availability is checked onsite.
func Render(ctx context.Context, s *Sheet) ([]byte, error) {
	if s == nil || (s.Template != "weighing-compact-v1" && s.Template != "weighing-compact-v2" && s.Template != "weighing-compact-v3") {
		return nil, fmt.Errorf("unsupported print sheet")
	}
	input, err := Prepare(s)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "python3", "-c", renderScript)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("render: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// PrepareWeightCard validates and cleans a structured weighing card payload.
func PrepareWeightCard(card *WeightCard) ([]byte, error) {
	if card == nil {
		return nil, fmt.Errorf("unsupported weight card")
	}
	clean := func(text string, maxRunes int) (string, error) {
		if len([]rune(text)) > maxRunes {
			return "", fmt.Errorf("weight card field too long")
		}
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, text), nil
	}
	c := *card
	if c.StageCode != "first" && c.StageCode != "second" {
		return nil, fmt.Errorf("unsupported weight card stage")
	}
	fields := []struct {
		value *string
		max   int
	}{
		{&c.Stage, 20}, {&c.Business, 40}, {&c.Plate, 40}, {&c.Material, 160},
		{&c.PartyLabel, 30}, {&c.PartyName, 160}, {&c.DocLabel, 30}, {&c.DocNo, 120},
		{&c.WeightLabel, 20}, {&c.Reading, 40}, {&c.Gross, 40}, {&c.Tare, 40},
		{&c.AdjustmentLabel, 20}, {&c.Adjustment, 40}, {&c.AdjustmentDetail, 500}, {&c.Net, 40},
		{&c.CapturedAt, 40}, {&c.SourceLabel, 40},
	}
	for _, field := range fields {
		cleaned, err := clean(*field.value, field.max)
		if err != nil {
			return nil, err
		}
		*field.value = cleaned
	}
	if strings.TrimSpace(c.Stage) == "" || strings.TrimSpace(c.Reading) == "" {
		return nil, fmt.Errorf("weight card missing stage or reading")
	}
	if strings.TrimSpace(c.WeightLabel) == "" {
		c.WeightLabel = "本次读数"
	}
	return json.Marshal(struct {
		Template string `json:"template"`
		WeightCard
	}{Template: "weighing-weight-card", WeightCard: c})
}

// RenderPNG rasterizes the sheet as a PNG for chat delivery. The same
// Pillow/Noto renderer and overflow checks used for paper apply, so an image
// sent to employees never silently truncates a field.
func RenderPNG(ctx context.Context, s *Sheet) ([]byte, error) {
	input, err := Prepare(s)
	if err != nil {
		return nil, err
	}
	return renderPNG(ctx, input)
}

// RenderWeightCardPNG rasterizes a structured weighing notification card.
func RenderWeightCardPNG(ctx context.Context, card *WeightCard) ([]byte, error) {
	input, err := PrepareWeightCard(card)
	if err != nil {
		return nil, err
	}
	return renderPNG(ctx, input)
}

func renderPNG(ctx context.Context, input []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "python3", "-c", renderScript, "--png")
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("render png: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	config, err := png.DecodeConfig(bytes.NewReader(out))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nil, fmt.Errorf("render png: invalid PNG output")
	}
	return out, nil
}

// Submit reserves the attempt durably BEFORE invoking lp. A crash or lp error
// leaves an uncertain attempt reserved; neither restart nor duplicate resubmits it.
func Submit(ctx context.Context, dir, queue string, req Request, data []byte) (string, error) {
	if req.AttemptID < 1 {
		return "", fmt.Errorf("invalid attempt ID")
	}
	if len(data) == 0 {
		return "", fmt.Errorf("empty print data")
	}
	var err error
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("attempt-%d.json", req.AttemptID))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return "", fmt.Errorf("attempt already reserved; inspect existing CUPS job")
	}
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(req)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	err = d.Sync()
	_ = d.Close()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "lp", "-d", queue, "-o", "raw", "-n", "1", "-t", fmt.Sprintf("weighbridge-attempt-%d", req.AttemptID))
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.CombinedOutput()
	result := strings.TrimSpace(string(output))
	_ = os.WriteFile(path+".cups", []byte(fmt.Sprintf("%s\nerror=%v\n", result, err)), 0600)
	if err != nil {
		return result, fmt.Errorf("lp outcome uncertain: %w", err)
	}
	return result, nil
}
