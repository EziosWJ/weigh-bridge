package weighing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/camera"
	"github.com/EziosWJ/weighbridge/server/internal/localsite"
)

// ScanAdmission validates a permanent admission QR at the factory scanner. It
// only records that the account/vehicle is on site; the scale is not held.
func (s *Service) ScanAdmission(ctx context.Context, code, source, device string, e audit.Event) (MobileAdmissionResult, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "operator"
	}
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(code), "fc-admit:"))
	if token == "" || token == strings.TrimSpace(code) {
		return MobileAdmissionResult{}, ErrInvalid
	}
	local, err := s.LocalStatus(ctx)
	if err != nil {
		return MobileAdmissionResult{}, err
	}
	if !local.Configured || local.SiteCode == "" || local.ScaleCode == "" {
		return MobileAdmissionResult{}, fmt.Errorf("本厂身份未配置")
	}
	result, err := s.claimMobileAdmission(ctx, token, local.SiteCode, local.ScaleCode)
	if err != nil {
		return MobileAdmissionResult{}, err
	}
	if result.SiteCode != local.SiteCode || result.ScaleCode != local.ScaleCode {
		return MobileAdmissionResult{}, RejectionError("称重二维码不属于当前厂区或地磅")
	}
	account := mobileActorName(result.MobileAccount)
	result.Message = fmt.Sprintf("称重二维码扫描成功：%s %s", result.Plate, account)
	return result, nil
}

// MobileScaleHold exposes the cloud-owned exclusive hold to the factory
// workstation. A cloud outage returns an error; callers that guard local
// weighing deliberately fail open so internet loss does not block the factory.
func (s *Service) MobileScaleHold(ctx context.Context, scaleCode string) (*MobileScaleHold, error) {
	local, err := s.LocalStatus(ctx)
	if err != nil {
		return nil, err
	}
	if !local.Configured || local.SiteCode == "" || local.ScaleCode == "" {
		return nil, nil
	}
	if scaleCode != "" && scaleCode != local.ScaleCode {
		return nil, ErrInvalid
	}
	return s.fetchMobileHold(ctx, local.SiteCode, local.ScaleCode)
}

func (s *Service) ReleaseMobileScaleHold(ctx context.Context, scaleCode, reason, operator string) (MobileHoldReleaseResult, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return MobileHoldReleaseResult{}, ErrInvalid
	}
	local, err := s.LocalStatus(ctx)
	if err != nil {
		return MobileHoldReleaseResult{}, err
	}
	if !local.Configured || local.SiteCode == "" || local.ScaleCode == "" {
		return MobileHoldReleaseResult{}, fmt.Errorf("本厂身份未配置")
	}
	if scaleCode != "" && scaleCode != local.ScaleCode {
		return MobileHoldReleaseResult{}, ErrInvalid
	}
	hold, err := s.fetchMobileHold(ctx, local.SiteCode, local.ScaleCode)
	if err != nil {
		return MobileHoldReleaseResult{}, err
	}
	if hold != nil && hold.Status == "claimed" && !hold.ClaimExpired {
		remaining := hold.RemainingSeconds
		if remaining < 0 {
			remaining = 0
		}
		return MobileHoldReleaseResult{}, RejectionError(fmt.Sprintf("厂端处理尚未超时，剩余 %d 分 %d 秒后可强制释放", remaining/60, remaining%60))
	}
	result := MobileHoldReleaseResult{Message: "称重台已释放，厂端待回磅任务保留"}
	var warning string
	// Before freeing the lease, push an already-created factory task/ticket back
	// to the cloud. A completed local handoff means the factory task exists; the
	// cloud result path will keep that business record instead of terminating it.
	if hold != nil && hold.WeighingID > 0 {
		if repo, ok := s.store.(*Repository); ok {
			row, findErr := repo.MobileHandoffByWeighing(ctx, hold.WeighingID, hold.Action)
			if findErr != nil {
				warning = "读取厂端交接记录失败：" + findErr.Error()
			} else if row != nil && row.Status == MobileHandoffCompleted {
				localResult := decodeMobileResult(row.Result)
				if localResult.Status == "first_recorded" || localResult.Status == "completed" {
					in := mobileResultRequest{
						WeighingID: hold.WeighingID, SiteCode: local.SiteCode, ScaleCode: local.ScaleCode,
						Action: hold.Action, Status: localResult.Status,
						FactoryTaskNo: localResult.TaskNo, FactoryTicketNo: localResult.TicketNo,
						FirstWeightMilliTonne:  int64(localResult.FirstWeight),
						SecondWeightMilliTonne: int64(localResult.SecondWeight),
						NetMilliTonne:          int64(localResult.Net),
						CaptureStatus:          localResult.CaptureStatus, Message: localResult.Message,
					}
					if localResult.FirstAt != nil {
						in.FirstAt = *localResult.FirstAt
					}
					if localResult.SecondAt != nil {
						in.SecondAt = *localResult.SecondAt
					}
					if reconcileErr := s.reconcileMobileResult(ctx, in); reconcileErr != nil {
						warning = "厂端结果补传失败：" + reconcileErr.Error()
					} else {
						result.Reconciled = true
						result.Message = "称重台已释放，厂端结果已补回云端"
					}
				}
			}
		}
	}
	if err := s.releaseMobileHold(ctx, local.SiteCode, local.ScaleCode, reason, strings.TrimSpace(operator)); err != nil {
		return result, err
	}
	if warning != "" {
		result.Message = "称重台已释放，但厂端任务结果未补回云端"
		result.Warning = warning
	}
	return result, nil
}

