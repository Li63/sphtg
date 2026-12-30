package selfmedia

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

var v2OnlinePageRulesVersionPattern = regexp.MustCompile(`^v2\.(\d{8})\.[1-9]\d*$`)

// A route change affects only records claimed after the settings transaction.
// An empty version preserves the already deployed online adapter.
const (
	toutiaoOnlinePageRulesVersion     = "2026-12-06.1"
	toutiaoStableCoverRulesVersion    = "2026-12-06.2"
	toutiaoFiveRulesVersion           = "2026-12-05.5"
	toutiaoFourRulesVersion           = "2026-12-05.4"
	toutiaoPriorRulesVersion          = "2026-12-05.3"
	toutiaoEarlierRulesVersion        = "2026-12-05.2"
	toutiaoIntermediateRulesVersion   = "2026-12-05.1"
	toutiaoPreviousRulesVersion       = "2026-11-27.2"
	zhihuOnlinePageRulesVersion       = "2026-11-26.3"
	sohuOnlinePageRulesVersion        = "2026-12-06.2"
	sohuPreviousCurrentRulesVersion   = "2026-12-06.1"
	sohuLastPageRulesVersion          = "2026-12-05.3"
	sohuIntermediatePageRulesVersion  = "2026-12-05.2"
	sohuPriorPageRulesVersion         = "2026-12-05.1"
	sohuPreviousPageRulesVersion      = "2026-12-02.2"
	baijiahaoOnlinePageRulesVersion   = "2026-12-05.4"
	baijiahaoDelayedModelRulesVersion = "2026-12-06.3"
	baijiahaoAllUnreadyRulesVersion   = "2026-12-06.4"
	baijiahaoFocusReprobeRulesVersion = "2026-12-06.5"
	baijiahaoWindowProbeRulesVersion  = "2026-12-06.6"
	baijiahaoLifecycleRulesVersion    = "2026-12-06.7"
	baijiahaoEditorShapeRulesVersion  = "2026-12-06.8"
	baijiahaoNativePasteRulesVersion  = "2026-12-06.9"
	baijiahaoServerSaveRulesVersion   = "2026-12-06.10"
	baijiahaoNextStableRulesVersion   = "2026-12-06.2"
	baijiahaoStableRulesVersion       = "2026-12-06.1"
	baijiahaoIntermediateRulesVersion = "2026-12-05.3"
	baijiahaoEarlierRulesVersion      = "2026-12-05.2"
	baijiahaoOlderRulesVersion        = "2026-12-05.1"
	baijiahaoPreviousRulesVersion     = "2026-12-02.3"
	// Sohu keeps its matrix target check; both adapters verify page identity at runtime.
	sohuOnlineRulesReady = true
	// Routing remains disabled unless explicitly selected in settings.
	baijiahaoOnlineRulesReady = true
)

func toutiaoUsesRuntimeSubjectBinding(version string) bool {
	return version == toutiaoOnlinePageRulesVersion || version == toutiaoStableCoverRulesVersion ||
		isV2OnlinePageRulesVersion(version)
}

func isV2OnlinePageRulesVersion(version string) bool {
	matches := v2OnlinePageRulesVersionPattern.FindStringSubmatch(version)
	if len(matches) != 2 {
		return false
	}
	_, err := time.Parse("20060102", matches[1])
	return err == nil
}

func reviewedOnlinePageRulesVersion(platformCode string) string {
	switch platformCode {
	case "toutiao":
		return toutiaoOnlinePageRulesVersion
	case "zhihu":
		return zhihuOnlinePageRulesVersion
	case "sohu":
		return sohuOnlinePageRulesVersion
	case "baijiahao":
		return baijiahaoOnlinePageRulesVersion
	default:
		return ""
	}
}

func onlinePageRulesExecutable(platformCode, version string) bool {
	if version == "" {
		return true
	}
	if !onlinePageRulesVersionAllowed(platformCode, version) {
		return false
	}
	switch platformCode {
	case "sohu":
		return sohuOnlineRulesReady
	case "baijiahao":
		return baijiahaoOnlineRulesReady
	default:
		return true
	}
}

func sohuUsesChildBindingVersion(version string) bool {
	return version == sohuOnlinePageRulesVersion || version == sohuPreviousCurrentRulesVersion ||
		isV2OnlinePageRulesVersion(version)
}

