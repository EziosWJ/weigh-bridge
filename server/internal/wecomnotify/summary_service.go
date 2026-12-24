package wecomnotify

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
)

// ListSummaryRules returns all configured summary rules.
func (s *Service) ListSummaryRules(ctx context.Context) ([]SummaryRule, error) {
	if s == nil || s.repo == nil {
		return nil, ErrUnavailable
	}
	return s.repo.ListSummaryRules(ctx)
}

// SaveSummaryRule validates and persists a summary rule with optimistic locking.
func (s *Service) SaveSummaryRule(ctx context.Context, in SummaryRuleInput, e audit.Event) (SummaryRule, error) {
	if s == nil || s.repo == nil {
		return SummaryRule{}, ErrUnavailable
	}
	name := strings.TrimSpace(in.Name)
	pushTime := strings.TrimSpace(in.PushTime)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return SummaryRule{}, ErrInvalid
	}
	if in.CutoverHour < 0 || in.CutoverHour > 23 {
		return SummaryRule{}, ErrInvalid
	}
	pushMinutes, ok := parsePushTime(pushTime)
	if !ok || pushMinutes < in.CutoverHour*60 {
		return SummaryRule{}, ErrInvalid
	}
	if in.ID < 0 || (in.ID != 0 && in.Version < 1) {
		return SummaryRule{}, ErrInvalid
	}
	if in.MaterialID != nil && *in.MaterialID <= 0 {
		return SummaryRule{}, ErrInvalid
	}
	in.Name = name
	in.PushTime = pushTime
	e.Action = "wecom-summary-rule.save"
	e.Resource = "weighing.wecom.summary"
	material := "all"
	if in.MaterialID != nil {
		material = "material"
	}
	e.Summary = "ruleId=" + strconv.FormatInt(in.ID, 10) + " enabled=" + boolText(in.Enabled) + " material=" + material +
		" cutoverHour=" + strconv.Itoa(in.CutoverHour) + " pushTime=" + pushTime
	return s.repo.SaveSummaryRule(ctx, in, e.Metadata.ActorID, s.now().UTC(), e)
}

// DeleteSummaryRule deletes one summary rule with version checking.
func (s *Service) DeleteSummaryRule(ctx context.Context, id, version int64, e audit.Event) error {
	if s == nil || s.repo == nil {
		return ErrUnavailable
	}
	if id <= 0 || version < 1 {
		return ErrInvalid
	}
	e.Action = "wecom-summary-rule.delete"
	e.Resource = "weighing.wecom.summary"
	e.Summary = "ruleId=" + strconv.FormatInt(id, 10)
	return s.repo.DeleteSummaryRule(ctx, id, version, s.now().UTC(), e)
}
