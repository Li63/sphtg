//go:build desktopacceptance && !desktopdev

package main

import "testing"

func TestAcceptanceBuildExposesDryRunWithoutLocalHTTP(t *testing.T) {
	app := &App{}
	if !app.InternalCapabilities().DesktopDryRun {
		t.Fatal("acceptance build did not expose internal desktop dry-run")
	}
	if app.InternalCapabilities().TargetArticleDryRun {
		t.Fatal("single-platform acceptance exposed real-article dry-run")
	}
	if _, err := app.RunTargetArticleDryRun(TargetArticleDryRunInput{
		AccountID: 7, ArticleID: 9,
	}); err == nil {
		t.Fatal("single-platform acceptance accepted a real article")
	}
	if app.InternalCapabilities().QueuePublishing {
		t.Fatal("acceptance build exposed regular publishing queue")
	}
	if err := app.StartPublishBatch(); err == nil {
		t.Fatal("acceptance build accepted regular publish batch")
	}
	if err := (&PublishCoordinator{}).StartBatch(); err == nil {
		t.Fatal("acceptance coordinator accepted regular publish batch")
	}
	app.startPublishCoordinator()
	if app.publisher != nil {
		if app.publisher.cancel != nil || app.publisher.done != nil {
			t.Fatal("acceptance build started regular queue polling")
		}
	}
}