func baijiahaoUsesStableSubjectBinding(version string) bool {
	return version == baijiahaoStableRulesVersion || version == baijiahaoNextStableRulesVersion ||
		version == baijiahaoDelayedModelRulesVersion || version == baijiahaoAllUnreadyRulesVersion ||
		version == baijiahaoFocusReprobeRulesVersion || version == baijiahaoWindowProbeRulesVersion ||
		version == baijiahaoLifecycleRulesVersion || version == baijiahaoEditorShapeRulesVersion ||
		version == baijiahaoNativePasteRulesVersion || version == baijiahaoServerSaveRulesVersion ||
		isV2OnlinePageRulesVersion(version)
}

func onlinePageRulesVersionAllowed(platformCode, version string) bool {
	if reviewedOnlinePageRulesVersion(platformCode) != "" && isV2OnlinePageRulesVersion(version) {
		return true
	}
	return version == reviewedOnlinePageRulesVersion(platformCode) ||
		(platformCode == "toutiao" && version == toutiaoStableCoverRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoFiveRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoPreviousRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoFourRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoPriorRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoEarlierRulesVersion) ||
		(platformCode == "toutiao" && version == toutiaoIntermediateRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoIntermediateRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoNextStableRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoDelayedModelRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoAllUnreadyRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoFocusReprobeRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoWindowProbeRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoLifecycleRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoEditorShapeRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoNativePasteRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoServerSaveRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoStableRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoEarlierRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoOlderRulesVersion) ||
		(platformCode == "baijiahao" && version == baijiahaoPreviousRulesVersion) ||
		(platformCode == "sohu" && version == sohuPreviousPageRulesVersion) ||
		(platformCode == "sohu" && version == sohuPreviousCurrentRulesVersion) ||
		(platformCode == "sohu" && version == sohuLastPageRulesVersion) ||
		(platformCode == "sohu" && version == sohuPriorPageRulesVersion) ||
		(platformCode == "sohu" && version == sohuIntermediatePageRulesVersion)
}

func decodeOnlinePageRulesRoute(raw, platformCode string, accountID int64) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 8192 {
		return "", errors.New("invalid online page rules route")
	}
	var routes map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &routes); err != nil || routes == nil {
		return "", errors.New("invalid online page rules route")
	}
	selectedVersion := ""
	for code, value := range routes {
		expectedVersion := reviewedOnlinePageRulesVersion(code)
		if expectedVersion == "" {
			return "", errors.New("invalid online page rules route")
		}
		var config map[string]json.RawMessage
		if err := json.Unmarshal(value, &config); err != nil || len(config) != 2 {
			return "", errors.New("invalid online page rules route")
		}
		var version string
		if err := json.Unmarshal(config["version"], &version); err != nil ||
			!onlinePageRulesVersionAllowed(code, version) {
			return "", errors.New("invalid online page rules route")
		}
		selected := false
		if rawIDs, ok := config["account_ids"]; ok {
			var ids []int64
			if err := json.Unmarshal(rawIDs, &ids); err != nil ||
				len(ids) == 0 || len(ids) > 1000 {
				return "", errors.New("invalid online page rules route")
			}
			seen := map[int64]bool{}
			for _, id := range ids {
				if id <= 0 || seen[id] {
					return "", errors.New("invalid online page rules route")
				}
				seen[id] = true
			}
			selected = seen[accountID]
		} else if rawAll, ok := config["all_accounts"]; ok {
			var all bool
			if err := json.Unmarshal(rawAll, &all); err != nil || !all {
				return "", errors.New("invalid online page rules route")
			}
			selected = true
		} else {
			return "", errors.New("invalid online page rules route")
		}
		if platformCode == code && selected {
			selectedVersion = version
		}
	}
	return selectedVersion, nil
}

func onlineRuleSubjectHashValid(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func onlinePageRulesVersionTx(tx *gorm.DB, platformCode string, accountID int64) (string, error) {
	if reviewedOnlinePageRulesVersion(platformCode) == "" {
		return "", nil
	}
	var row systemsettings.Setting
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("setting_value").
		Where("category = ? AND setting_key = ?", settingsCategory, keyOnlinePageRulesRoutes).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return decodeOnlinePageRulesRoute(row.SettingValue, platformCode, accountID)
}