func (s *Service) blockOnMobileHold(ctx context.Context, scaleCode string) error {
	hold, err := s.MobileScaleHold(ctx, scaleCode)
	if err != nil {
		// Local weighing stays autonomous when the cloud is unreachable.
		return nil
	}
	if hold == nil || !hold.Active {
		return nil
	}
	return RejectionError(hold.BlockMessage())
}

// ScanMobileHandoff validates a cloud QR, records the mobile-locked weight with
// a fresh factory camera capture, and reports the result back to the cloud. The
// normal D12 Capture/Confirm flow is deliberately not reused: the QR snapshot
// is the business weight for mobile_scan tickets.
func (s *Service) ScanMobileHandoff(ctx context.Context, code string, e audit.Event) (MobileHandoffResult, error) {
	return s.scanMobileHandoff(ctx, code, "operator", "", e)
}

// ScanMobileHandoffFrom is the serial Agent entry point. source/device are
// persisted on the local handoff row for audit and the read-only feedback page.
// The Agent passes an audit.Event with ActorID 0 (system identity), never a
// user login token.
func (s *Service) ScanMobileHandoffFrom(ctx context.Context, code, source, device string, e audit.Event) (MobileHandoffResult, error) {
	return s.scanMobileHandoff(ctx, code, source, device, e)
}

