//go:build !desktopacceptance

package main

import "errors"

type TargetArticleDryRunInput struct {
	AccountID          int64 `json:"account_id"`
	ArticleID          int64 `json:"article_id"`
	DeclareAIGenerated bool  `json:"declare_ai_generated"`
}

type TargetArticleDryRunResult struct {
	RunID           string `json:"run_id"`
	ArticleID       int64  `json:"article_id"`
	PlatformCode    string `json:"platform_code"`
	Status          string `json:"status"`
	OpenedEditor    bool   `json:"opened_editor"`
	FinalCheckpoint bool   `json:"final_checkpoint"`
	PlatformPostID  string `json:"platform_post_id"`
	SnapshotDigest  string `json:"snapshot_digest"`
}

func (a *App) RunTargetArticleDryRun(TargetArticleDryRunInput) (*TargetArticleDryRunResult, error) {
	return nil, errors.New("当前安装包未启用目标文章 dry-run")
}
