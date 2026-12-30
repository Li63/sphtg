package app

import (
	"errors"
	"sync"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platform/captchaocr"
	"github.com/yuanxujie/geo-system/internal/infra/embedder"
)

// lazyCaptcha 是注入给 selfmedia 的字符验证码 OCR 识别器(B站发布弹的 gaia 字符码)。
//
// 懒构造的原因:captchaocr 引擎依赖 onnxruntime 共享库,而该库由内置 embedding 的
// Installer 在启动期后台异步下载(storage/embed/runtime/),app 装配时多半还没就绪。
// 验证码只在「真正发布 B站」时才需要(远晚于启动),故把引擎构造推迟到首次 Recognize:
//   - 引擎已建好 → 直接识别;
//   - 未建好 → 取 Installer 的 runtime 路径;为空(还没下载完)则报错让该次回落人工兜底,
//     下次发布重试时 runtime 通常已就绪,自然建好并缓存;
//   - 构造失败(CGO=0 的 stub、runtime 损坏)→ 返回错误,publisher 回落人工。
//
// captchaocr 与 embedding 后端共用同一份 onnxruntime 进程级环境(captchaocr.New 内部已
// 用 ort.IsInitialized 判重,谁先初始化都安全),并取自同一个 Installer 的 runtime 路径。
type lazyCaptcha struct {
	installer *embedder.Installer
	log       *zap.Logger

	mu  sync.Mutex
	eng *captchaocr.Engine
}

// newLazyCaptcha 构造懒识别器。installer 为 nil 时 Recognize 永远报错(优雅回落人工)。
func newLazyCaptcha(installer *embedder.Installer, log *zap.Logger) *lazyCaptcha {
	return &lazyCaptcha{installer: installer, log: log}
}

// Recognize 识别一张验证码图(jpeg/png 字节),返回识别出的字符串。实现 platform.CaptchaSolver。
func (c *lazyCaptcha) Recognize(img []byte) (string, error) {
	eng, err := c.engine()
	if err != nil {
		return "", err
	}
	return eng.Recognize(img)
}

// engine 取(或惰性构造)OCR 引擎。串行化构造,只成功构造一次后缓存复用。
func (c *lazyCaptcha) engine() (*captchaocr.Engine, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.eng != nil {
		return c.eng, nil
	}
	if c.installer == nil {
		return nil, errors.New("captcha: 未配置 embedding Installer,无法定位 onnxruntime 运行时")
	}
	ortPath := c.installer.Status().RuntimePath
	if ortPath == "" {
		return nil, errors.New("captcha: onnxruntime 运行时尚未就绪(内置 embedding 仍在下载),本次回落人工")
	}
	eng, err := captchaocr.New(ortPath)
	if err != nil {
		return nil, err
	}
	c.eng = eng
	if c.log != nil {
		c.log.Info("captcha OCR engine ready", zap.String("onnxruntime", ortPath))
	}
	return eng, nil
}