func (s *Service) scanMobileHandoff(ctx context.Context, code, source, device string, e audit.Event) (MobileHandoffResult, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "operator"
	}
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(code), "fc-handoff:"))
	if token == "" {
		return MobileHandoffResult{}, ErrInvalid
	}
	repo, ok := s.store.(*Repository)
	if !ok {
		return MobileHandoffResult{}, ErrForbidden
	}
	local, err := s.LocalStatus(ctx)
	if err != nil {
		return MobileHandoffResult{}, err
	}
	if !local.Configured || local.SiteCode == "" || local.ScaleCode == "" {
		return MobileHandoffResult{}, fmt.Errorf("本厂身份未配置")
	}
	claim, err := s.claimMobileHandoff(ctx, token, local.SiteCode, local.ScaleCode)
	if err != nil {
		return MobileHandoffResult{}, err
	}
	if claim.SiteCode != local.SiteCode || claim.ScaleCode != local.ScaleCode {
		return MobileHandoffResult{}, RejectionError("二维码不属于当前厂区或地磅")
	}
	// The factory task/ticket is still created by the system scanner identity,
	// but operators should see the mobile account that initiated the weighing.
	e.Metadata.ActorName = mobileActorName(claim.MobileAccount)
	row, err := repo.MobileHandoff(ctx, claim.HandoffID, claim.Action)
	if err != nil {
		return MobileHandoffResult{}, err
	}
	if row != nil && row.Status == MobileHandoffCompleted {
		result := decodeMobileResult(row.Result)
		// Best effort: a previous factory success may not have reached the cloud.
		s.replayMobileResult(ctx, token, local.SiteCode, local.ScaleCode, claim, result)
		return result, nil
	}
	if claim.Status == "completed" {
		return MobileHandoffResult{}, RejectionError("二维码已使用，请查询厂端过磅记录")
	}
	if row == nil {
		row = &MobileHandoff{
			HandoffID: claim.HandoffID, WeighingID: claim.WeighingID,
			Action: claim.Action, SiteCode: local.SiteCode, ScaleCode: local.ScaleCode,
			Plate: claim.Plate, MobileAccount: claim.MobileAccount,
			Source: source, Device: device,
			Status: MobileHandoffClaimed, ClaimedAt: time.Now().UTC(),
		}
	} else {
		row.Status = MobileHandoffClaimed
		row.Source = source
		row.Device = device
		row.Error = ""
	}
	if err := repo.SaveMobileHandoff(ctx, row); err != nil {
		return MobileHandoffResult{}, err
	}
	// A previous attempt may have committed the factory task/ticket and then
	// failed while saving or reporting the handoff. Recover from the local
	// records instead of trying to create a duplicate. This also handles a
	// new QR generated after the previous token failed after task creation.
	if result, ok := s.recoverMobileHandoff(ctx, repo, claim, row); ok {
		row.Status = MobileHandoffCompleted
		row.Result = snapshot(result)
		row.Error = ""
		if err := repo.SaveMobileHandoff(ctx, row); err == nil {
			_ = s.reportMobileResult(context.WithoutCancel(ctx), token, local.SiteCode, local.ScaleCode, claim, result)
			return result, nil
		}
	}

	clientID, reason := "mobile-scanner", "手机二维码扫码"
	if source == "serial_agent" {
		clientID, reason = "serial-scanner", "串口扫码枪扫码"
	}
	sessionInput := SessionInput{ClientID: clientID, Reason: reason}
	session, err := s.ChangeSession(ctx, local.ScaleCode, "acquire", sessionInput, e)
	if errors.Is(err, ErrOccupied) {
		// The cloud already granted this mobile QR an exclusive hold, which
		// blocks factory capture/confirm. If an idle workbench still owns the
		// old lease, the scan must take it over or both sides deadlock until
		// the hold expires.
		sessionInput.Reason = "手机扫码接管称重台"
		session, err = s.ChangeSession(ctx, local.ScaleCode, "takeover", sessionInput, e)
	}
	if err != nil {
		result := failedMobileResult(claim, "地磅已被其他工作台占用")
		s.finishMobileFailure(ctx, repo, token, local, claim, row, result)
		return result, err
	}
	sessionInput.SessionToken = session.SessionToken
	defer func() {
		_, _ = s.ChangeSession(context.WithoutCancel(ctx), local.ScaleCode, "release", sessionInput, e)
	}()

	result, err := s.confirmMobileHandoff(ctx, repo, local, claim, sessionInput, e)
	if err != nil {
		failure := failedMobileResult(claim, mobileHandoffMessage(err))
		s.finishMobileFailure(ctx, repo, token, local, claim, row, failure)
		return failure, err
	}
	row.Status = MobileHandoffCompleted
	row.TaskID = result.taskID
	row.TicketID = result.ticketID
	row.FirstRecordID = result.firstRecordID
	row.SecondRecordID = result.secondRecordID
	row.Result = snapshot(result.MobileHandoffResult)
	row.Error = ""
	if err := repo.SaveMobileHandoff(ctx, row); err != nil {
		return result.MobileHandoffResult, err
	}
	if err := s.reportMobileResult(ctx, token, local.SiteCode, local.ScaleCode, claim, result.MobileHandoffResult); err != nil {
		result.MobileHandoffResult.Message = "厂端已完成，云端反馈待同步：" + err.Error()
	}
	return result.MobileHandoffResult, nil
}

func (s *Service) MobileHandoffs(ctx context.Context, q PageQuery) (Page[MobileHandoff], error) {
	repo, ok := s.store.(*Repository)
	if !ok {
		return Page[MobileHandoff]{}, ErrForbidden
	}
	return repo.MobileHandoffs(ctx, q)
}

type mobileCaptureResult struct {
	MobileHandoffResult
	taskID         *int64
	ticketID       *int64
	firstRecordID  *int64
	secondRecordID *int64
}

