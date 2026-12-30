package systemsettings

import "strings"

type PortalNavOverride struct {
	Name string `json:"name,omitempty"`
	Desc string `json:"desc,omitempty"`
}

type portalNavSettingKey struct {
	Name string
	Desc string
}

var portalNavSettingKeys = map[string]portalNavSettingKey{
	"archive":     {Name: KeyPortalNavArchiveName, Desc: KeyPortalNavArchiveDesc},
	"corpus":      {Name: KeyPortalNavCorpusName, Desc: KeyPortalNavCorpusDesc},
	"endorse":     {Name: KeyPortalNavEndorseName, Desc: KeyPortalNavEndorseDesc},
	"matrix":      {Name: KeyPortalNavMatrixName, Desc: KeyPortalNavMatrixDesc},
	"storefront":  {Name: KeyPortalNavStorefrontName, Desc: KeyPortalNavStorefrontDesc},
	"metric":      {Name: KeyPortalNavMetricName, Desc: KeyPortalNavMetricDesc},
	"short_video": {Name: KeyPortalNavShortVideoName},
}

// NormalizePortalNavValue 校验并清洗平台设置页提交的导航字段。
func NormalizePortalNavValue(key, value string) (string, bool) {
	for _, keys := range portalNavSettingKeys {
		if key == keys.Name {
			return truncatePortalNav(strings.TrimSpace(value), 40), true
		}
		if keys.Desc != "" && key == keys.Desc {
			return truncatePortalNav(strings.TrimSpace(value), 120), true
		}
	}
	return "", false
}

// PortalNav 返回平台统一导航覆盖；空字段由企业端回落到内置默认文案。
func (s *Service) PortalNav() map[string]PortalNavOverride {
	out := make(map[string]PortalNavOverride)
	for section, keys := range portalNavSettingKeys {
		name := truncatePortalNav(strings.TrimSpace(s.Get(CatPortalNav, keys.Name)), 40)
		desc := ""
		if keys.Desc != "" {
			desc = truncatePortalNav(strings.TrimSpace(s.Get(CatPortalNav, keys.Desc)), 120)
		}
		if name != "" || desc != "" {
			out[section] = PortalNavOverride{Name: name, Desc: desc}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func truncatePortalNav(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
