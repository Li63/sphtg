// imagesource.go 生成文章「配图来源」(AI 生成 / 图库分类随机选)的公共解析与校验。
//
// 封面与正文插图各自独立选择来源:
//   - source = "ai"(默认):走 AI 生图(多米)。
//   - source = "gallery":从指定图库分类(0=默认分类)随机选一张已有图片,跳过 AI 与计费。
//
// 单篇生成(article.go)与批量生成(batchtask.go)共用本文件的解析/校验,口径一致。
package handlers

import (
	"fmt"

	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// resolveImageSource 归一化来源串:非 "gallery" 一律视作 "ai"(向后兼容老前端不传)。
// 与 imagejob.NormalizeSourceMode 同口径,集中复用一处定义。
func resolveImageSource(s string) string {
	return imagejob.NormalizeSourceMode(s)
}

// coerceImageSourcesForTenant 企业级「AI 生图」开关(image_gen_enabled,默认关闭,迁移 0152)
// 关闭时把传入来源里的 'ai' 就地降级为 'gallery'。前端已按开关隐藏「AI 生成」选项,这里兜底
// 老前端缓存/直连 API 仍传 'ai' 的情况。tenants 为 nil 或读库失败按放行处理(best-effort)。
func coerceImageSourcesForTenant(tenants *tenant.Service, tenantID int64, sources ...*string) {
	if tenants == nil {
		return
	}
	o, err := tenants.Get(tenantID)
	if err != nil || o == nil || o.ImageGenEnabled == 1 {
		return
	}
	for _, s := range sources {
		if s != nil && *s == imagejob.SourceModeAI {
			*s = imagejob.SourceModeGallery
		}
	}
}

// validateGalleryCategoryNonEmpty 若来源是图库,校验该分类有图;空则返回友好错误供 handler 回 400。
//
// 设计(对应需求「无图报错提示先上传」):在提交入口同步拦截,让用户立刻知道要先传图,
// 而不是任务跑到一半才失败。mediaSvc 为 nil(测试)或来源非图库时跳过;校验本身故障不阻断生成
// (worker 的 runGallery 还有一道兜底判空)。
func validateGalleryCategoryNonEmpty(mediaSvc *media.Service, tenantID int64, source string, catID int64, label string) error {
	if mediaSvc == nil || source != imagejob.SourceModeGallery {
		return nil
	}
	n, err := mediaSvc.CountByCategory(tenantID, catID)
	if err != nil {
		return nil
	}
	if n == 0 {
		return fmt.Errorf("所选「%s」图库分类暂无图片,请先到媒体图库该分类上传图片后再生成", label)
	}
	return nil
}
