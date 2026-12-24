package wecomnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const (
	defaultSummaryPollInterval = 30 * time.Second
	defaultSummaryCatchUp      = 12 * time.Hour
	summaryPartyLimit          = 5
)

var summaryZone = time.FixedZone("Asia/Shanghai", 8*60*60)

// parsePushTime parses a local HH:MM push time into minutes after midnight.
func parsePushTime(value string) (int, bool) {
	if len(value) != 5 || value[2] != ':' {
		return 0, false
	}
	hour, errHour := strconv.Atoi(value[:2])
	minute, errMinute := strconv.Atoi(value[3:])
	if errHour != nil || errMinute != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, false
	}
	if value[0] < '0' || value[0] > '9' || value[1] < '0' || value[1] > '9' || value[3] < '0' || value[3] > '9' || value[4] < '0' || value[4] > '9' {
		return 0, false
	}
	return hour*60 + minute, true
}

func formatPushTime(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

// summarySchedule resolves the most recently completed business day for a
// rule at now. Business date D covers [D cutover_hour:00, D+1 cutover_hour:00)
// in Asia/Shanghai and is pushed at push_time on day D+1.
func summarySchedule(rule SummaryRule, now time.Time) (businessDate string, windowStart, windowEnd, pushAt time.Time, ok bool) {
	pushMinutes, valid := parsePushTime(rule.PushTime)
	if !valid || rule.CutoverHour < 0 || rule.CutoverHour > 23 || pushMinutes < rule.CutoverHour*60 {
		return "", time.Time{}, time.Time{}, time.Time{}, false
	}
	cutover := time.Duration(rule.CutoverHour) * time.Hour
	local := now.In(summaryZone)
	businessToday := local.Add(-cutover)
	bizDate := time.Date(businessToday.Year(), businessToday.Month(), businessToday.Day(), 0, 0, 0, 0, summaryZone)
	completed := bizDate.AddDate(0, 0, -1)
	windowStart = time.Date(completed.Year(), completed.Month(), completed.Day(), rule.CutoverHour, 0, 0, 0, summaryZone)
	windowEnd = time.Date(bizDate.Year(), bizDate.Month(), bizDate.Day(), rule.CutoverHour, 0, 0, 0, summaryZone)
	pushAt = time.Date(bizDate.Year(), bizDate.Month(), bizDate.Day(), pushMinutes/60, pushMinutes%60, 0, 0, summaryZone)
	return completed.Format("2006-01-02"), windowStart, windowEnd, pushAt, true
}

// SummaryEventKey is the idempotency key of one rule and one business date.
func SummaryEventKey(ruleID int64, businessDate string) string {
	return fmt.Sprintf("wecom-summary:%d:%s", ruleID, businessDate)
}

// SummaryStore is the persistence required by the summary scheduler.
type SummaryStore interface {
	LoadConfig(ctx context.Context) (BotConfig, error)
	ListSummaryRules(ctx context.Context) ([]SummaryRule, error)
	HasSummaryEvent(ctx context.Context, eventKey string) (bool, error)
	SummaryStats(ctx context.Context, rule SummaryRule, from, to time.Time) (SummaryCard, error)
	EnqueueSummaryEvent(ctx context.Context, rule SummaryRule, card SummaryCard, at time.Time) error
}

// SummaryScheduler enqueues scheduled summary events into the existing WeCom
// notification outbox. It never sends messages directly.
type SummaryScheduler struct {
	Store        SummaryStore
	Now          func() time.Time
	PollInterval time.Duration
	CatchUp      time.Duration
	Logger       *slog.Logger
}

func (s *SummaryScheduler) applyDefaults() {
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.PollInterval <= 0 {
		s.PollInterval = defaultSummaryPollInterval
	}
	if s.CatchUp <= 0 {
		s.CatchUp = defaultSummaryCatchUp
	}
	if s.Logger == nil {
		s.Logger = slog.Default()
	}
}

// Run polls until ctx is cancelled.
func (s *SummaryScheduler) Run(ctx context.Context) {
	s.applyDefaults()
	ticker := time.NewTicker(s.PollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.RunOnce(ctx, s.Now()); err != nil && ctx.Err() == nil {
			s.Logger.Error("企业微信汇总简报调度失败", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce evaluates all enabled rules at now and enqueues due summaries.
func (s *SummaryScheduler) RunOnce(ctx context.Context, now time.Time) error {
	s.applyDefaults()
	cfg, err := s.Store.LoadConfig(ctx)
	if err != nil {
		return err
	}
	if !cfg.Enabled || strings.TrimSpace(cfg.ChatID) == "" {
		return nil
	}
	rules, err := s.Store.ListSummaryRules(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if err := s.enqueueRule(ctx, rule, now); err != nil {
			s.Logger.Warn("企业微信汇总简报入队失败", "rule_id", rule.ID, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *SummaryScheduler) enqueueRule(ctx context.Context, rule SummaryRule, now time.Time) error {
	businessDate, windowStart, windowEnd, pushAt, ok := summarySchedule(rule, now)
	if !ok {
		return errors.New("汇总规则时间配置无效")
	}
	if now.Before(pushAt) || now.Sub(pushAt) > s.CatchUp {
		return nil
	}
	eventKey := SummaryEventKey(rule.ID, businessDate)
	exists, err := s.Store.HasSummaryEvent(ctx, eventKey)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	card, err := s.Store.SummaryStats(ctx, rule, windowStart.UTC(), windowEnd.UTC())
	if err != nil {
		return err
	}
	card.RuleName = rule.Name
	card.MaterialName = rule.MaterialName
	if strings.TrimSpace(card.MaterialName) == "" {
		card.MaterialName = "全部物料"
	}
	card.BusinessDate = businessDate
	card.WindowStart = windowStart
	card.WindowEnd = windowEnd
	if err := s.Store.EnqueueSummaryEvent(ctx, rule, card, now); err != nil {
		return err
	}
	s.Logger.Info("企业微信汇总简报已入队", "rule_id", rule.ID, "business_date", businessDate,
		"ticket_count", card.TicketCount, "net_milli_tonne", card.NetMilliTonne)
	return nil
}

func formatSummaryTonnes(milliTonnes int64) string {
	sign := ""
	if milliTonnes < 0 {
		sign = "-"
		milliTonnes = -milliTonnes
	}
	whole := milliTonnes / 1000
	frac := milliTonnes % 1000
	if frac == 0 {
		return sign + strconv.FormatInt(whole, 10)
	}
	text := fmt.Sprintf("%03d", frac)
	text = strings.TrimRight(text, "0")
	return sign + strconv.FormatInt(whole, 10) + "." + text
}

func directionLabel(direction string) string {
	switch direction {
	case "outbound":
		return "出厂装货"
	case "inbound":
		return "入厂卸货"
	default:
		return "其他"
	}
}

// RenderSummaryText formats a summary card as WeCom markdown text.
func RenderSummaryText(card *SummaryCard) string {
	if card == nil {
		return ""
	}
	title := strings.TrimSpace(card.RuleName)
	if title == "" {
		title = "称重汇总简报"
	}
	lines := []string{
		"**" + title + "**",
		"业务日：" + card.BusinessDate,
		"统计区间：" + card.WindowStart.In(summaryZone).Format("01-02 15:04") + " 至 " + card.WindowEnd.In(summaryZone).Format("01-02 15:04"),
	}
	if card.TicketCount == 0 {
		lines = append(lines, "当日无有效过磅单")
		return strings.Join(lines, markdownHardBreak)
	}
	lines = append(lines,
		"有效单："+strconv.FormatInt(card.TicketCount, 10)+" 张",
		"最终净重：**"+formatSummaryTonnes(card.NetMilliTonne)+" 吨**",
	)
	if card.OutboundCount > 0 {
		lines = append(lines, "出厂装货："+strconv.FormatInt(card.OutboundCount, 10)+" 张，"+formatSummaryTonnes(card.OutboundNetMilliTonne)+" 吨")
	}
	if card.InboundCount > 0 {
		lines = append(lines, "入厂卸货："+strconv.FormatInt(card.InboundCount, 10)+" 张，"+formatSummaryTonnes(card.InboundNetMilliTonne)+" 吨")
	}
	if len(card.Parties) > 0 {
		lines = append(lines, "往来方前 "+strconv.Itoa(len(card.Parties))+"：")
		bothDirections := card.InboundCount > 0 && card.OutboundCount > 0
		for _, party := range card.Parties {
			name := party.Name
			if bothDirections {
				name += "（" + directionLabel(party.Direction) + "）"
			}
			lines = append(lines, "· "+name+"："+strconv.FormatInt(party.TicketCount, 10)+" 张，"+formatSummaryTonnes(party.NetMilliTonne)+" 吨")
		}
	}
	return strings.Join(lines, markdownHardBreak)
}
