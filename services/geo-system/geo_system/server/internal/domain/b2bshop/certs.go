package b2bshop

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

var htmlTagPattern = regexp.MustCompile(`<[^>]+>`)

func certRejectReason(data json.RawMessage) string {
	var result map[string]json.RawMessage
	if json.Unmarshal(data, &result) != nil {
		return ""
	}
	var reason string
	if raw, ok := result["rejectreason"]; ok && json.Unmarshal(raw, &reason) == nil {
		cleaned := strings.TrimSpace(htmlTagPattern.ReplaceAllString(reason, ""))
		return cleaned
	}
	return ""
}

func certStatus(data json.RawMessage, fallback string) string {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || trimmed == "false" || trimmed == "{}" || trimmed == "[]" || trimmed == `""` {
		return "unsubmitted"
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(data, &result) != nil {
		return fallback
	}
	if len(result) == 0 {
		return "unsubmitted"
	}
	if certRejectReason(data) != "" {
		return "rejected"
	}
	for _, key := range []string{"status", "cert_status", "state"} {
		value := strings.ToLower(strings.Trim(string(result[key]), "\""))
		switch value {
		case "approved", "1", "已通过", "通过":
			return "approved"
		case "pending", "0", "审核中":
			return "pending"
		case "rejected", "failed", "2", "-1", "未通过", "已驳回":
			return "rejected"
		case "unsubmitted", "none", "未提交", "未认证":
			return "unsubmitted"
		}
	}
	return fallback
}

func (svc *Service) Certs(ctx context.Context, tenantID int64) (Params, error) {
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return nil, err
	}
	result := Params{}
	for _, cert := range []struct{ kind, name, status string }{{"2", "personal", shop.PersonalCertStatus}, {"3", "enterprise", shop.EnterpriseCertStatus}} {
		data, err := svc.request(ctx, CertGet, Params{"uid": shop.HyUID, "type": cert.kind})
		if err != nil {
			return nil, err
		}
		status := certStatus(data, cert.status)
		column := cert.name + "_cert_status"
		if cert.status == "approved" && status != "rejected" {
			status = cert.status
		}
		if status != cert.status {
			if err := svc.db.Model(shop).Where(column+" = ?", cert.status).Update(column, status).Error; err != nil {
				return nil, err
			}
		}
		result[cert.name], result[column] = data, status
		result[cert.name+"_reject_reason"] = certRejectReason(data)
	}
	return result, nil
}

func (svc *Service) SubmitCert(ctx context.Context, tenantID int64, enterprise, patch bool, input Params) (json.RawMessage, error) {
	shop, err := activeShop(svc.db, tenantID)
	if err != nil {
		return nil, err
	}
	kind, column := "2", "personal_cert_status"
	if enterprise {
		if shop.EnterpriseCertStatus == "approved" {
			return nil, ErrApproved
		}
		kind, column = "3", "enterprise_cert_status"
	}
	params := subset(input, "name", "idcard")
	addLicense(params, input, "license")
	if !enterprise {
		addLicense(params, input, "license2")
	}
	required := []string{"name", "idcard", "license"}
	if !enterprise {
		required = append(required, "license2")
	}
	for _, key := range required {
		if value, ok := params[key].(string); !ok || strings.TrimSpace(value) == "" {
			return nil, ErrInvalid
		}
	}
	params["uid"], params["type"] = shop.HyUID, kind
	if enterprise {
		data, err := svc.request(ctx, CertGet, Params{"uid": shop.HyUID, "type": kind})
		if err != nil {
			// 严格 fail-closed：上游认证状态查询失败时一律拦截，防止覆盖已通过的企业认证。
			return nil, err
		}
		remoteStatus := certStatus(data, "")
		switch remoteStatus {
		case "approved":
			if err := svc.db.Model(shop).Update(column, "approved").Error; err != nil {
				return nil, err
			}
			return nil, ErrApproved
		case "unsubmitted", "pending", "rejected":
		default:
			return nil, ErrPending
		}
	}
	endpoint := CertPost
	if patch {
		endpoint = CertPatch
	}
	data, err := svc.request(ctx, endpoint, params)
	if err != nil {
		return nil, err
	}
	err = svc.db.Model(shop).Where(column+" <> ?", "approved").Update(column, certStatus(data, "pending")).Error
	return data, err
}
