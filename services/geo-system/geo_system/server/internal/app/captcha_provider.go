package app

import (
	"strconv"
	"sync"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/infra/captcha"
)

// captchaVendorProvider 按【系统设置】(超管在后台运行时可改,5s 生效)构造并缓存打码 vendor。
//
// 打码配置(启用/服务商/端点/token/超时)存 system_settings 表,不再进 config.yaml——
// 超管在「系统设置 → 打码」里配,无需改文件/重启。Current() 每次读当前设置:配置签名不变则复用
// 缓存的 vendor;变了(如换 token)则重建。未启用 / 未配 token / 构造失败 → 返回 nil,
// 发文遇验证码回落人工兜底(与未接打码时行为一致)。token 只在进程内缓存签名,不落日志。
type captchaVendorProvider struct {
	settings *systemsettings.Service

	mu   sync.Mutex
	sig  string         // 上次构造用的配置签名(含 token);变化即重建
	vend captcha.Vendor // 缓存的 vendor(nil=未启用/构造失败)
}

func newCaptchaVendorProvider(s *systemsettings.Service) *captchaVendorProvider {
	return &captchaVendorProvider{settings: s}
}

// Current 返回当前生效的打码 vendor;未启用/未配 token/构造失败 → nil。供 SelfMediaHandler.CaptchaSolve 调用。
func (p *captchaVendorProvider) Current() captcha.Vendor {
	if p == nil || p.settings == nil {
		return nil
	}
	if !p.settings.Bool(systemsettings.CatCaptcha, systemsettings.KeyCaptchaEnabled) {
		return nil
	}
	token := p.settings.String(systemsettings.CatCaptcha, systemsettings.KeyCaptchaToken)
	if token == "" {
		return nil // 启用但没配 token:等同未启用,回落人工
	}
	vendor := p.settings.String(systemsettings.CatCaptcha, systemsettings.KeyCaptchaVendor)
	endpoint := p.settings.String(systemsettings.CatCaptcha, systemsettings.KeyCaptchaEndpoint)
	timeout := p.settings.Int(systemsettings.CatCaptcha, systemsettings.KeyCaptchaTimeoutMs)

	sig := vendor + "|" + endpoint + "|" + strconv.Itoa(timeout) + "|" + token
	p.mu.Lock()
	defer p.mu.Unlock()
	if sig == p.sig {
		return p.vend
	}
	p.sig = sig
	v, err := captcha.New(captcha.Options{
		Vendor: vendor, Endpoint: endpoint, Token: token, TimeoutMs: timeout,
	})
	if err != nil {
		p.vend = nil
	} else {
		p.vend = v
	}
	return p.vend
}
