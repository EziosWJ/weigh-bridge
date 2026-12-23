package wecomnotify

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxCustomTextTemplateRunes = 2000

// DefaultCustomTextTemplate is the starting draft shown when an admin switches
// to the custom text template. It is owned by the server so the template copy
// and placeholder validation live together.
const DefaultCustomTextTemplate = `各位，{{plate}} 已完成{{stage}}：
物料：{{materialName}}
{{stageWeightLabel}}：{{stageWeight}}
净重：{{net}}`

func templateValidationError(format string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrInvalid, fmt.Sprintf(format, args...))
}

// weightTextPlan is the compiled rendering plan resolved from the saved
// notification configuration. Presets delegate to the fixed formatters;
// custom templates use the placeholder engine.
type weightTextPlan struct {
	preset string
	custom *compiledWeightTextTemplate
}

func compileWeightTextPlan(mode, customSource string) (weightTextPlan, error) {
	template, err := normalizeTextTemplateInput(mode)
	if err != nil {
		return weightTextPlan{}, err
	}
	if template != TextTemplateCustom {
		// Presets ignore the editable draft; switching back to a preset must
		// keep working even when the stored draft is invalid.
		return weightTextPlan{preset: template}, nil
	}
	source, err := normalizeCustomTextTemplateSource(customSource)
	if err != nil {
		return weightTextPlan{}, err
	}
	compiled, err := parseWeightTextTemplate(source)
	if err != nil {
		return weightTextPlan{}, err
	}
	return weightTextPlan{custom: compiled}, nil
}

func (p weightTextPlan) Render(card *WeighCard) string {
	if card == nil {
		return ""
	}
	if p.custom != nil {
		if text := p.custom.Render(card); strings.TrimSpace(text) != "" {
			return text
		}
		// A template whose lines are all omitted for this stage (for example a
		// lone {{ticketNo}} on first weigh) must never send an empty message.
		return formatDetailedWeightText(card)
	}
	if p.preset == "" {
		p.preset = TextTemplateDetailed
	}
	return formatWeightText(card, p.preset)
}

// normalizeCustomTextTemplateSource normalizes line endings and enforces the
// storage limits for the editable template draft. Placeholder syntax is
// validated only when the custom template is selected.
func normalizeCustomTextTemplateSource(raw string) (string, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if utf8.RuneCountInString(normalized) > maxCustomTextTemplateRunes {
		return "", templateValidationError("自定义文字模板不能超过 %d 个字符", maxCustomTextTemplateRunes)
	}
	for _, r := range normalized {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", templateValidationError("自定义文字模板包含非法控制字符")
		}
	}
	return normalized, nil
}

type customTemplateSegment struct {
	literal string
	value   func(*WeighCard) string // nil for literal text
}

type customTemplateLine struct {
	segments []customTemplateSegment
}

type compiledWeightTextTemplate struct {
	lines []customTemplateLine
}

// parseWeightTextTemplate compiles a normalized custom template. A line whose
// placeholders all resolve to missing values is omitted on render.
func parseWeightTextTemplate(source string) (*compiledWeightTextTemplate, error) {
	if strings.TrimSpace(source) == "" {
		return nil, templateValidationError("请填写自定义文字模板")
	}
	rawLines := strings.Split(source, "\n")
	for i := range rawLines {
		rawLines[i] = strings.TrimRight(rawLines[i], " \t")
	}
	start, end := 0, len(rawLines)
	for start < end && strings.TrimSpace(rawLines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(rawLines[end-1]) == "" {
		end--
	}
	if start == end {
		return nil, templateValidationError("请填写自定义文字模板")
	}
	lines := make([]customTemplateLine, 0, end-start)
	for _, raw := range rawLines[start:end] {
		segments, err := parseCustomTemplateLine(raw)
		if err != nil {
			return nil, err
		}
		lines = append(lines, customTemplateLine{segments: segments})
	}
	return &compiledWeightTextTemplate{lines: lines}, nil
}

func parseCustomTemplateLine(line string) ([]customTemplateSegment, error) {
	segments := make([]customTemplateSegment, 0, 4)
	rest := line
	for {
		open := strings.Index(rest, "{{")
		if open < 0 {
			if rest != "" {
				segments = append(segments, customTemplateSegment{literal: rest})
			}
			return segments, nil
		}
		if open > 0 {
			segments = append(segments, customTemplateSegment{literal: rest[:open]})
			rest = rest[open:]
		}
		closeIdx := strings.Index(rest, "}}")
		if closeIdx < 0 {
			return nil, templateValidationError("占位符未闭合：%s", rest)
		}
		rawToken := rest[2:closeIdx]
		key := strings.TrimSpace(rawToken)
		if !validPlaceholderKey(key) {
			return nil, templateValidationError("占位符格式错误：{{%s}}", rawToken)
		}
		def, ok := placeholderByKey[key]
		if !ok {
			return nil, templateValidationError("未知占位符：{{%s}}", key)
		}
		segments = append(segments, customTemplateSegment{value: def.Value})
		rest = rest[closeIdx+2:]
	}
}

func validPlaceholderKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if i == 0 {
			if !letter {
				return false
			}
			continue
		}
		if !letter && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func (t *compiledWeightTextTemplate) Render(card *WeighCard) string {
	if t == nil || card == nil {
		return ""
	}
	lines := make([]string, 0, len(t.lines))
	for _, line := range t.lines {
		var builder strings.Builder
		hasPlaceholder := false
		hasValue := false
		for _, segment := range line.segments {
			if segment.value == nil {
				builder.WriteString(segment.literal)
				continue
			}
			hasPlaceholder = true
			value := segment.value(card)
			if value != missingPlaceholderValue {
				hasValue = true
			}
			builder.WriteString(value)
		}
		if hasPlaceholder && !hasValue {
			continue
		}
		lines = append(lines, builder.String())
	}
	return strings.Join(lines, markdownHardBreak)
}
