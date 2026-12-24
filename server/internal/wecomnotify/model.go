// Package wecomnotify owns the factory-local WeCom bot configuration, durable
// notification outbox, rendering and delivery over the WeCom long connection.
package wecomnotify

import (
	"errors"
	"time"
)

const (
	EventFirstWeigh    = "first_weigh"
	EventSecondWeigh   = "second_weigh"
	EventTicketIssue   = "ticket_issue"
	EventTicketReopen  = "ticket_reopen"
	EventTicketVoid    = "ticket_void"
	EventTaskTerminate = "task_terminate"
	EventSummary       = "summary"

	MediaWeightCard = "weight_card"
	MediaTicket     = "ticket"
	MediaNotice     = "notice"
	MediaPhoto      = "photo"

	FactVersion = 2

	WeightFormatImage = "image"
	WeightFormatText  = "text"

	TextTemplateDetailed            = "detailed"
	TextTemplateSimple              = "simple"
	TextTemplateSimpleMaterial      = "simple-material"
	TextTemplateSimpleMaterialParty = "simple-material-party"
	TextTemplateCustom              = "custom"
)

var (
	ErrInvalid     = errors.New("参数错误")
	ErrConflict    = errors.New("配置已变化，请刷新后重新核对")
	ErrForbidden   = errors.New("当前账号无权维护企业微信机器人")
	ErrKeyMissing  = errors.New("未配置本地加密密钥 wecom.secret_key，无法保存或解密机器人 Secret")
	ErrNotReady    = errors.New("企业微信机器人尚未连接，请先保存配置并等待连接成功")
	ErrUnavailable = errors.New("企业微信通知服务未初始化")
)

// PrintSheet mirrors the factory print sheet stored in an event fact. The
// notification subsystem renders it locally at delivery time.
type PrintSheet struct {
	Template string         `json:"template"`
	WidthMM  int            `json:"widthMm"`
	HeightMM int            `json:"heightMm"`
	Layers   int            `json:"layers"`
	Title    string         `json:"title"`
	Marks    []string       `json:"marks"`
	Rows     [][]PrintField `json:"rows"`
}

type PrintField struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Note  string `json:"note,omitempty"`
}

// WeighCard is the structured snapshot of one weighing event. It is a
// notification card, not a print sheet: the renderer owns its visual layout,
// while the business transaction owns these business facts.
type WeighCard struct {
	StageCode           string `json:"stageCode"` // first | second
	Stage               string `json:"stage"`     // 首磅 | 回磅
	Business            string `json:"business"`  // 入厂卸货 | 出厂装货
	Plate               string `json:"plate"`
	Material            string `json:"material"`
	MaterialName        string `json:"materialName"` // base material name for concise text notifications
	PartyLabel          string `json:"partyLabel"`   // 供货方 | 收货方
	PartyName           string `json:"partyName"`
	DocLabel            string `json:"docLabel"` // 任务单号 | 磅单号
	DocNo               string `json:"docNo"`
	WeightLabel         string `json:"weightLabel"`                // 毛重 | 皮重 | 净重
	Reading             string `json:"reading"`                    // tonnes, the focal primary weight value
	StageWeightLabel    string `json:"stageWeightLabel,omitempty"` // actual stage reading label: 毛重 | 皮重
	StageWeight         string `json:"stageWeight,omitempty"`      // actual stage scale reading (for return: second weigh weight)
	Gross               string `json:"gross"`
	Tare                string `json:"tare"`
	AdjustmentLabel     string `json:"adjustmentLabel,omitempty"`  // 扣减 | 调增
	Adjustment          string `json:"adjustment,omitempty"`       // absolute tonnes subtracted/added after tare
	AdjustmentDetail    string `json:"adjustmentDetail,omitempty"` // e.g. 水分 0.15 吨、杂质 0.09 吨
	Net                 string `json:"net"`
	NetBeforeAdjustment string `json:"netBeforeAdjustment,omitempty"`
	CapturedAt          string `json:"capturedAt"`
	SourceLabel         string `json:"sourceLabel"` // 系统采集数据 | 人工回录
	TaskNo              string `json:"taskNo,omitempty"`
	TicketNo            string `json:"ticketNo,omitempty"`
	Title               string `json:"title,omitempty"`
	Operator            string `json:"operator,omitempty"`
	FirstWeighedAt      string `json:"firstWeighedAt,omitempty"`
	SecondWeighedAt     string `json:"secondWeighedAt,omitempty"`
}

