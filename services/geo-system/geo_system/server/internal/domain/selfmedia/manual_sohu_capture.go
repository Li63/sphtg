package selfmedia

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/go-rod/rod"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

type manualSohuProbe struct {
	RouteOK        bool   `json:"route_ok"`
	EditorReady    bool   `json:"editor_ready"`
	VisibleCount   int    `json:"visible_count"`
	VisibleName    string `json:"visible_name"`
	CurrentAccount string `json:"current_account"`
}

type manualSohuIdentity struct {
	SubjectID  string
	TargetName string
	ChildID    string
	RawAccount string
}

const (
	manualSohuRouteUnconfirmed   = "sohu_manual_route_unconfirmed"
	manualSohuEditorUnconfirmed  = "sohu_manual_editor_unconfirmed"
	manualSohuVisibleUnconfirmed = "sohu_manual_visible_unconfirmed"
	manualSohuSubjectMissing     = "sohu_manual_subject_missing"
	manualSohuSubjectInvalid     = "sohu_manual_subject_invalid"
	manualSohuCaptureMismatch    = "sohu_manual_capture_mismatch"
	manualSohuProbeError         = "sohu_manual_probe_error"
)

var manualSohuSubjectID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func manualSohuReject(reason string) error {
	return fmt.Errorf("%w: %s", ErrManualCredentialReject, reason)
}

func parseManualSohuIdentity(p manualSohuProbe) (manualSohuIdentity, error) {
	if !p.RouteOK {
		return manualSohuIdentity{}, manualSohuReject(manualSohuRouteUnconfirmed)
	}
	if !p.EditorReady {
		return manualSohuIdentity{}, manualSohuReject(manualSohuEditorUnconfirmed)
	}
	target := strings.TrimSpace(p.VisibleName)
	if p.VisibleCount != 1 || target == "" || len(target) > 240 || strings.ContainsAny(target, "\r\n\t") {
		return manualSohuIdentity{}, manualSohuReject(manualSohuVisibleUnconfirmed)
	}
	if p.CurrentAccount == "" {
		return manualSohuIdentity{}, manualSohuReject(manualSohuSubjectMissing)
	}
	if len(p.CurrentAccount) > 65536 {
		return manualSohuIdentity{}, manualSohuReject(manualSohuSubjectInvalid)
	}
	var subject struct {
		ID       json.Number `json:"id"`
		Name     string      `json:"name"`
		NickName string      `json:"nickName"`
	}
	if err := json.Unmarshal([]byte(p.CurrentAccount), &subject); err != nil || !manualSohuSubjectID.MatchString(subject.ID.String()) {
		return manualSohuIdentity{}, manualSohuReject(manualSohuSubjectInvalid)
	}
	parent := strings.TrimSpace(subject.Name)
	if parent == "" {
		parent = strings.TrimSpace(subject.NickName)
	}
	if parent == "" || len(parent) > 240 || strings.ContainsAny(parent, "\r\n\t") {
		return manualSohuIdentity{}, manualSohuReject(manualSohuSubjectInvalid)
	}
	return manualSohuIdentity{SubjectID: subject.ID.String(), TargetName: target, RawAccount: p.CurrentAccount}, nil
}

func readManualSohuIdentity(page *rod.Page) (manualSohuIdentity, error) {
	const script = `() => {
      const visible = el => {
        const r = el.getBoundingClientRect(); const s = getComputedStyle(el);
        return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
      };
      const names = [...document.querySelectorAll('#header-user .user-name,.user-info-wrap .user-name,span.user-name')].filter(visible);
      const titles = [...document.querySelectorAll('input[placeholder*="请输入标题"]')].filter(visible);
      const bodies = [...document.querySelectorAll('.ql-editor[contenteditable="true"]')].filter(visible);
		let current = ''; try { current = sessionStorage.getItem('currentAccount') || ''; } catch (_) {}
      return JSON.stringify({
        route_ok: location.protocol === 'https:' && location.hostname === 'mp.sohu.com' &&
          location.pathname === '/mpfe/v4/contentManagement/news/addarticle' && !location.hash,
        editor_ready: titles.length === 1 && bodies.length === 1,
        visible_count: names.length,
        visible_name: names.length === 1 ? (names[0].textContent || '').trim() : '',
        current_account: current,
      });
    }`
	result, err := page.Eval(script)
	if err != nil || result == nil {
		return manualSohuIdentity{}, manualSohuReject(manualSohuProbeError)
	}
	var probe manualSohuProbe
	if err := json.Unmarshal([]byte(result.Value.Str()), &probe); err != nil {
		return manualSohuIdentity{}, manualSohuReject(manualSohuProbeError)
	}
	identity, err := parseManualSohuIdentity(probe)
	if err != nil {
		return manualSohuIdentity{}, err
	}
	// Optional read-only account scope does not change the editor or block login saving.
	if childID := readManualSohuChildID(page, identity); childID != "" {
		identity.ChildID = childID
	}
	return identity, nil
}

func bindManualSohuCredential(bundle *platform.CookieBundle, identity manualSohuIdentity) error {
	if bundle == nil {
		return manualSohuReject(manualSohuCaptureMismatch)
	}
	_, session := bundle.StorageForOrigin("https://mp.sohu.com")
	if session["currentAccount"] != identity.RawAccount ||
		identity.SubjectID == "" || identity.TargetName == "" {
		return manualSohuReject(manualSohuCaptureMismatch)
	}
	bundle.PrimaryOrigin = "https://mp.sohu.com"
	if bundle.Extra == nil {
		bundle.Extra = make(map[string]string)
	}
	bundle.Extra["sohu_target_account_name"] = identity.TargetName
	if identity.ChildID != "" {
		bundle.Extra[sohuChildIDExtraKey] = identity.ChildID
	}
	return nil
}
