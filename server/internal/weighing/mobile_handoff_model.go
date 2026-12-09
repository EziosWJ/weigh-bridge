package weighing

import (
	"fmt"
	"time"
)

const (
	MobileHandoffClaimed   = "claimed"
	MobileHandoffCompleted = "completed"
	MobileHandoffFailed    = "failed"
)

// MobileHandoff is the factory-side idempotency and feedback record for one
// cloud mobile QR. The actual first/second records live in the normal task and
// ticket tables.
type MobileHandoff struct {
	ID             int64      `json:"id" gorm:"primaryKey"`
	HandoffID      int64      `json:"handoffId"`
	WeighingID     int64      `json:"weighingId"`
	Action         string     `json:"action"`
	SiteCode       string     `json:"siteCode"`
	ScaleCode      string     `json:"scaleCode"`
	Plate          string     `json:"plate"`
	MobileAccount  string     `json:"mobileAccount"`
	Source         string     `json:"source"`
	Device         string     `json:"device"`
	Status         string     `json:"status"`
	TaskID         *int64     `json:"taskId,omitempty"`
	TicketID       *int64     `json:"ticketId,omitempty"`
	FirstRecordID  *int64     `json:"firstRecordId,omitempty"`
	SecondRecordID *int64     `json:"secondRecordId,omitempty"`
	Result         JSON       `json:"result,omitempty" swaggertype:"object"`
	Error          string     `json:"error"`
	ClaimedAt      time.Time  `json:"claimedAt"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

func (MobileHandoff) TableName() string { return "wb_mobile_handoff" }

// MobileHandoffResult is returned to the scanner and stored in the local
// handoff row. Weights are the mobile-locked values carried by the cloud QR,
// not a later factory D12 reading.
type MobileHandoffResult struct {
	HandoffID     int64      `json:"handoffId"`
	WeighingID    int64      `json:"weighingId"`
	Action        string     `json:"action"`
	Status        string     `json:"status"`
	TaskNo        string     `json:"taskNo,omitempty"`
	TicketNo      string     `json:"ticketNo,omitempty"`
	FirstWeight   Tonnes     `json:"firstWeight,omitempty" swaggertype:"string"`
	SecondWeight  Tonnes     `json:"secondWeight,omitempty" swaggertype:"string"`
	Net           Tonnes     `json:"net,omitempty" swaggertype:"string"`
	FirstAt       *time.Time `json:"firstAt,omitempty"`
	SecondAt      *time.Time `json:"secondAt,omitempty"`
	CaptureStatus string     `json:"captureStatus,omitempty"`
	Message       string     `json:"message,omitempty"`
}

type mobileClaimResponse struct {
	HandoffID              int64      `json:"handoffId"`
	WeighingID             int64      `json:"weighingId"`
	Action                 string     `json:"action"`
	Status                 string     `json:"status"`
	Plate                  string     `json:"plate"`
	PartyCode              string     `json:"partyCode"`
	PartyName              string     `json:"partyName"`
	MaterialCode           string     `json:"materialCode"`
	MobileAccount          string     `json:"mobileAccount"`
	SiteCode               string     `json:"siteCode"`
	ScaleCode              string     `json:"scaleCode"`
	FactoryTaskNo          string     `json:"factoryTaskNo,omitempty"`
	PreviousFactoryTaskNo  string     `json:"previousFactoryTaskNo,omitempty"`
	FirstWeightMilliTonne  int64      `json:"firstWeightMilliTonne,omitempty"`
	FirstAt                time.Time  `json:"firstAt,omitempty"`
	SecondWeightMilliTonne int64      `json:"secondWeightMilliTonne,omitempty"`
	SecondAt               *time.Time `json:"secondAt,omitempty"`
	ExpiresAt              time.Time  `json:"expiresAt"`
}

type mobileResultRequest struct {
	Token                  string    `json:"token"`
	WeighingID             int64     `json:"weighingId,omitempty"`
	SiteCode               string    `json:"siteCode"`
	ScaleCode              string    `json:"scaleCode"`
	Action                 string    `json:"action"`
	Status                 string    `json:"status"`
	FactoryTaskNo          string    `json:"factoryTaskNo,omitempty"`
	FactoryTicketNo        string    `json:"factoryTicketNo,omitempty"`
	FirstWeightMilliTonne  int64     `json:"firstWeightMilliTonne,omitempty"`
	FirstAt                time.Time `json:"firstAt,omitempty"`
	SecondWeightMilliTonne int64     `json:"secondWeightMilliTonne,omitempty"`
	SecondAt               time.Time `json:"secondAt,omitempty"`
	NetMilliTonne          int64     `json:"netMilliTonne,omitempty"`
	CaptureStatus          string    `json:"captureStatus,omitempty"`
	Message                string    `json:"message,omitempty"`
}

type mobileTerminateRequest struct {
	SiteCode      string `json:"siteCode"`
	FactoryTaskNo string `json:"factoryTaskNo"`
	Reason        string `json:"reason"`
}

// MobileAdmissionResult is the factory-side confirmation after scanning the
// permanent admission QR. It proves the account and plate are on site but does
// not hold the scale.
type MobileAdmissionResult struct {
	Plate         string    `json:"plate"`
	PartyCode     string    `json:"partyCode"`
	PartyName     string    `json:"partyName"`
	MobileAccount string    `json:"mobileAccount"`
	SiteCode      string    `json:"siteCode"`
	ScaleCode     string    `json:"scaleCode"`
	AdmittedAt    time.Time `json:"admittedAt"`
	Message       string    `json:"message"`
}

// MobileScaleHold is the cloud-owned exclusive hold on one scale. The factory
// workstation displays it and blocks normal D12 weighing while it is active.
type MobileScaleHold struct {
	Active              bool       `json:"active"`
	Mine                bool       `json:"mine"`
	ID                  int64      `json:"id"`
	WeighingID          int64      `json:"weighingId"`
	Action              string     `json:"action"`
	Status              string     `json:"status"`
	Plate               string     `json:"plate"`
	MobileAccount       string     `json:"mobileAccount"`
	WeightMilliTonne    int64      `json:"weightMilliTonne"`
	LockedAt            *time.Time `json:"lockedAt,omitempty"`
	ExpiresAt           *time.Time `json:"expiresAt,omitempty"`
	ClaimedAt           *time.Time `json:"claimedAt,omitempty"`
	RemainingSeconds    int64      `json:"remainingSeconds"`
	ClaimElapsedSeconds int64      `json:"claimElapsedSeconds"`
	ClaimExpired        bool       `json:"claimExpired"`
	CanForceRelease     bool       `json:"canForceRelease"`
}

func (h MobileScaleHold) BlockMessage() string {
	minutes := h.RemainingSeconds / 60
	seconds := h.RemainingSeconds % 60
	action := "称重"
	if h.Action == "first" {
		action = "首磅"
	} else if h.Action == "second" {
		action = "回磅"
	}
	plate := h.Plate
	if plate == "" {
		plate = "手机端车辆"
	}
	if h.Status == "claimed" {
		return fmt.Sprintf("手机端%s处理中（%s），请等待云同步结果或由主管强制释放", action, plate)
	}
	if h.RemainingSeconds <= 0 {
		return fmt.Sprintf("称重台使用中（%s），请稍后再试", plate)
	}
	return fmt.Sprintf("称重台使用中，%s%s，剩余 %d 分 %d 秒", plate, action, minutes, seconds)
}

type MobileHoldReleaseResult struct {
	Message    string `json:"message"`
	Reconciled bool   `json:"reconciled"`
	Warning    string `json:"warning,omitempty"`
}

type mobileHoldEnvelope struct {
	Hold *MobileScaleHold `json:"hold"`
}

type MobileHandoffScanInput struct {
	Code string `json:"code"`
}