// Fact is the immutable snapshot captured in the business transaction. V2
// stores the structured WeighCard; V1 facts with WeightCard are still read so
// already queued legacy events remain deliverable.
type Fact struct {
	Version    int          `json:"version"`
	WeightCard *PrintSheet  `json:"weightCard,omitempty"`
	WeighCard  *WeighCard   `json:"weighCard,omitempty"`
	Ticket     *PrintSheet  `json:"ticket,omitempty"`
	Notice     *PrintSheet  `json:"notice,omitempty"`
	Summary    *SummaryCard `json:"summary,omitempty"`
}

// SummaryRule is one scheduled weighing summary configuration. Business days
// end at cutover_hour (Asia/Shanghai) and the completed day is pushed at
// push_time on the following calendar day. A nil MaterialID covers all
// materials.
type SummaryRule struct {
	ID           int64     `json:"id" gorm:"column:id"`
	Name         string    `json:"name" gorm:"column:name"`
	MaterialID   *int64    `json:"materialId" gorm:"column:material_id"`
	MaterialName string    `json:"materialName" gorm:"column:material_name"`
	CutoverHour  int       `json:"cutoverHour" gorm:"column:cutover_hour"`
	PushTime     string    `json:"pushTime" gorm:"column:push_time"`
	Enabled      bool      `json:"enabled" gorm:"column:enabled"`
	Version      int64     `json:"version" gorm:"column:version"`
	UpdateTime   time.Time `json:"updateTime" gorm:"column:update_time"`
}

// SummaryRuleInput is the admin save payload. ID=0 creates a rule; otherwise
// the existing row is updated with optimistic version locking.
type SummaryRuleInput struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	MaterialID  *int64 `json:"materialId"`
	CutoverHour int    `json:"cutoverHour"`
	PushTime    string `json:"pushTime"`
	Enabled     bool   `json:"enabled"`
	Version     int64  `json:"version"`
}

// SummaryParty is one counterparty's net weight inside a summary window.
type SummaryParty struct {
	Name          string `json:"name"`
	Direction     string `json:"direction"`
	TicketCount   int64  `json:"ticketCount"`
	NetMilliTonne int64  `json:"netMilliTonne"`
}

// SummaryCard is the immutable statistics snapshot queued for one completed
// business day and rendered as a WeCom markdown text message.
type SummaryCard struct {
	RuleName              string         `json:"ruleName"`
	MaterialName          string         `json:"materialName"`
	BusinessDate          string         `json:"businessDate"`
	WindowStart           time.Time      `json:"windowStart"`
	WindowEnd             time.Time      `json:"windowEnd"`
	TicketCount           int64          `json:"ticketCount"`
	NetMilliTonne         int64          `json:"netMilliTonne"`
	InboundCount          int64          `json:"inboundCount"`
	InboundNetMilliTonne  int64          `json:"inboundNetMilliTonne"`
	OutboundCount         int64          `json:"outboundCount"`
	OutboundNetMilliTonne int64          `json:"outboundNetMilliTonne"`
	Parties               []SummaryParty `json:"parties,omitempty"`
}

// BotConfig is the persisted singleton configuration row.
type BotConfig struct {
	ID                 int64        `gorm:"column:id"`
	Enabled            bool         `gorm:"column:enabled"`
	BotID              string       `gorm:"column:bot_id"`
	SecretCiphertext   string       `gorm:"column:secret_ciphertext"`
	ChatID             string       `gorm:"column:chat_id"`
	DisplayName        string       `gorm:"column:display_name"`
	WeightNotifyFormat string       `gorm:"column:weight_notify_format"`
	TextTemplate       string       `gorm:"column:text_template"`
	TextCustomTemplate string       `gorm:"column:text_template_custom"`
	PhotoMode          string       `gorm:"column:photo_mode"`
	PhotoCameraIDs     CameraIDList `gorm:"column:photo_camera_ids"`
	Version            int64        `gorm:"column:version"`
	LastError          string       `gorm:"column:last_error"`
	LastErrorAt        *time.Time   `gorm:"column:last_error_at"`
	LastConnectedAt    *time.Time   `gorm:"column:last_connected_at"`
	UpdateTime         time.Time    `gorm:"column:update_time"`
}

