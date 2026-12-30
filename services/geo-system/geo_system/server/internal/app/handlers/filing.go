// filing.go 备案号(ICP / 公安网备)展示辅助:由备案号文字推导可点击链接。
//
// 统一口径,供两处复用:
//   - 公开品牌端点 BrandingPublicHandler.Resolve(各控制台页脚/登录页消费,按 host 解析归属)
//   - 企业 AI 官网 SSR(siterender.go,把解析结果灌进 footer-credit 模板)
//
// 设计:只存备案号"文字",链接按规则推导:
//   - ICP:固定指向工信部备案系统(beian.miit.gov.cn),只要号非空就给链接。
//   - 公安网备:从号文字里抽出连续数字作为记录号,拼公安备案查询页;抽不到数字则不给链接。
package handlers

import (
	"regexp"
	"strings"

	renderengine "github.com/yuanxujie/geo-system/internal/render/site"
)

const (
	// icpFilingURL 工信部 ICP 备案查询/管理系统入口(全网统一,无需带号)。
	icpFilingURL = "https://beian.miit.gov.cn/"
	// gonganQueryPrefix 公安机关互联网站安全备案查询页;后接纯数字记录号。
	gonganQueryPrefix = "https://beian.mps.gov.cn/#/query/webSearch?code="
)

// filingDigitsRE 抽取公安网备号里的连续数字(记录号);号文字形如「京公网安备 11010802012345号」。
var filingDigitsRE = regexp.MustCompile(`\d+`)

// icpFilingLink ICP 号非空 → 工信部链接;空 → 空串(不展示链接)。
func icpFilingLink(icp string) string {
	if strings.TrimSpace(icp) == "" {
		return ""
	}
	return icpFilingURL
}

// gonganRecordCode 从公安网备号文字里抽出纯数字记录号(拼接所有数字段)。
func gonganRecordCode(gongan string) string {
	return strings.Join(filingDigitsRE.FindAllString(gongan, -1), "")
}

// gonganFilingLink 公安网备号里抽到数字 → 公安备案查询链接;抽不到 → 空串。
func gonganFilingLink(gongan string) string {
	code := gonganRecordCode(gongan)
	if code == "" {
		return ""
	}
	return gonganQueryPrefix + code
}

// buildFiling 组一份渲染用备案信息;两个号都空时返回 nil(模板里 {{ if .Filing }} 跳过)。
func buildFiling(icp, gongan string) *renderengine.Filing {
	icp = strings.TrimSpace(icp)
	gongan = strings.TrimSpace(gongan)
	if icp == "" && gongan == "" {
		return nil
	}
	return &renderengine.Filing{
		ICP:        icp,
		ICPLink:    icpFilingLink(icp),
		Gongan:     gongan,
		GonganLink: gonganFilingLink(gongan),
	}
}