func (s *Service) confirmMobileHandoff(ctx context.Context, repo *Repository, local localsite.Status, claim mobileClaimResponse, sessionInput SessionInput, e audit.Event) (mobileCaptureResult, error) {
	requestID := fmt.Sprintf("mobile-%d-%s", claim.HandoffID, claim.Action)
	switch claim.Action {
	case "first":
		return s.confirmMobileFirst(ctx, repo, local, claim, sessionInput, e, requestID)
	case "second":
		return s.confirmMobileSecond(ctx, repo, local, claim, sessionInput, e, requestID)
	default:
		return mobileCaptureResult{}, ErrInvalid
	}
}

func (s *Service) confirmMobileFirst(ctx context.Context, repo *Repository, local localsite.Status, claim mobileClaimResponse, sessionInput SessionInput, e audit.Event, requestID string) (mobileCaptureResult, error) {
	if existing, err := s.ActiveTask(ctx, claim.Plate); err != nil {
		return mobileCaptureResult{}, err
	} else if existing != nil {
		// The cloud only sets PreviousFactoryTaskNo when its matching first
		// weigh has already expired. In that case the operator is deliberately
		// starting a new first weigh, so terminate the stale factory task that
		// still blocks this plate and continue. Any other active task remains a
		// hard rejection.
		if claim.PreviousFactoryTaskNo == "" || existing.TaskNo != claim.PreviousFactoryTaskNo {
			return mobileCaptureResult{}, RejectionError("该车牌已有待回磅任务，请先在厂端处理")
		}
		reason := "手机端重新首磅：云端首磅已过期，自动终止待回磅任务"
		event := e
		event.Action = "task.terminate"
		event.Resource = "transport-task"
		event.ResourceID = existing.ID
		event.Summary = reason
		if _, err := s.TerminateTask(ctx, existing.ID, TaskActionInput{
			RequestID: requestID + "-supersede",
			Version:   existing.Version,
			Reason:    reason,
		}, event); err != nil {
			return mobileCaptureResult{}, err
		}
	}
	materialID, err := repo.MaterialIDByCloudCode(ctx, claim.MaterialCode)
	if err != nil {
		return mobileCaptureResult{}, RejectionError("厂端未同步酒糟物料，请先同步总部资料")
	}
	partyID, err := repo.PartyIDByCloudCode(ctx, claim.PartyCode)
	if err != nil {
		return mobileCaptureResult{}, RejectionError("厂端未同步客户资料，请先同步总部资料")
	}
	weight, weighedAt, err := mobileLockedValue(claim, "first")
	if err != nil {
		return mobileCaptureResult{}, err
	}
	evidence, err := s.captureMobileEvidence(ctx, local, claim, "first", weight, weighedAt)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	business := BusinessInput{Plate: claim.Plate, Direction: "outbound", MaterialID: materialID, PartyID: partyID}
	confirmation, err := repo.ConfirmMobileFirst(ctx, MobileConfirmInput{
		ScaleCode: local.ScaleCode, ClientID: sessionInput.ClientID,
		Reason: sessionInput.Reason, SessionToken: sessionInput.SessionToken,
		RequestID: requestID, HandoffID: claim.HandoffID, Business: business,
		Weight: weight, WeighedAt: weighedAt,
		Evidence: evidence.Evidence, PlateEvidence: evidence.PlateEvidence,
	}, e)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	task, err := s.FindTask(ctx, confirmation.TaskID)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	firstAt := weighedAt
	firstID := confirmation.RecordID
	result := MobileHandoffResult{
		HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: "first",
		Status: "first_recorded", TaskNo: task.TaskNo, FirstWeight: weight,
		FirstAt: &firstAt, CaptureStatus: evidence.ImageStatus, Message: evidence.Message,
	}
	return mobileCaptureResult{MobileHandoffResult: result, taskID: &confirmation.TaskID, firstRecordID: &firstID}, nil
}