// ChatHint is a chat id observed in an inbound callback. The bot only records
// the routing identifiers, never message content, and never replies.
type ChatHint struct {
	ChatID        string    `json:"chatId" gorm:"column:chat_id"`
	ChatType      string    `json:"chatType" gorm:"column:chat_type"`
	LastSender    string    `json:"lastSender" gorm:"column:last_sender"`
	LastMessageAt time.Time `json:"lastMessageAt" gorm:"column:last_message_at"`
}

// Event is one persisted notification queue row.
type Event struct {
	ID            int64      `gorm:"column:id"`
	EventKey      string     `gorm:"column:event_key"`
	EventType     string     `gorm:"column:event_type"`
	GroupKey      string     `gorm:"column:group_key"`
	SiteCode      string     `gorm:"column:site_code"`
	TaskID        int64      `gorm:"column:task_id"`
	TicketID      *int64     `gorm:"column:ticket_id"`
	TaskNo        string     `gorm:"column:task_no"`
	TicketNo      string     `gorm:"column:ticket_no"`
	Plate         string     `gorm:"column:plate"`
	OccurredAt    time.Time  `gorm:"column:occurred_at"`
	Fact          []byte     `gorm:"column:fact"`
	Status        string     `gorm:"column:status"`
	Attempts      int        `gorm:"column:attempts"`
	NextAttemptAt time.Time  `gorm:"column:next_attempt_at"`
	LockedBy      string     `gorm:"column:locked_by"`
	LockExpiresAt *time.Time `gorm:"column:lock_expires_at"`
	LastError     string     `gorm:"column:last_error"`
	SentAt        *time.Time `gorm:"column:sent_at"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
}

// Media is one ordered image attached to an event.
type Media struct {
	ID              int64      `gorm:"column:id"`
	EventID         int64      `gorm:"column:event_id"`
	Position        int        `gorm:"column:position"`
	Kind            string     `gorm:"column:kind"`
	ImageID         string     `gorm:"column:image_id"`
	View            string     `gorm:"column:view"`
	Source          string     `gorm:"column:source"`
	CameraName      string     `gorm:"column:camera_name"`
	FileName        string     `gorm:"column:file_name"`
	ContentType     string     `gorm:"column:content_type"`
	SizeBytes       int64      `gorm:"column:size_bytes"`
	Width           int        `gorm:"column:width"`
	Height          int        `gorm:"column:height"`
	SHA256          string     `gorm:"column:sha256"`
	MediaID         string     `gorm:"column:media_id"`
	BotID           string     `gorm:"column:bot_id"`
	MediaUploadedAt *time.Time `gorm:"column:media_uploaded_at"`
	ChatID          string     `gorm:"column:chat_id"`
	SentAt          *time.Time `gorm:"column:sent_at"`
	LastError       string     `gorm:"column:last_error"`
	CreatedAt       time.Time  `gorm:"column:created_at"`
	UpdatedAt       time.Time  `gorm:"column:updated_at"`
}

// SentStats reports media already delivered to a chat inside rate windows.
type SentStats struct {
	MinuteCount  int
	HourCount    int
	OldestMinute *time.Time
	OldestHour   *time.Time
}

// QueueStats summarizes the notification outbox for the admin page.
type QueueStats struct {
	Pending int64 `json:"pending"`
	Sending int64 `json:"sending"`
	Sent    int64 `json:"sent"`
	Failed  int64 `json:"failed"`
}

// ConnectionStatus is the runtime state of the long connection.
type ConnectionStatus struct {
	State           string     `json:"state"`
	LastError       string     `json:"lastError"`
	LastErrorAt     *time.Time `json:"lastErrorAt"`
	LastConnectedAt *time.Time `json:"lastConnectedAt"`
}

// BotConfigView is the admin-facing configuration read model. Secret is never
// returned in plaintext or ciphertext.
type BotConfigView struct {
	Enabled            bool              `json:"enabled"`
	BotID              string            `json:"botId"`
	SecretConfigured   bool              `json:"secretConfigured"`
	SecretMasked       string            `json:"secretMasked"`
	ChatID             string            `json:"chatId"`
	DisplayName        string            `json:"displayName"`
	WeightNotifyFormat string            `json:"weightNotifyFormat"`
	TextTemplate       string            `json:"textTemplate"`
	TextCustomTemplate string            `json:"textCustomTemplate"`
	TextCustomDefault  string            `json:"textCustomDefault"`
	TextPlaceholders   []TextPlaceholder `json:"textPlaceholders"`
	PhotoMode          string            `json:"photoMode"`
	PhotoCameraIDs     []int64           `json:"photoCameraIds"`
	PhotoCameras       []PhotoCamera     `json:"photoCameras"`
	Version            int64             `json:"version"`
	KeyConfigured      bool              `json:"keyConfigured"`
	Connection         ConnectionStatus  `json:"connection"`
	ChatHints          []ChatHint        `json:"chatHints"`
	Queue              QueueStats        `json:"queue"`
	UpdateTime         *time.Time        `json:"updateTime"`
}

// BotConfigInput is the admin save payload. SecretAction is keep, set or clear.
type BotConfigInput struct {
	Enabled            bool    `json:"enabled"`
	BotID              string  `json:"botId"`
	SecretAction       string  `json:"secretAction"`
	Secret             string  `json:"secret"`
	ChatID             string  `json:"chatId"`
	DisplayName        string  `json:"displayName"`
	WeightNotifyFormat string  `json:"weightNotifyFormat"`
	TextTemplate       string  `json:"textTemplate"`
	TextCustomTemplate string  `json:"textCustomTemplate"`
	PhotoMode          string  `json:"photoMode"`
	PhotoCameraIDs     []int64 `json:"photoCameraIds"`
	Version            int64   `json:"version"`
}

// TestInput selects the chat for a test-send verification message. An empty
// chatId uses the configured target chat.
type TestInput struct {
	ChatID string `json:"chatId"`
}

// TestResult is returned by the test-send endpoint. Code is shown to the admin
// so the real WeCom group that received it can be identified by observation.
type TestResult struct {
	Sent   bool   `json:"sent"`
	ChatID string `json:"chatId"`
	Code   string `json:"code"`
}

func expectedMediaKinds(eventType string) []string {
	switch eventType {
	case EventFirstWeigh:
		return []string{MediaWeightCard}
	case EventSecondWeigh:
		return []string{MediaWeightCard, MediaTicket}
	case EventTicketIssue, EventTicketReopen:
		return []string{MediaTicket}
	case EventTicketVoid, EventTaskTerminate:
		return []string{MediaNotice}
	default:
		return nil
	}
}

// validMediaSequence accepts the fixed card/ticket/notice order with zero or
// more independent camera photos inserted after the weight card (or after the
// weight card and before the final ticket for a second weighing).
func validMediaSequence(eventType string, media []Media) bool {
	switch eventType {
	case EventFirstWeigh:
		if len(media) < 1 || media[0].Position != 0 || media[0].Kind != MediaWeightCard {
			return false
		}
		for i := 1; i < len(media); i++ {
			if media[i].Position != i || media[i].Kind != MediaPhoto {
				return false
			}
		}
		return true
	case EventSecondWeigh:
		if len(media) < 2 || media[0].Position != 0 || media[0].Kind != MediaWeightCard {
			return false
		}
		last := media[len(media)-1]
		if last.Position != len(media)-1 || last.Kind != MediaTicket {
			return false
		}
		for i := 1; i < len(media)-1; i++ {
			if media[i].Position != i || media[i].Kind != MediaPhoto {
				return false
			}
		}
		return true
	case EventTicketIssue, EventTicketReopen:
		return len(media) == 1 && media[0].Position == 0 && media[0].Kind == MediaTicket
	case EventTicketVoid, EventTaskTerminate:
		return len(media) == 1 && media[0].Position == 0 && media[0].Kind == MediaNotice
	case EventSummary:
		return len(media) == 0
	default:
		return false
	}
}

// PreviewInput selects a sample notification rendering for the configuration page.
type PreviewInput struct {
	Stage              string `json:"stage"`
	Format             string `json:"format"`
	TextTemplate       string `json:"textTemplate"`
	TextCustomTemplate string `json:"textCustomTemplate"`
}

// PreviewResult is either a Markdown text sample or a base64 data URL image.
type PreviewResult struct {
	Format       string `json:"format"`
	Stage        string `json:"stage"`
	TextTemplate string `json:"textTemplate,omitempty"`
	Text         string `json:"text,omitempty"`
	ImageDataURL string `json:"imageDataUrl,omitempty"`
}
