package selfmedia

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

var sohuMatrixSubjectID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// Reuse the target already captured with the encrypted login session. A
// platform_subject_hash is optional for old accounts; the adapter verifies the
// actual editor subject before every write and before final submission.
func versionedSohuMatrixTargetBound(bundle *platform.CookieBundle, publicConfig map[string]string) bool {
	if bundle == nil {
		return false
	}
	// Extra is the selected child label. currentAccount describes the parent
	// authenticated subject, so its name must never become the child target.
	target := strings.TrimSpace(bundle.Extra["sohu_target_account_name"])
	if target == "" || len(target) > 240 || strings.ContainsAny(target, "\r\n\t") {
		return false
	}
	configured := strings.TrimSpace(publicConfig["sohu_target_account_name"])
	if configured != "" && configured != target {
		return false
	}
	_, storage := bundle.StorageForOrigin("https://mp.sohu.com")
	if raw := storage["currentAccount"]; raw != "" {
		var current struct {
			ID       json.Number `json:"id"`
			Name     string      `json:"name"`
			NickName string      `json:"nickName"`
		}
		if err := json.Unmarshal([]byte(raw), &current); err != nil ||
			!sohuMatrixSubjectID.MatchString(current.ID.String()) ||
			(strings.TrimSpace(current.Name) == "" && strings.TrimSpace(current.NickName) == "") {
			return false
		}
	}
	return true
}