func (s *Service) confirmMobileSecond(ctx context.Context, repo *Repository, local localsite.Status, claim mobileClaimResponse, sessionInput SessionInput, e audit.Event, requestID string) (mobileCaptureResult, error) {
	task, err := s.mobileTask(ctx, repo, claim)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	weight, weighedAt, err := mobileLockedValue(claim, "second")
	if err != nil {
		return mobileCaptureResult{}, err
	}
	evidence, err := s.captureMobileEvidence(ctx, local, claim, "second", weight, weighedAt)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	confirmation, err := repo.ConfirmMobileSecond(ctx, task.ID, MobileConfirmInput{
		ScaleCode: local.ScaleCode, ClientID: sessionInput.ClientID,
		Reason: sessionInput.Reason, SessionToken: sessionInput.SessionToken,
		RequestID: requestID, HandoffID: claim.HandoffID,
		Weight: weight, WeighedAt: weighedAt,
		Evidence: evidence.Evidence, PlateEvidence: evidence.PlateEvidence,
	}, e)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	ticket, err := s.FindTicket(ctx, confirmation.TicketID)
	if err != nil {
		return mobileCaptureResult{}, err
	}
	if len(ticket.Basis) < 2 {
		return mobileCaptureResult{}, RejectionError("厂端磅单缺少首回磅依据")
	}
	firstAt := ticket.Basis[0].CapturedAt
	secondAt := ticket.Basis[1].CapturedAt
	secondID := confirmation.RecordID
	taskID := task.ID
	ticketID := confirmation.TicketID
	result := MobileHandoffResult{
		HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: "second",
		Status: "completed", TaskNo: task.TaskNo, TicketNo: ticket.TicketNo,
		FirstWeight: ticket.Basis[0].Weight, SecondWeight: ticket.Basis[1].Weight,
		Net: ticket.FinalNet, FirstAt: &firstAt, SecondAt: &secondAt,
		CaptureStatus: evidence.ImageStatus, Message: evidence.Message,
	}
	return mobileCaptureResult{MobileHandoffResult: result, taskID: &taskID, ticketID: &ticketID, firstRecordID: task.CurrentFirstRecordID, secondRecordID: &secondID}, nil
}

type mobileEvidence struct {
	Evidence      JSON
	PlateEvidence JSON
	ImageStatus   string
	Message       string
}

func mobileLockedValue(claim mobileClaimResponse, action string) (Tonnes, time.Time, error) {
	switch action {
	case "first":
		if claim.FirstWeightMilliTonne <= 0 || claim.FirstAt.IsZero() {
			return 0, time.Time{}, RejectionError("二维码缺少首磅锁定重量")
		}
		return Tonnes(claim.FirstWeightMilliTonne), claim.FirstAt, nil
	case "second":
		if claim.SecondWeightMilliTonne <= 0 || claim.SecondAt == nil || claim.SecondAt.IsZero() {
			return 0, time.Time{}, RejectionError("二维码缺少回磅锁定重量")
		}
		return Tonnes(claim.SecondWeightMilliTonne), *claim.SecondAt, nil
	default:
		return 0, time.Time{}, ErrInvalid
	}
}

// captureMobileEvidence freezes the factory photos and records the D12 reading
// as silent evidence. The mobile-locked value is authoritative; the instrument
// reading is not compared or warned about, and it never becomes the business
// weight.
func (s *Service) captureMobileEvidence(ctx context.Context, local localsite.Status, claim mobileClaimResponse, action string, weight Tonnes, weighedAt time.Time) (mobileEvidence, error) {
	if err := s.masterSyncReady(ctx); err != nil {
		return mobileEvidence{}, err
	}
	release, err := s.maintenance.enter()
	if err != nil {
		return mobileEvidence{}, err
	}
	defer release()
	if s.camera == nil {
		return mobileEvidence{}, RejectionError("厂端相机未配置")
	}
	policy, err := s.CapturePolicy(ctx)
	if err != nil {
		return mobileEvidence{}, err
	}
	plan, err := s.camera.Plan(ctx, local.ScaleCode, fmt.Sprintf("mobile-%d-%s", claim.HandoffID, action), policy.Required)
	if err != nil {
		return mobileEvidence{}, err
	}
	if policy.Required && len(plan.Cameras) == 0 {
		return mobileEvidence{}, ErrCaptureCameraRequired
	}
	outcome, err := s.camera.Capture(ctx, plan)
	if err != nil {
		return mobileEvidence{}, RejectionError("厂端抓拍失败：" + err.Error())
	}
	if !outcome.Success {
		return mobileEvidence{}, RejectionError("厂端抓拍未满足策略")
	}
	now := time.Now().UTC()
	imageStatus := captureImageStatus(plan, outcome)
	deviceWeight := Tonnes(0)
	deviceAvailable := false
	if s.devices != nil {
		state := s.devices.State(local.ScaleCode)
		if state.Online && state.DeviceOK && state.Weight > 0 {
			deviceWeight = state.Weight
			deviceAvailable = true
		}
	}
	plateEvidence := snapshot(map[string]any{"source": "manual", "candidate": "", "confirmedPlate": claim.Plate, "at": now, "observedAt": ""})
	fields := map[string]any{
		"captureRequired":       policy.Required,
		"capturePolicyRevision": policy.Revision,
		"imageStatus":           imageStatus,
		"imageError":            firstCaptureFailure(outcome.Failures),
		"source":                "mobile_scan",
		"images":                outcome.Images,
		"at":                    weighedAt,
		"receivedAt":            now,
		"weight":                weight,
		"weightSource":          mobileLockedSource,
		"lockedWeight":          weight,
		"lockedAt":              weighedAt,
		"plate":                 claim.Plate,
		"plateEvidence":         json.RawMessage(plateEvidence),
		"mobileHandoffId":       claim.HandoffID,
		"mobileWeighingId":      claim.WeighingID,
		"cameraConfigVersion":   plan.ConfigVersion,
		"failures":              outcome.Failures,
	}
	if deviceAvailable {
		fields["deviceWeight"] = deviceWeight
	}
	return mobileEvidence{Evidence: snapshot(fields), PlateEvidence: plateEvidence, ImageStatus: imageStatus}, nil
}

