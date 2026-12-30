package platform

import (
	"context"
	"testing"
	"time"
)

func TestViewerSessionCloseCancelsAndRejectsNewViewer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	viewers := NewViewerSession(ctx)
	viewerCtx, release, ok := viewers.Attach()
	if !ok {
		t.Fatal("first viewer should attach")
	}

	viewers.BeginClose()
	cancel()
	select {
	case <-viewerCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("viewer context was not cancelled")
	}
	if _, _, ok := viewers.Attach(); ok {
		t.Fatal("viewer attached after close began")
	}
	if viewers.Wait(10 * time.Millisecond) {
		t.Fatal("wait should time out while viewer is still attached")
	}
	release()
	if !viewers.Wait(time.Second) {
		t.Fatal("viewer did not release")
	}
}

func TestViewerSessionReleaseIsIdempotent(t *testing.T) {
	viewers := NewViewerSession(context.Background())
	_, release, ok := viewers.Attach()
	if !ok {
		t.Fatal("viewer should attach")
	}
	release()
	release()
	if !viewers.Wait(time.Second) {
		t.Fatal("viewer session should be idle")
	}
}

func TestViewerSessionCanReopenAfterViewerDrains(t *testing.T) {
	viewers := NewViewerSession(context.Background())
	oldCtx, release, ok := viewers.Attach()
	if !ok {
		t.Fatal("viewer should attach")
	}
	viewers.BeginClose()
	if oldCtx.Err() == nil {
		t.Fatal("old viewer context should be cancelled")
	}
	if viewers.Reopen() {
		t.Fatal("must not reopen while old viewer is attached")
	}
	release()
	if !viewers.Reopen() {
		t.Fatal("viewer session should reopen after drain")
	}
	newCtx, newRelease, ok := viewers.Attach()
	if !ok || newCtx.Err() != nil {
		t.Fatal("new viewer should attach to a live context")
	}
	newRelease()
}
