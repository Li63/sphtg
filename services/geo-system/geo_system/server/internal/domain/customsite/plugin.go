// plugin.go CMS 接入插件分发:PbootCMS / EyouCMS 的免登录发布接口文件(我方官方实现)。
//
// 两个 CMS 官方 API 均为只读、无「写入文章」端点,业界通行做法是免登录发布接口文件。
// 我方把接口文件做成官方插件(plugins/*.php,go:embed 嵌入),客户在前端下载时注入
// 该站点的通信密钥(下载须登录 portal 且站点归属校验,密钥绝不落在无鉴权 URL 上),
// 上传到网站根目录即完成接入;传输协议与 webhook 完全一致(HMAC-SHA256 签名)。
package customsite

import (
	_ "embed"
	"strings"
)

// PluginFilename 插件在客户站点上的建议文件名(前端下载默认名与提示同源)。
const PluginFilename = "geo-connector.php"

//go:embed plugins/pbootcms.php
var pluginPbootCMS string

//go:embed plugins/eyoucms.php
var pluginEyouCMS string

// PluginFile 生成某站点的接入插件内容(注入该站点已保存的通信密钥),返回 (文件名, 内容)。
func (s *Service) PluginFile(tenantID, siteID int64) (string, []byte, error) {
	site, err := s.Get(tenantID, siteID)
	if err != nil {
		return "", nil, err
	}
	if !IsCMSPlugin(site.SiteType) {
		return "", nil, permanentf("该接入类型无需插件(仅 PbootCMS / EyouCMS 提供)")
	}
	secret, err := s.decryptWH(site)
	if err != nil {
		return "", nil, permanentf("通信密钥未配置或无法解密:请先在站点「编辑」里设置密钥并保存")
	}
	var tpl string
	switch site.SiteType {
	case TypePbootCMS:
		tpl = pluginPbootCMS
	case TypeEyouCMS:
		tpl = pluginEyouCMS
	}
	// 注入进 PHP 单引号字符串字面量:密钥可能是客户自填的任意串,须转义 \ 与 '。
	content := strings.Replace(tpl, "{{GEO_SECRET}}", phpSingleQuoteEscape(secret), 1)
	return PluginFilename, []byte(content), nil
}

// phpSingleQuoteEscape PHP 单引号字符串字面量转义(仅 \ 与 ' 两个元字符)。
func phpSingleQuoteEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `'`, `\'`)
}
