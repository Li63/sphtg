package selfmedia

import (
	"encoding/json"
	"github.com/go-rod/rod"
	"strings"
	"time"
)

// The official same-origin account list is read without touching the editor.
func readManualSohuChildID(page *rod.Page, identity manualSohuIdentity) string {
	const script = `() => fetch('/mpbp/bp/account/listV2', {method:'GET', credentials:'same-origin', redirect:'error'})
  .then(r => { const u = new URL(r.url); return r.ok && !r.redirected &&
    u.origin === location.origin && u.pathname === '/mpbp/bp/account/listV2' &&
    !u.search && !u.hash ? r.text() : ''; }).catch(() => '')`
	result, err := page.Timeout(4 * time.Second).Eval(script)
	if err != nil || result == nil {
		return ""
	}
	return parseManualSohuChildID([]byte(result.Value.Str()), identity)
}

type manualSohuChildCard struct {
	ID       json.Number `json:"id"`
	NickName string      `json:"nickName"`
}

func parseManualSohuChildID(raw []byte, identity manualSohuIdentity) string {
	if len(raw) == 0 || len(raw) > 262144 {
		return ""
	}
	var response struct {
		Success *bool       `json:"success"`
		Code    json.Number `json:"code"`
		Data    struct {
			Data []struct {
				AccountInfos []struct {
					ID       json.Number `json:"id"`
					Status   json.Number `json:"status"`
					Name     string      `json:"name"`
					NickName string      `json:"nickName"`
				} `json:"accountInfos"`
				ManagerAccounts []manualSohuChildCard `json:"managerAccounts"`
				AuthorAccounts  []manualSohuChildCard `json:"authorAccounts"`
			} `json:"data"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Success != nil && !*response.Success || response.Code.String() != "8800000" && (response.Success == nil || !*response.Success) {
		return ""
	}
	var parent struct {
		ID       json.Number `json:"id"`
		Status   json.Number `json:"status"`
		Name     string      `json:"name"`
		NickName string      `json:"nickName"`
	}
	if json.Unmarshal([]byte(identity.RawAccount), &parent) != nil || !sohuNumericID.MatchString(parent.ID.String()) || parent.ID.String() != identity.SubjectID || parent.Status.String() == "" {
		return ""
	}
	parentName := strings.TrimSpace(parent.Name)
	if parentName == "" {
		parentName = strings.TrimSpace(parent.NickName)
	}
	if parentName == "" || len(response.Data.Data) == 0 || len(response.Data.Data) > 100 {
		return ""
	}
	matches := 0
	targetMatches := 0
	paired := ""
	seen := map[string]bool{}
	for _, group := range response.Data.Data {
		foundParent := 0
		children := []string{}
		for _, account := range group.AccountInfos {
			name := strings.TrimSpace(account.Name)
			if name == "" {
				name = strings.TrimSpace(account.NickName)
			}
			if account.ID.String() == parent.ID.String() && account.Status.String() == parent.Status.String() && name == parentName {
				foundParent++
				matches++
			}
		}
		for _, accounts := range [][]manualSohuChildCard{group.ManagerAccounts, group.AuthorAccounts} {
			for _, account := range accounts {
				id := account.ID.String()
				name := strings.TrimSpace(account.NickName)
				if !sohuNumericID.MatchString(id) || name == "" {
					return ""
				}
				key := id + "\x00" + name
				if seen[key] {
					return ""
				}
				seen[key] = true
				if name == identity.TargetName {
					targetMatches++
					children = append(children, id)
				}
			}
		}
		if foundParent == 1 && len(children) == 1 {
			if paired != "" {
				return ""
			}
			paired = children[0]
		}
	}
	if matches != 1 || targetMatches != 1 || paired == "" {
		return ""
	}
	return paired
}