func firstCaptureFailure(failures []camera.CaptureFailure) string {
	if len(failures) == 0 {
		return ""
	}
	return failures[0].Message
}

func (s *Service) recoverMobileHandoff(ctx context.Context, repo *Repository, claim mobileClaimResponse, row *MobileHandoff) (MobileHandoffResult, bool) {
	if claim.Action == "first" {
		active, err := s.ActiveTask(ctx, claim.Plate)
		if err != nil || active == nil {
			return MobileHandoffResult{}, false
		}
		if !active.CreateTime.After(row.ClaimedAt.Add(-time.Minute)) || active.CreateTime.After(row.ClaimedAt.Add(10*time.Minute)) {
			return MobileHandoffResult{}, false
		}
		result := firstResultFromTask(claim, *active)
		row.TaskID = &active.ID
		row.FirstRecordID = active.CurrentFirstRecordID
		return result, true
	}
	if claim.Action == "second" {
		var task *Task
		if claim.FactoryTaskNo != "" {
			task, _ = repo.TaskByNo(ctx, claim.FactoryTaskNo)
		}
		if task == nil {
			active, err := s.ActiveTask(ctx, claim.Plate)
			if err != nil || active == nil {
				return MobileHandoffResult{}, false
			}
			task = &active.Task
		}
		ticket, err := repo.TicketByTask(ctx, task.ID)
		if err != nil || ticket == nil {
			return MobileHandoffResult{}, false
		}
		result := secondResultFromTicket(claim, *task, *ticket)
		row.TaskID = &task.ID
		row.TicketID = &ticket.ID
		row.FirstRecordID = task.CurrentFirstRecordID
		row.SecondRecordID = task.CurrentSecondRecordID
		return result, true
	}
	return MobileHandoffResult{}, false
}

func firstResultFromTask(claim mobileClaimResponse, task TaskDetail) MobileHandoffResult {
	weight := Tonnes(0)
	at := time.Time{}
	if len(task.Records) > 0 {
		weight = task.Records[0].Weight
		at = task.Records[0].CapturedAt
	}
	return MobileHandoffResult{
		HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: "first",
		Status: "first_recorded", TaskNo: task.TaskNo, FirstWeight: weight,
		FirstAt: &at, CaptureStatus: captureStatusFromEvidence(task.Records),
		Message: "",
	}
}

func secondResultFromTicket(claim mobileClaimResponse, task Task, ticket TicketView) MobileHandoffResult {
	if len(ticket.Basis) < 2 {
		return MobileHandoffResult{HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: "second", Status: "failed", Message: "厂端磅单缺少首回磅依据"}
	}
	firstAt := ticket.Basis[0].CapturedAt
	secondAt := ticket.Basis[1].CapturedAt
	return MobileHandoffResult{
		HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: "second",
		Status: "completed", TaskNo: task.TaskNo, TicketNo: ticket.TicketNo,
		FirstWeight: ticket.Basis[0].Weight, SecondWeight: ticket.Basis[1].Weight,
		Net: ticket.FinalNet, FirstAt: &firstAt, SecondAt: &secondAt,
		CaptureStatus: captureStatusFromEvidence(ticket.Basis),
		Message:       "",
	}
}

