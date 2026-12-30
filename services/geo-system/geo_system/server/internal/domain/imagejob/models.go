// Package imagejob AI 生图任务域。
//
// 角色:
//
//	接 portal handler/articlecover/automation,统一以"任务 + 后台 worker + 状态表"
//	方式跑生图,前端轮询 status 即可,不再 HTTP 长连接等 10 分钟。
//
// 模块:
//
//	models.go     GORM 模型 + 枚举常量
//	repository.go 纯 SQL 访问层
//	prompts.go    场景化 prompt 模板(gallery / article_cover)
//	service.go    业务编排 + 后台 worker
package imagejob

import (
	"encoding/json"
	"time"
)

// Scene 业务场景。worker 按 scene 决定 prompt 配方 + 完成后的副作用(如回写 article.cover_url)。
type Scene string

const (
	SceneGallery      Scene = "gallery"
	SceneArticleCover Scene = "article_cover"
	// SceneArticleInline 文章正文里的插图任务。
	//
	// 调用语义:每个任务对应文章正文里的一个占位符 ![alt](inline://N) — 由
	// generation 在生成后扫描提交。worker 完成后会:
	//   1) 把 inline://N 在 article.content_md / content 里替换为本地 result_url
	//   2) auto_save=true 时把图片入图库(media)
	//
	// 占位符约定见 article.InlinePlaceholderRegex / generation 的 prompt 增强。
	SceneArticleInline Scene = "article_inline"
)

func (s Scene) Valid() bool {
	switch s {
	case SceneGallery, SceneArticleCover, SceneArticleInline:
		return true
	}
	return false
}

// Status 任务状态机。
//
//	pending   → 刚入库,worker 尚未开跑
//	running   → worker 跑中(LLM 改写 / duomi 提交 / 轮询 / 本地化)
//	finalizing → worker 已取得最终写入权，正在回写图库/文章；不再允许取消
//	succeeded → result_url + media_id 就绪
//	failed    → error_message 就绪,不再重试(用户可重新发起新任务)
//	cancelled → 用户取消或服务关闭中断，对应正文占位符已清理
type Status string

const (
	StatusPending    Status = "pending"
	StatusRunning    Status = "running"
	StatusFinalizing Status = "finalizing"
	StatusSucceeded  Status = "succeeded"
	StatusFailed     Status = "failed"
	StatusCancelled  Status = "cancelled"
)

// IsTerminal 终态判定:终态任务不再被 worker / restart 流程动。
func (s Status) IsTerminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

// Job AI 生图任务记录。
//
// 多租户隔离:所有"按租户查"的 repo 方法都强制 WHERE tenant_id,handler 层不绕过。
// 前端响应:scene/related_id/status/progress/result_url/error_message 就够画 UI 了,
// prompt_enhanced 也回前端便于"展示生成时用了什么 prompt"。
type Job struct {
	ID             int64           `gorm:"primaryKey" json:"id"`
	TenantID       int64           `gorm:"not null;index" json:"tenant_id"`
	UserID         int64           `gorm:"not null;default:0" json:"user_id"`
	Scene          string          `gorm:"size:32;not null" json:"scene"`
	RelatedID      int64           `gorm:"not null;default:0" json:"related_id"`
	InlineSeq      string          `gorm:"size:24;not null;default:''" json:"-"`
	PromptRaw      string          `gorm:"type:text;not null" json:"prompt_raw"`
	PromptEnhanced string          `gorm:"type:text;not null" json:"prompt_enhanced"`
	Refs           json.RawMessage `gorm:"type:json" json:"refs,omitempty"`
	Size           string          `gorm:"size:32;not null;default:''" json:"size"`
	Quality        string          `gorm:"size:16;not null;default:''" json:"quality"`
	AutoSave       int8            `gorm:"not null;default:1" json:"auto_save"`
	Status         string          `gorm:"size:16;not null;default:'pending'" json:"status"`
	Progress       uint8           `gorm:"not null;default:0" json:"progress"`
	ResultURL      string          `gorm:"size:500;not null;default:''" json:"result_url"`
	MediaID        int64           `gorm:"not null;default:0" json:"media_id"`
	DuomiTaskID    string          `gorm:"size:64;not null;default:''" json:"duomi_task_id"`
	ErrorMessage   string          `gorm:"size:500;not null;default:''" json:"error_message"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// TableName GORM 默认会拆 ImageGenJob → image_gen_jobs,这里显式钉死避免改包名后表名漂。
func (Job) TableName() string { return "image_gen_jobs" }
