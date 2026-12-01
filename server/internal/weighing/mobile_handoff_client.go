package weighing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

const (
	mobileHandoffClaimPath     = "/api/v1/grain-outbound/handoffs/claim"
	mobileHandoffResultPath    = "/api/v1/grain-outbound/handoffs/result"
	mobileHandoffTerminatePath = "/api/v1/grain-outbound/handoffs/terminate"
	mobileAdmissionClaimPath   = "/api/v1/grain-outbound/admissions/claim"
	mobileHoldCurrentPath      = "/api/v1/grain-outbound/holds/current"
	mobileHoldReleasePath      = "/api/v1/grain-outbound/holds/release"
	mobileHoldReconcilePath    = "/api/v1/grain-outbound/holds/reconcile"
)

func (s *Service) claimMobileHandoff(ctx context.Context, token, siteCode, scaleCode string) (mobileClaimResponse, error) {
	if s.masterSyncAddress == "" {
		return mobileClaimResponse{}, fmt.Errorf("云端地址未配置")
	}
	// A scan is an operator-facing action; keep a cloud outage from blocking
	// the serial scanner for the shared 30s sync timeout.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileHandoffClaimPath, nil)
	if err != nil {
		return mobileClaimResponse{}, err
	}
	body, _ := json.Marshal(map[string]any{"token": token, "siteCode": siteCode, "scaleCode": scaleCode})
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return mobileClaimResponse{}, err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端拒绝扫码"
		}
		return mobileClaimResponse{}, RejectionError(message)
	}
	var result mobileClaimResponse
	if err := json.Unmarshal(envelope.Data, &result); err != nil {
		return mobileClaimResponse{}, RejectionError("云端扫码响应无效")
	}
	return result, nil
}

func (s *Service) reportMobileHandoff(ctx context.Context, in mobileResultRequest) error {
	if s.masterSyncAddress == "" {
		return fmt.Errorf("云端地址未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileHandoffResultPath, nil)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(in)
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端接收扫码结果失败"
		}
		return fmt.Errorf("%s", message)
	}
	return nil
}

func (s *Service) terminateMobileHandoff(ctx context.Context, siteCode, taskNo, reason string) error {
	if s.masterSyncAddress == "" {
		return nil
	}
	target, err := syncV4URL(s.masterSyncAddress, mobileHandoffTerminatePath, nil)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(mobileTerminateRequest{SiteCode: siteCode, FactoryTaskNo: taskNo, Reason: reason})
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端未确认终止"
		}
		return fmt.Errorf("%s", message)
	}
	return nil
}

func (s *Service) claimMobileAdmission(ctx context.Context, token, siteCode, scaleCode string) (MobileAdmissionResult, error) {
	if s.masterSyncAddress == "" {
		return MobileAdmissionResult{}, fmt.Errorf("云端地址未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileAdmissionClaimPath, nil)
	if err != nil {
		return MobileAdmissionResult{}, err
	}
	body, _ := json.Marshal(map[string]any{"token": token, "siteCode": siteCode, "scaleCode": scaleCode})
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return MobileAdmissionResult{}, err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端拒绝称重二维码"
		}
		return MobileAdmissionResult{}, RejectionError(message)
	}
	var result MobileAdmissionResult
	if err := json.Unmarshal(envelope.Data, &result); err != nil {
		return MobileAdmissionResult{}, RejectionError("云端称重二维码响应无效")
	}
	return result, nil
}

func (s *Service) fetchMobileHold(ctx context.Context, siteCode, scaleCode string) (*MobileScaleHold, error) {
	if s.masterSyncAddress == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileHoldCurrentPath, url.Values{
		"siteCode": {siteCode}, "scaleCode": {scaleCode},
	})
	if err != nil {
		return nil, err
	}
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端读取称重台占用失败"
		}
		return nil, fmt.Errorf("%s", message)
	}
	var result mobileHoldEnvelope
	if err := json.Unmarshal(envelope.Data, &result); err != nil {
		return nil, fmt.Errorf("云端称重台占用响应无效")
	}
	return result.Hold, nil
}

func (s *Service) reconcileMobileResult(ctx context.Context, in mobileResultRequest) error {
	if s.masterSyncAddress == "" {
		return fmt.Errorf("云端地址未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileHoldReconcilePath, nil)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(in)
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端拒绝补传厂端结果"
		}
		return fmt.Errorf("%s", message)
	}
	return nil
}

func (s *Service) releaseMobileHold(ctx context.Context, siteCode, scaleCode, reason, operator string) error {
	if s.masterSyncAddress == "" {
		return fmt.Errorf("云端地址未配置")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := syncV4URL(s.masterSyncAddress, mobileHoldReleasePath, nil)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"siteCode": siteCode, "scaleCode": scaleCode, "reason": reason, "operator": operator})
	envelope, status, err := s.syncV4Client.do(ctx, http.MethodPost, target, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK || envelope.Code != http.StatusOK {
		message := envelope.Message
		if message == "" {
			message = "云端未确认强制释放"
		}
		return RejectionError(message)
	}
	return nil
}