func captureStatusFromEvidence(records []WeighRecord) string {
	if len(records) == 0 {
		return "unknown"
	}
	return captureStatusFromEvidenceJSON(records[len(records)-1].Evidence)
}

func captureStatusFromEvidenceJSON(raw JSON) string {
	var evidence struct {
		ImageStatus string `json:"imageStatus"`
	}
	_ = json.Unmarshal(raw, &evidence)
	if evidence.ImageStatus == "" {
		return "unknown"
	}
	return evidence.ImageStatus
}

func (s *Service) mobileTask(ctx context.Context, repo *Repository, claim mobileClaimResponse) (*Task, error) {
	if claim.FactoryTaskNo != "" {
		task, err := repo.TaskByNo(ctx, claim.FactoryTaskNo)
		if err != nil {
			return nil, err
		}
		if task == nil || task.Status != "awaiting_second" {
			return nil, RejectionError("首磅任务不存在或已结束")
		}
		return task, nil
	}
	active, err := s.ActiveTask(ctx, claim.Plate)
	if err != nil {
		return nil, err
	}
	if active == nil {
		return nil, RejectionError("未找到待回磅任务")
	}
	task := active.Task
	return &task, nil
}

func (s *Service) finishMobileFailure(ctx context.Context, repo *Repository, token string, local localsite.Status, claim mobileClaimResponse, row *MobileHandoff, result MobileHandoffResult) {
	row.Status = MobileHandoffFailed
	row.Result = snapshot(result)
	row.Error = result.Message
	_ = repo.SaveMobileHandoff(context.WithoutCancel(ctx), row)
	_ = s.reportMobileResult(context.WithoutCancel(ctx), token, local.SiteCode, local.ScaleCode, claim, result)
}

func (s *Service) reportMobileResult(ctx context.Context, token, siteCode, scaleCode string, claim mobileClaimResponse, result MobileHandoffResult) error {
	firstAt, secondAt := time.Time{}, time.Time{}
	if result.FirstAt != nil {
		firstAt = *result.FirstAt
	}
	if result.SecondAt != nil {
		secondAt = *result.SecondAt
	}
	return s.reportMobileHandoff(ctx, mobileResultRequest{
		Token: token, SiteCode: siteCode, ScaleCode: scaleCode,
		Action: claim.Action, Status: result.Status,
		FactoryTaskNo: result.TaskNo, FactoryTicketNo: result.TicketNo,
		FirstWeightMilliTonne: int64(result.FirstWeight), FirstAt: firstAt,
		SecondWeightMilliTonne: int64(result.SecondWeight), SecondAt: secondAt,
		NetMilliTonne: int64(result.Net), CaptureStatus: result.CaptureStatus, Message: result.Message,
	})
}

func (s *Service) replayMobileResult(ctx context.Context, token, siteCode, scaleCode string, claim mobileClaimResponse, result MobileHandoffResult) {
	_ = s.reportMobileResult(context.WithoutCancel(ctx), token, siteCode, scaleCode, claim, result)
}

func failedMobileResult(claim mobileClaimResponse, message string) MobileHandoffResult {
	return MobileHandoffResult{HandoffID: claim.HandoffID, WeighingID: claim.WeighingID, Action: claim.Action, Status: "failed", Message: message}
}

func mobileActorName(account string) string {
	if name := strings.TrimSpace(account); name != "" {
		return name
	}
	return "手机扫码"
}

func decodeMobileResult(raw JSON) MobileHandoffResult {
	var result MobileHandoffResult
	_ = json.Unmarshal(raw, &result)
	return result
}

func mobileHandoffMessage(err error) string {
	switch {
	case errors.Is(err, ErrConditions):
		return "采集条件不满足，请保持车辆停稳后重试"
	case errors.Is(err, ErrWeight):
		return "毛重必须大于皮重"
	case errors.Is(err, ErrSession):
		return "地磅操作会话已失效，请重试"
	case errors.Is(err, ErrCaptureCameraRequired):
		return "强制抓拍已开启，但未指定抓拍摄像头"
	case errors.Is(err, ErrCapturePolicyChanged), errors.Is(err, ErrCameraConfigChanged):
		return "抓拍配置已变化，请重新扫码"
	case errors.Is(err, ErrMeasurementCapability):
		return "设备 Agent 不支持测量有效性检查，请升级 Agent"
	}
	if message := err.Error(); message != "" {
		return message
	}
	return "厂端采集失败"
}
