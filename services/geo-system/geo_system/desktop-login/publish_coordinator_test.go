package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/auth"
	"github.com/yuanxujie/geo-system/desktop-login/internal/browser"
	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

func TestSafeAssetName(t *testing.T) {
	tests := []struct {
		id, source, contentType, want string
	}{
		{"cover", "https://cdn.example/a.png?x=1", "image/jpeg", "cover.png"},
		{"inline/1", "inline://one", "image/webp", "inline-1.webp"},
		{"", "https://cdn.example/no-extension", "image/gif", "asset.gif"},
	}
	for _, test := range tests {
		if got := safeAssetName(test.id, test.source, test.contentType); got != test.want {
			t.Fatalf("safeAssetName(%q)=%q want %q", test.id, got, test.want)
		}
	}
}

func TestPreparedInlineImagesKeepOriginalBodyReferences(t *testing.T) {
	for _, platformCode := range []string{"toutiao", "baijiahao"} {
		t.Run(platformCode, func(t *testing.T) {
			const sourceRef = "/uploads/article/image.jpg"
			const content = "正文\n\n![图一](" + sourceRef + ")\n\n![图二](" + sourceRef + ")\n\n![图三](" + sourceRef + ")"
			coordinator, _ := recoveryCoordinator(t, "http://localhost")
			task := &api.PublishTask{
				PlatformCode: platformCode,
				Article:      api.PublishTaskArticle{ID: 5707, Title: "测试标题", Content: content},
				Assets:       []api.PublishTaskAsset{{ID: "inline-0", Kind: "inline", SourceRef: sourceRef}},
			}
			image := []byte("local-image-test")
			digest := sha256.Sum256(image)
			article, assets, err := coordinator.prepareAssetsWithDownload(
				context.Background(), task, t.TempDir(),
				func(_ context.Context, _ *api.Client, _ string, destination *os.File, _ int64) (*api.DownloadedAsset, error) {
					if _, writeErr := destination.Write(image); writeErr != nil {
						return nil, writeErr
					}
					return &api.DownloadedAsset{ContentType: "image/jpeg", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(image))}, nil
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			if article.Content != content {
				t.Fatalf("%s body image references changed: %q", platformCode, article.Content)
			}
			if len(assets) != 1 || article.InlineImages[sourceRef] != assets[0].Path {
				t.Fatalf("original image reference must map to the verified local asset: %+v", assets)
			}
			if filepath.Base(assets[0].Path) == filepath.Base(sourceRef) {
				t.Fatal("test asset must have a different generated filename to catch lookup failures")
			}
		})
	}
}

func TestParsePublishedAt(t *testing.T) {
	if parsePublishedAt("") != nil || parsePublishedAt("not-a-time") != nil {
		t.Fatal("invalid publish timestamps must remain unset")
	}
	if parsed := parsePublishedAt("2026-10-08T10:20:30Z"); parsed == nil || parsed.UTC().Year() != 2026 {
		t.Fatalf("valid timestamp was not parsed: %v", parsed)
	}
}

func TestPublishBatchRequiresOneExplicitGrantAndUsesGeneration(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	coordinator := &PublishCoordinator{
		cancel:    cancel,
		done:      make(chan struct{}),
		batchWake: make(chan struct{}, 1),
		view:      PublishAgentView{CanStart: true, Status: "idle", UnknownIDs: []int64{6150}},
	}
	var successes int
	var successMu sync.Mutex
	var wg sync.WaitGroup
	for index := 0; index < 12; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if coordinator.StartBatch() == nil {
				successMu.Lock()
				successes++
				successMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if successes != 1 {
		t.Fatalf("concurrent starts created %d batch grants", successes)
	}
	if got := coordinator.View().UnknownIDs; len(got) != 0 {
		t.Fatalf("new batch retained old unknown record identities: %+v", got)
	}
	firstGeneration := coordinator.batchGeneration
	if !coordinator.claimAuthorizedLocked(firstGeneration) {
		t.Fatal("current batch generation did not authorize its claim")
	}
	if err := coordinator.StopBatch(); err != nil {
		t.Fatal(err)
	}
	coordinator.mu.Lock()
	coordinator.view.CanStart = true
	coordinator.mu.Unlock()
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	if coordinator.claimAuthorizedLocked(firstGeneration) {
		t.Fatal("a claim from the revoked batch was authorized by a newer batch")
	}
	if !coordinator.claimAuthorizedLocked(coordinator.batchGeneration) {
		t.Fatal("new batch generation was not authorized")
	}
}

func TestStopBatchCancelsActiveTaskAndRevokesFurtherClaims(t *testing.T) {
	taskCtx, taskCancel := context.WithCancel(context.Background())
	coordinator := &PublishCoordinator{
		view:            PublishAgentView{Active: true, BatchActive: true, Status: "running"},
		taskCancel:      taskCancel,
		batchGeneration: 4,
	}
	if err := coordinator.StopBatch(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-taskCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("stopping the batch did not cancel the active task")
	}
	view := coordinator.View()
	if view.BatchActive || view.CanStart || view.Status != "stopping" || !coordinator.taskStopped {
		t.Fatalf("batch was not safely revoked: %+v stopped=%v", view, coordinator.taskStopped)
	}
	if coordinator.batchGeneration != 5 {
		t.Fatalf("batch generation was not revoked: %d", coordinator.batchGeneration)
	}
}

func TestStopBatchBetweenClaimAndExecuteReleasesWithoutStartingSidecar(t *testing.T) {
	released := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/release") {
			released++
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	coordinator.view = PublishAgentView{Active: true, BatchActive: true, Status: "starting"}
	coordinator.batchGeneration = 4

	if err := coordinator.StopBatch(); err != nil {
		t.Fatal(err)
	}
	outcome := coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
	}, 4)
	if outcome != publishOutcomeBlocked || released != 1 {
		t.Fatalf("revoked claim was not safely released: outcome=%v released=%d", outcome, released)
	}
	if calls := strings.Join(sidecarClient.snapshot(), ","); calls != "" {
		t.Fatalf("sidecar started after batch revocation: %s", calls)
	}
}

func TestUncertainClaimRevokesBatchUntilAnotherExplicitStart(t *testing.T) {
	coordinator := &PublishCoordinator{
		view:            PublishAgentView{BatchActive: true, Status: "batch_starting"},
		batchGeneration: 7,
	}
	coordinator.stopBatchAfterUncertainClaim(context.DeadlineExceeded)
	view := coordinator.View()
	if view.BatchActive || view.CanStart || view.Status != "claim_uncertain" {
		t.Fatalf("uncertain claim retained an automatic drain grant: %+v", view)
	}
	if coordinator.batchGeneration != 8 {
		t.Fatalf("uncertain claim did not revoke its generation: %d", coordinator.batchGeneration)
	}
}

func TestRecordBatchOutcomeOnlyCountsConfirmedTerminalResults(t *testing.T) {
	coordinator := &PublishCoordinator{view: PublishAgentView{BatchActive: true, RecordID: 6150}}
	coordinator.recordBatchOutcome(publishOutcomeSuccess)
	coordinator.recordBatchOutcome(publishOutcomeFailed)
	coordinator.recordBatchOutcome(publishOutcomeUnknown)
	view := coordinator.View()
	if view.BatchProcessed != 3 || view.BatchSucceeded != 1 || view.BatchFailed != 1 || view.BatchUnknown != 1 || !view.BatchActive {
		t.Fatalf("unexpected terminal counters: %+v", view)
	}
	if !reflect.DeepEqual(view.UnknownIDs, []int64{6150}) {
		t.Fatalf("unknown record identity was lost: %+v", view.UnknownIDs)
	}
	coordinator.update(func(view *PublishAgentView) { view.RecordID = 6322 })
	if got := coordinator.View().UnknownIDs; !reflect.DeepEqual(got, []int64{6150}) {
		t.Fatalf("later task replaced unknown record identity: %+v", got)
	}
	coordinator.recordBatchOutcome(publishOutcomeBlocked)
	view = coordinator.View()
	if view.BatchProcessed != 3 || view.BatchActive || view.CanStart {
		t.Fatalf("blocked outcome advanced or preserved the batch grant: %+v", view)
	}
}

func TestConfirmedTerminalOutcomeUsesAcknowledgedEvent(t *testing.T) {
	failed := []sidecar.PublishEvent{{EventType: "publish_failed"}}
	rejected := []sidecar.PublishEvent{{EventType: "publish_failed", Payload: map[string]any{"code": "content_rejected"}}}
	complete := []sidecar.PublishEvent{{EventType: "publish_complete"}}
	if got := confirmedTerminalOutcome(failed, false); got != publishOutcomeFailed {
		t.Fatalf("pre-submit failure outcome=%v", got)
	}
	if got := confirmedTerminalOutcome(failed, true); got != publishOutcomeUnknown {
		t.Fatalf("post-checkpoint failure outcome=%v", got)
	}
	if got := confirmedTerminalOutcome(rejected, true); got != publishOutcomeFailed {
		t.Fatalf("authoritative post-checkpoint rejection outcome=%v", got)
	}
	if got := confirmedTerminalOutcome(complete, true); got != publishOutcomeSuccess {
		t.Fatalf("completion outcome=%v", got)
	}
	if got := confirmedTerminalOutcome(nil, false); got != publishOutcomeBlocked {
		t.Fatalf("missing terminal event outcome=%v", got)
	}
}

func TestInternalDryRunControlSessionUsesCoordinatorControlsAndDetachesByOwner(t *testing.T) {
	coordinator := &PublishCoordinator{view: PublishAgentView{Active: true}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := coordinator.attachLocalTaskControl("dry-run-a", cancel); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.attachLocalTaskControl("dry-run-b", cancel); err == nil {
		t.Fatal("a second control session replaced the active dry-run")
	}
	coordinator.detachLocalTaskControl("dry-run-b")
	if coordinator.taskSession != "dry-run-a" {
		t.Fatal("a non-owner detached the active dry-run control session")
	}
	if err := coordinator.CancelActive(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("CancelActive did not cancel the internal dry-run context")
	}
	coordinator.detachLocalTaskControl("dry-run-a")
	if coordinator.taskSession != "" || coordinator.taskCancel != nil || coordinator.taskStopped {
		t.Fatalf("internal control session was not cleared: session=%q stopped=%v", coordinator.taskSession, coordinator.taskStopped)
	}
}

func TestContainsCheckpointRequest(t *testing.T) {
	if containsCheckpointRequest([]sidecar.PublishEvent{{EventType: "human_activity"}}) {
		t.Fatal("ordinary events must not be mistaken for a checkpoint")
	}
	if !containsCheckpointRequest([]sidecar.PublishEvent{{EventType: "checkpoint_request"}}) {
		t.Fatal("revalidation checkpoint must be processed before acknowledgement")
	}
}

func TestValidateCheckpointPayloadBindsArticleAndFingerprint(t *testing.T) {
	valid := json.RawMessage(`{"articleId":9,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","submittedTitle":"最终标题","taskChallenge":"challenge-a"}`)
	if err := validateCheckpointPayload(valid, 9, "challenge-a"); err != nil {
		t.Fatalf("valid checkpoint rejected: %v", err)
	}
	if err := validateCheckpointPayload(valid, 10, "challenge-a"); err == nil {
		t.Fatal("checkpoint for another article was accepted")
	}
	if err := validateCheckpointPayload(valid, 9, "challenge-b"); err == nil {
		t.Fatal("checkpoint with another task challenge was accepted")
	}
	if err := validateCheckpointPayload(valid, 9, ""); err == nil {
		t.Fatal("checkpoint was accepted without an expected task challenge")
	}
	missingTitle := json.RawMessage(`{"articleId":9,"contentFingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","taskChallenge":"challenge-a"}`)
	if err := validateCheckpointPayload(missingTitle, 9, "challenge-a"); err == nil {
		t.Fatal("checkpoint was accepted without the final submitted title")
	}
	if err := validateCheckpointPayload(json.RawMessage(`{"articleId":9,"contentFingerprint":"short","taskChallenge":"challenge-a"}`), 9, "challenge-a"); err == nil {
		t.Fatal("invalid content fingerprint was accepted")
	}
}

func TestAuthoritativeJournalRejectionDistinguishesLeaseLossFromOffline(t *testing.T) {
	if !authoritativeJournalRejection(&api.ResponseError{StatusCode: http.StatusConflict, Code: "publish_lease_conflict", Message: "lost"}) {
		t.Fatal("typed lease rejection not recognized")
	}
	for _, message := range []string{"publish_lease_conflict", "request failed: HTTP 403", "request failed: HTTP 404", "request failed: HTTP 409", "request failed: HTTP 410", "HTTP 503"} {
		if authoritativeJournalRejection(errors.New(message)) {
			t.Fatalf("untyped error incorrectly discarded recovery state: %q", message)
		}
	}
	if authoritativeJournalRejection(&api.ResponseError{StatusCode: http.StatusConflict, Code: "publish_event_gap", Message: "gap"}) {
		t.Fatal("unrelated typed API rejection discarded recovery state")
	}
}

func TestPendingEventsAreUpsertedAndRemovedBySequence(t *testing.T) {
	events := upsertPendingEvent(nil, api.PublishTaskEvent{EventSequence: 3, CurrentStep: "first"})
	events = upsertPendingEvent(events, api.PublishTaskEvent{EventSequence: 3, CurrentStep: "replacement"})
	if len(events) != 1 || events[0].CurrentStep != "replacement" {
		t.Fatalf("pending event must be replaced idempotently: %#v", events)
	}
	events = upsertPendingEvent(events, api.PublishTaskEvent{EventSequence: 4})
	events = removePendingEvent(events, 3)
	if len(events) != 1 || events[0].EventSequence != 4 {
		t.Fatalf("only acknowledged sequence should be removed: %#v", events)
	}
}

func TestJournalPersistsUnacknowledgedEvent(t *testing.T) {
	store := securestore.NewEphemeralForTesting()
	coordinator := &PublishCoordinator{store: store}
	if err := coordinator.saveJournal(publishJournal{
		RecordID: 18, AttemptID: "attempt", LeaseID: "lease", EventSequence: 2,
		PendingEvents: []api.PublishTaskEvent{{EventSequence: 3, EventType: "human_activity"}},
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(publishJournalName)
	if err != nil {
		t.Fatal(err)
	}
	var saved publishJournal
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.PendingEvents) != 1 || saved.PendingEvents[0].EventSequence != 3 {
		t.Fatalf("unacknowledged event was not persisted: %#v", saved.PendingEvents)
	}
}

func TestRecoverJournalReplaysEventThenReleasesAttempt(t *testing.T) {
	var mu sync.Mutex
	paths := make([]string, 0, 2)
	sequences := make([]uint64, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var event api.PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		mu.Lock()
		paths = append(paths, request.URL.Path)
		sequences = append(sequences, event.EventSequence)
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, store := recoveryCoordinator(t, server.URL)
	event := api.PublishTaskEvent{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 1,
		AgentName: "PublishCoordinator", EventType: "human_activity", ControlMode: "human_active",
		CurrentStep: "人工操作中", OccurredAt: time.Now()}
	if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
		PendingEvents: []api.PublishTaskEvent{event}}); err != nil {
		t.Fatal(err)
	}

	if err := coordinator.recoverJournal(context.Background()); err != nil {
		t.Fatalf("recover journal: %v", err)
	}
	if _, err := store.Get(publishJournalName); !errors.Is(err, securestore.ErrNotFound) {
		t.Fatalf("recovered journal was not removed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	wantPaths := []string{"/api/v1/desktop/publish-tasks/42/events", "/api/v1/desktop/publish-tasks/42/release"}
	if !reflect.DeepEqual(paths, wantPaths) || !reflect.DeepEqual(sequences, []uint64{1, 2}) {
		t.Fatalf("unexpected recovery requests: paths=%v sequences=%v", paths, sequences)
	}
}

func TestRecoverJournalPreservesCompletionResult(t *testing.T) {
	var completed api.PublishCompleteRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/desktop/publish-tasks/42/complete" {
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&completed); err != nil {
			t.Errorf("decode completion: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, store := recoveryCoordinator(t, server.URL)
	completion := api.PublishCompleteRequest{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
		PlatformPostID: "234567", PublishedURL: "https://blog.csdn.net/example/article/details/234567"}
	event := api.PublishTaskEvent{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
		AgentName: "ResultVerifierAgent", EventType: "publish_complete", ControlMode: "agent", OccurredAt: time.Now()}
	if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
		PlatformCode: "csdn", EventSequence: 4, Checkpointed: true,
		PendingEvents: []api.PublishTaskEvent{event}, PendingCompletion: &completion}); err != nil {
		t.Fatal(err)
	}

	if err := coordinator.recoverJournal(context.Background()); err != nil {
		t.Fatalf("recover completion: %v", err)
	}
	if completed.PlatformPostID != completion.PlatformPostID || completed.PublishedURL != completion.PublishedURL || completed.EventSequence != 5 {
		t.Fatalf("completion result was not replayed intact: %+v", completed)
	}
	if _, err := store.Get(publishJournalName); !errors.Is(err, securestore.ErrNotFound) {
		t.Fatalf("completed journal was not removed: %v", err)
	}
}

func TestRecoverJournalRejectsCompletionWithoutPlatformArticleURL(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		paths = append(paths, request.URL.Path)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	completion := api.PublishCompleteRequest{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
		PlatformPostID: "234567"}
	event := api.PublishTaskEvent{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
		AgentName: "ResultVerifierAgent", EventType: "publish_complete", ControlMode: "agent", OccurredAt: time.Now()}
	if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
		PlatformCode: "csdn", EventSequence: 4, Checkpointed: true,
		PendingEvents: []api.PublishTaskEvent{event}, PendingCompletion: &completion}); err != nil {
		t.Fatal(err)
	}

	if err := coordinator.recoverJournal(context.Background()); err != nil {
		t.Fatalf("recover invalid completion: %v", err)
	}
	if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/release" {
		t.Fatalf("unsafe completion was not released as unknown: %v", paths)
	}
}

func TestRecoverJournalRejectsCompletionWithoutCausalReceipt(t *testing.T) {
	for _, test := range []struct {
		platform, id, articleURL string
	}{
		{"zhihu", "1234567890123456789", "https://zhuanlan.zhihu.com/p/1234567890123456789"},
		{"eastmoney", "20260901141122932186870", "https://caifuhao.eastmoney.com/news/20260901141122932186870"},
	} {
		t.Run(test.platform, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			completion := api.PublishCompleteRequest{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
				PlatformPostID: test.id, PublishedURL: test.articleURL}
			event := api.PublishTaskEvent{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
				AgentName: "ResultVerifierAgent", EventType: "publish_complete", OccurredAt: time.Now()}
			if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
				PlatformCode: test.platform, EventSequence: 4, Checkpointed: true,
				PendingEvents: []api.PublishTaskEvent{event}, PendingCompletion: &completion}); err != nil {
				t.Fatal(err)
			}
			if err := coordinator.recoverJournal(context.Background()); err != nil {
				t.Fatalf("recover unsafe completion: %v", err)
			}
			if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/release" {
				t.Fatalf("uncausal completion was replayed: %v", paths)
			}
		})
	}
}

func TestDesktopPlatformPostIDRejectsEmptyAndPlaceholders(t *testing.T) {
	for _, value := range []string{"", "ok", "success", "has space", "line\nbreak"} {
		if validDesktopPlatformPostID(value) {
			t.Fatalf("invalid platform post ID %q was accepted", value)
		}
	}
	for _, value := range []string{"123456", "abcDEF123", "456789_100001", "url:https://www.example.com/p/opaque"} {
		if !validDesktopPlatformPostID(value) {
			t.Fatalf("stable platform post ID %q was rejected", value)
		}
	}
}

func TestDesktopSuccessEvidenceRequiresCanonicalPlatformArticleURL(t *testing.T) {
	valid := []struct {
		platform, id, publishedURL, wantID, wantURL string
	}{
		{"toutiao", "", "https://WWW.TOUTIAO.COM/article/123456#result", "123456", "https://www.toutiao.com/article/123456"},
		{"csdn", "", "https://blog.csdn.net/example/article/details/234567", "234567", "https://blog.csdn.net/example/article/details/234567"},
		{"baijiahao", "", "https://baijiahao.baidu.com/s?id=345678&a=1", "345678", "https://baijiahao.baidu.com/s?a=1&id=345678"},
		{"jianshu", "", "https://www.jianshu.com/p/abcDEF123", "abcDEF123", "https://www.jianshu.com/p/abcDEF123"},
		{"sohu", "", "https://www.sohu.com/a/456789_100001", "456789_100001", "https://www.sohu.com/a/456789_100001"},
		{"csdn", "", "https://blog.csdn.net/example/article/details/review-token", "url:https://blog.csdn.net/example/article/details/review-token", "https://blog.csdn.net/example/article/details/review-token"},
	}
	for _, test := range valid {
		gotID, gotURL, ok := normalizeDesktopSuccessEvidence(test.platform, test.id, test.publishedURL)
		if !ok || gotID != test.wantID || gotURL != test.wantURL {
			t.Fatalf("normalize evidence=(%q,%q,%t), want (%q,%q,true): %+v", gotID, gotURL, ok, test.wantID, test.wantURL, test)
		}
	}
	invalid := []struct {
		platform, id, publishedURL string
	}{
		{"csdn", "234567", ""},
		{"csdn", "234567", "https://evil.test/article/details/234567"},
		{"csdn", "234567", "https://blog.csdn.net/manage/article"},
		{"sohu", "other-id", "https://www.sohu.com/a/456789_100001"},
		{"csdn", "unbound-id", "https://blog.csdn.net/example/article/details/review-token"},
	}
	for _, test := range invalid {
		if _, _, ok := normalizeDesktopSuccessEvidence(test.platform, test.id, test.publishedURL); ok {
			t.Fatalf("unsafe evidence accepted: %+v", test)
		}
	}
}

func TestZhihuCompletionRequiresThisSubmitNavigationAndMatchingArticle(t *testing.T) {
	const articleURL = "https://zhuanlan.zhihu.com/p/1234567890123456789"
	gotID, gotURL, ok := normalizeDesktopCompletionEvidence("zhihu", "1234567890123456789", articleURL, "post_submit_navigation")
	if !ok || gotID != "1234567890123456789" || gotURL != articleURL {
		t.Fatalf("valid post-submit article receipt rejected: id=%q url=%q ok=%t", gotID, gotURL, ok)
	}
	for _, test := range []struct {
		name, id, publishedURL, receipt string
	}{
		{"no causal receipt", "1234567890123456789", articleURL, ""},
		{"preexisting success UI", "1234567890123456789", articleURL, "scoped_success_ui"},
		{"wrong article ID", "9999999999999999999", articleURL, "post_submit_navigation"},
		{"missing article ID", "", articleURL, "post_submit_navigation"},
		{"missing URL", "1234567890123456789", "", "post_submit_navigation"},
		{"other host", "1234567890123456789", "https://www.zhihu.com/p/1234567890123456789", "post_submit_navigation"},
		{"lookalike host", "1234567890123456789", "https://zhuanlan.zhihu.com.evil.test/p/1234567890123456789", "post_submit_navigation"},
		{"editor URL", "1234567890123456789", "https://zhuanlan.zhihu.com/write", "post_submit_navigation"},
		{"ambiguous path", "1234567890123456789", articleURL + "/other", "post_submit_navigation"},
		{"tracking query", "1234567890123456789", articleURL + "?source=write", "post_submit_navigation"},
		{"fragment", "1234567890123456789", articleURL + "#success", "post_submit_navigation"},
		{"non numeric ID", "draft", "https://zhuanlan.zhihu.com/p/draft", "post_submit_navigation"},
		{"URL fallback", "url:" + articleURL, articleURL, "post_submit_navigation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if id, publishedURL, ok := normalizeDesktopCompletionEvidence("zhihu", test.id, test.publishedURL, test.receipt); ok {
				t.Fatalf("unsafe receipt accepted: id=%q url=%q", id, publishedURL)
			}
		})
	}
}

func TestZhihuPostCheckpointReceiptFailureStaysUnknown(t *testing.T) {
	for _, test := range []struct {
		name, receipt, url, previewURL string
	}{
		{"missing receipt", "", "https://zhuanlan.zhihu.com/p/1234567890123456789", ""},
		{"success UI", "scoped_success_ui", "https://zhuanlan.zhihu.com/p/1234567890123456789", ""},
		{"preview URL only", "post_submit_navigation", "", "https://zhuanlan.zhihu.com/p/1234567890123456789"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: "zhihu"}
			journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
				PlatformCode: "zhihu", EventSequence: 1, Checkpointed: true}
			status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
				PlatformPostID: "1234567890123456789", URL: test.url, PreviewURL: test.previewURL,
				SubmissionReceipt: test.receipt}, Events: []sidecar.PublishEvent{{Sequence: 2,
				EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
			done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
			if err != nil || !done || !checkpointed || coordinator.View().Status != "unknown" {
				t.Fatalf("unsafe receipt did not close unknown: done=%t checkpointed=%t err=%v view=%+v", done, checkpointed, err, coordinator.View())
			}
			if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/fail" || journal.PendingCompletion != nil {
				t.Fatalf("unsafe receipt reached success endpoint: paths=%v completion=%+v", paths, journal.PendingCompletion)
			}
		})
	}
}

func TestCausalPostCheckpointReceiptCompletesOnlyCurrentAttempt(t *testing.T) {
	for _, test := range []struct {
		platform, id, articleURL, receipt string
	}{
		{"zhihu", "1234567890123456789", "https://zhuanlan.zhihu.com/p/1234567890123456789", "post_submit_navigation"},
		{"eastmoney", "20260901141122932186870", "https://caifuhao.eastmoney.com/news/20260901141122932186870", "publish_api_accepted"},
	} {
		t.Run(test.platform, func(t *testing.T) {
			var completed api.PublishCompleteRequest
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/api/v1/desktop/publish-tasks/42/complete" {
					t.Errorf("unexpected request: %s", request.URL.Path)
				}
				if err := json.NewDecoder(request.Body).Decode(&completed); err != nil {
					t.Errorf("decode completion: %v", err)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: test.platform}
			journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
				PlatformCode: test.platform, EventSequence: 1, Checkpointed: true}
			status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
				PlatformPostID: test.id, URL: test.articleURL,
				SubmissionReceipt: test.receipt}, Events: []sidecar.PublishEvent{{Sequence: 2,
				EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
			done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
			if err != nil || !done || !checkpointed || coordinator.View().Status != "success" {
				t.Fatalf("causal receipt not completed: done=%t checkpointed=%t err=%v view=%+v", done, checkpointed, err, coordinator.View())
			}
			if completed.AttemptID != task.AttemptID || completed.LeaseID != task.LeaseID || completed.EventSequence != 2 ||
				completed.PlatformPostID != test.id || completed.PublishedURL != test.articleURL ||
				completed.SubmissionReceipt != test.receipt {
				t.Fatalf("completion not bound to current attempt and article: %+v", completed)
			}
		})
	}
}

func TestEastmoneyCompletionRequiresThisPublishAPIAndMatchingArticle(t *testing.T) {
	const articleURL = "https://caifuhao.eastmoney.com/news/20260901141122932186870"
	gotID, gotURL, ok := normalizeDesktopCompletionEvidence("eastmoney", "20260901141122932186870", articleURL, "publish_api_accepted")
	if !ok || gotID != "20260901141122932186870" || gotURL != articleURL {
		t.Fatalf("causal Eastmoney API receipt rejected: id=%q url=%q ok=%t", gotID, gotURL, ok)
	}
	if id, publishedURL, ok := normalizeDesktopCompletionEvidence("eastmoney", "ArtCode_2026-A", "https://caifuhao.eastmoney.com/news/ArtCode_2026-A", "publish_api_accepted"); !ok || id != "ArtCode_2026-A" || publishedURL != "https://caifuhao.eastmoney.com/news/ArtCode_2026-A" {
		t.Fatalf("contract-valid ArtCode was rejected: id=%q url=%q ok=%t", id, publishedURL, ok)
	}
	for _, test := range []struct {
		name, id, publishedURL, receipt string
	}{
		{"API only ID", "20260901141122932186870", "", "publish_api_accepted"},
		{"old list article", "20260901141122932186870", articleURL, ""},
		{"list UI receipt", "20260901141122932186870", articleURL, "post_submit_content_list"},
		{"wrong article ID", "20260901141122932186871", articleURL, "publish_api_accepted"},
		{"missing article ID", "", articleURL, "publish_api_accepted"},
		{"other host", "20260901141122932186870", "https://mp.eastmoney.com/news/20260901141122932186870", "publish_api_accepted"},
		{"lookalike host", "20260901141122932186870", "https://caifuhao.eastmoney.com.evil.test/news/20260901141122932186870", "publish_api_accepted"},
		{"management URL", "20260901141122932186870", "https://caifuhao.eastmoney.com/collect/pc_writer/index.html", "publish_api_accepted"},
		{"extra path", "20260901141122932186870", articleURL + "/other", "publish_api_accepted"},
		{"query", "20260901141122932186870", articleURL + "?from=manage", "publish_api_accepted"},
		{"fragment", "20260901141122932186870", articleURL + "#result", "publish_api_accepted"},
		{"placeholder ID", "draft", "https://caifuhao.eastmoney.com/news/draft", "publish_api_accepted"},
		{"invalid ID character", "a.b", "https://caifuhao.eastmoney.com/news/a.b", "publish_api_accepted"},
		{"URL fallback", "url:" + articleURL, articleURL, "publish_api_accepted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if id, publishedURL, ok := normalizeDesktopCompletionEvidence("eastmoney", test.id, test.publishedURL, test.receipt); ok {
				t.Fatalf("unsafe Eastmoney receipt accepted: id=%q url=%q", id, publishedURL)
			}
		})
	}
}

func TestEastmoneyPostCheckpointUncertainReceiptStaysUnknown(t *testing.T) {
	const articleURL = "https://caifuhao.eastmoney.com/news/20260901141122932186870"
	for _, test := range []struct {
		name, id, url, previewURL, receipt string
	}{
		{"API only ID", "20260901141122932186870", "", "", "publish_api_accepted"},
		{"historic list", "20260901141122932186870", articleURL, "", ""},
		{"preview URL only", "20260901141122932186870", "", articleURL, "publish_api_accepted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: "eastmoney"}
			journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
				PlatformCode: "eastmoney", EventSequence: 1, Checkpointed: true}
			status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
				PlatformPostID: test.id, URL: test.url, PreviewURL: test.previewURL,
				SubmissionReceipt: test.receipt}, Events: []sidecar.PublishEvent{{Sequence: 2,
				EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
			done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
			if err != nil || !done || !checkpointed || coordinator.View().Status != "unknown" {
				t.Fatalf("uncertain Eastmoney receipt did not close unknown: done=%t checkpointed=%t err=%v view=%+v", done, checkpointed, err, coordinator.View())
			}
			if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/fail" || journal.PendingCompletion != nil {
				t.Fatalf("uncertain Eastmoney receipt reached success endpoint: paths=%v completion=%+v", paths, journal.PendingCompletion)
			}
		})
	}
}

func TestEastmoneyReceiptCannotCompleteWithoutCheckpoint(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: "eastmoney"}
	journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
		PlatformCode: "eastmoney", EventSequence: 1}
	status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
		PlatformPostID: "20260901141122932186870", URL: "https://caifuhao.eastmoney.com/news/20260901141122932186870",
		SubmissionReceipt: "publish_api_accepted"}, Events: []sidecar.PublishEvent{{Sequence: 2,
		EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
	done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || done || checkpointed || requests != 0 || journal.PendingCompletion != nil {
		t.Fatalf("uncheckpointed receipt advanced: done=%t checkpointed=%t requests=%d completion=%+v err=%v",
			done, checkpointed, requests, journal.PendingCompletion, err)
	}
}

func TestPrivateDesktopCompletionReceiptWhitelist(t *testing.T) {
	for _, test := range []struct {
		platform, receipt string
	}{
		{"csdn", "publish_api_accepted"},
		{"baijiahao", "scoped_success_ui"},
		{"toutiao", "publish_api_accepted"},
		{"eastmoney", "publish_api_accepted"},
	} {
		if id, publishedURL, ok := normalizeDesktopCompletionEvidence(test.platform, "", "", test.receipt); !ok || id != "" || publishedURL != "" {
			t.Fatalf("private receipt rejected for %s/%s: id=%q url=%q ok=%t", test.platform, test.receipt, id, publishedURL, ok)
		}
	}
	for _, test := range []struct {
		platform, id, url, receipt string
	}{
		{"zhihu", "", "", "post_submit_navigation"},
		{"sohu", "", "", "publish_api_accepted"},
		{"csdn", "", "", "scoped_success_ui"},
		{"baijiahao", "", "", "publish_api_accepted"},
		{"toutiao", "", "", "post_submit_content_list"},
		{"eastmoney", "", "", ""},
		{"eastmoney", "123456", "", "publish_api_accepted"},
		{"eastmoney", "", "https://caifuhao.eastmoney.com/news/123456", "publish_api_accepted"},
	} {
		if id, publishedURL, ok := normalizeDesktopCompletionEvidence(test.platform, test.id, test.url, test.receipt); ok {
			t.Fatalf("private receipt bypassed platform/identity rule for %+v: id=%q url=%q", test, id, publishedURL)
		}
	}
}

func TestPrivateDesktopReceiptRequiresPersistedCheckpointAndCompletesCurrentAttempt(t *testing.T) {
	for _, test := range []struct {
		platform, receipt string
	}{
		{"csdn", "publish_api_accepted"},
		{"baijiahao", "scoped_success_ui"},
		{"toutiao", "publish_api_accepted"},
		{"eastmoney", "publish_api_accepted"},
	} {
		t.Run(test.platform, func(t *testing.T) {
			var completed api.PublishCompleteRequest
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				if err := json.NewDecoder(request.Body).Decode(&completed); err != nil {
					t.Errorf("decode completion: %v", err)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: test.platform}
			journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
				PlatformCode: test.platform, EventSequence: 1, Checkpointed: true}
			status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
				SubmissionReceipt: test.receipt}, Events: []sidecar.PublishEvent{{Sequence: 2,
				EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
			done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
			if err != nil || !done || !checkpointed || coordinator.View().Status != "success" {
				t.Fatalf("private receipt not completed: done=%t checkpointed=%t err=%v view=%+v", done, checkpointed, err, coordinator.View())
			}
			if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/complete" ||
				completed.AttemptID != task.AttemptID || completed.LeaseID != task.LeaseID || completed.EventSequence != 2 ||
				completed.PlatformPostID != "" || completed.PublishedURL != "" || completed.SubmissionReceipt != test.receipt {
				t.Fatalf("private completion not bound to current attempt: paths=%v completion=%+v", paths, completed)
			}
		})
	}
}

func TestPrivateDesktopReceiptCannotCompleteWithoutPersistedCheckpoint(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: "csdn"}
	journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
		PlatformCode: "csdn", EventSequence: 1}
	status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
		SubmissionReceipt: "publish_api_accepted"}, Events: []sidecar.PublishEvent{{Sequence: 2,
		EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
	done, _, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
	if err != nil || done || requests != 0 || journal.PendingCompletion != nil {
		t.Fatalf("unpersisted checkpoint advanced: done=%t requests=%d completion=%+v err=%v",
			done, requests, journal.PendingCompletion, err)
	}
}

func TestPrivateDesktopWrongReceiptStaysUnknown(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		paths = append(paths, request.URL.Path)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", PlatformCode: "baijiahao"}
	journal := publishJournal{RecordID: 42, AttemptID: task.AttemptID, LeaseID: task.LeaseID,
		PlatformCode: "baijiahao", EventSequence: 1, Checkpointed: true}
	status := &sidecar.PublishStatus{Status: "success", Result: &sidecar.PublishResult{
		SubmissionReceipt: "publish_api_accepted"}, Events: []sidecar.PublishEvent{{Sequence: 2,
		EventType: "publish_complete", AgentName: "ResultVerifierAgent", OccurredAt: time.Now()}}}
	done, _, err := coordinator.applyStatus(context.Background(), task, status, &journal, true)
	if err != nil || !done || coordinator.View().Status != "unknown" || journal.PendingCompletion != nil ||
		len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/fail" {
		t.Fatalf("wrong private receipt did not stay unknown: done=%t err=%v view=%+v paths=%v completion=%+v",
			done, err, coordinator.View(), paths, journal.PendingCompletion)
	}
}

func TestRecoverPrivateDesktopReceiptRequiresExactJournalIdentity(t *testing.T) {
	for _, test := range []struct {
		name, platform, receipt, completionAttempt string
		checkpointed                               bool
		wantComplete                               bool
	}{
		{"csdn accepted", "csdn", "publish_api_accepted", "attempt-a", true, true},
		{"baijia accepted", "baijiahao", "scoped_success_ui", "attempt-a", true, true},
		{"toutiao accepted", "toutiao", "publish_api_accepted", "attempt-a", true, true},
		{"eastmoney accepted", "eastmoney", "publish_api_accepted", "attempt-a", true, true},
		{"wrong receipt", "csdn", "scoped_success_ui", "attempt-a", true, false},
		{"zhihu unchanged", "zhihu", "post_submit_navigation", "attempt-a", true, false},
		{"missing checkpoint", "csdn", "publish_api_accepted", "attempt-a", false, false},
		{"wrong attempt", "csdn", "publish_api_accepted", "attempt-b", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var paths []string
			var completed api.PublishCompleteRequest
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				if strings.HasSuffix(request.URL.Path, "/complete") {
					if err := json.NewDecoder(request.Body).Decode(&completed); err != nil {
						t.Errorf("decode completion: %v", err)
					}
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			coordinator, _ := recoveryCoordinator(t, server.URL)
			completion := api.PublishCompleteRequest{AttemptID: test.completionAttempt, LeaseID: "lease-a",
				EventSequence: 5, SubmissionReceipt: test.receipt}
			event := api.PublishTaskEvent{AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 5,
				AgentName: "ResultVerifierAgent", EventType: "publish_complete", OccurredAt: time.Now()}
			if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
				PlatformCode: test.platform, EventSequence: 4, Checkpointed: test.checkpointed,
				PendingEvents: []api.PublishTaskEvent{event}, PendingCompletion: &completion}); err != nil {
				t.Fatal(err)
			}
			if err := coordinator.recoverJournal(context.Background()); err != nil {
				t.Fatal(err)
			}
			if test.wantComplete {
				if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/complete" ||
					completed.PlatformPostID != "" || completed.PublishedURL != "" || completed.SubmissionReceipt != test.receipt {
					t.Fatalf("valid private receipt not replayed exactly: paths=%v completion=%+v", paths, completed)
				}
			} else if len(paths) != 1 || paths[0] != "/api/v1/desktop/publish-tasks/42/release" {
				t.Fatalf("unsafe private receipt reached success: paths=%v", paths)
			}
		})
	}
}

func TestRecoverCheckpointedJournalReleasesAsPostSubmit(t *testing.T) {
	var released api.PublishTaskEvent
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/desktop/publish-tasks/42/release" {
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		if err := json.NewDecoder(request.Body).Decode(&released); err != nil {
			t.Errorf("decode release: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	if err := coordinator.saveJournal(publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
		EventSequence: 7, Checkpointed: true}); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.recoverJournal(context.Background()); err != nil {
		t.Fatalf("recover checkpointed journal: %v", err)
	}
	if released.EventSequence != 8 || released.EventType != "publish_released" {
		t.Fatalf("checkpointed attempt was not safely released: %+v", released)
	}
}

func recoveryCoordinator(t *testing.T, rawURL string) (*PublishCoordinator, securestore.Store) {
	t.Helper()
	base, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("access-token")
	client.SetDeviceIdentity("device-a", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	store := securestore.NewEphemeralForTesting()
	app := &App{api: client, origin: base, store: store}
	app.auth.Set("access-token", time.Now().Add(time.Hour), auth.User{ID: 7, TenantID: 42, Role: "org_admin"}, "device-a")
	return &PublishCoordinator{app: app, store: store}, store
}

func TestApplyStatusReplaysUnacknowledgedEventWithOriginalSequence(t *testing.T) {
	var mu sync.Mutex
	requests := make([]api.PublishTaskEvent, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/publish-tasks/42/events" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		var event api.PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		mu.Lock()
		requests = append(requests, event)
		attempt := len(requests)
		mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		if attempt == 1 {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = writer.Write([]byte(`{"error":"temporary outage"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := api.New(base)
	client.SetAccessToken("access-token")
	client.SetDeviceIdentity("device-a", ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	store := securestore.NewEphemeralForTesting()
	app := &App{api: client, origin: base, store: store}
	app.auth.Set("access-token", time.Now().Add(time.Hour), auth.User{ID: 7, TenantID: 42, Role: "org_admin"}, "device-a")
	coordinator := &PublishCoordinator{app: app, store: store}
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	status := &sidecar.PublishStatus{
		SessionID: "attempt-a", Status: "running", ControlMode: "human_active",
		CurrentAgent: "PublishCoordinator", CurrentStep: "人工操作中", Progress: 30,
		Events: []sidecar.PublishEvent{{
			Sequence: 1, AgentName: "PublishCoordinator", EventType: "human_activity",
			ControlMode: "human_active", CurrentStep: "人工操作中", Progress: 30,
			Payload: map[string]any{"type": "keydown"},
		}},
	}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}

	terminal, checkpointed, applyErr := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if applyErr != nil {
		t.Fatal(applyErr)
	}
	if terminal || checkpointed || journal.EventSequence != 0 || len(journal.PendingEvents) != 1 {
		t.Fatalf("failed upload advanced journal: terminal=%v checkpoint=%v journal=%+v", terminal, checkpointed, journal)
	}
	raw, err := store.Get(publishJournalName)
	if err != nil {
		t.Fatalf("pending event was not persisted: %v", err)
	}
	var persisted publishJournal
	if err := json.Unmarshal(raw, &persisted); err != nil || len(persisted.PendingEvents) != 1 {
		t.Fatalf("invalid persisted journal: %+v err=%v", persisted, err)
	}

	terminal, checkpointed, applyErr = coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if applyErr != nil {
		t.Fatal(applyErr)
	}
	if terminal || checkpointed || journal.EventSequence != 1 || len(journal.PendingEvents) != 0 {
		t.Fatalf("successful replay did not advance journal exactly once: terminal=%v checkpoint=%v journal=%+v", terminal, checkpointed, journal)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || requests[0].EventSequence != 1 || requests[1].EventSequence != 1 ||
		requests[0].EventType != requests[1].EventType {
		t.Fatalf("event was not replayed with its original identity: %+v", requests)
	}
}

func TestApplyStatusShowsUnknownAfterCheckpointedFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/publish-tasks/42/fail" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.view = PublishAgentView{Active: true, Status: "running", ControlMode: "final_submitting"}
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	status := &sidecar.PublishStatus{
		SessionID: "attempt-a", Status: "failed", ControlMode: "paused",
		CurrentAgent: "ResultVerifierAgent", CurrentStep: "平台响应超时", Progress: 95,
		Events: []sidecar.PublishEvent{{
			Sequence: 2, AgentName: "ResultVerifierAgent", EventType: "publish_failed",
			ControlMode: "paused", CurrentStep: "平台响应超时", Progress: 95,
		}},
		Result: &sidecar.PublishResult{ErrorCode: "timeout", ErrorDetail: "未能确认发布结果"},
	}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", EventSequence: 1, Checkpointed: true}

	terminal, checkpointed, applyErr := coordinator.applyStatus(context.Background(), task, status, &journal, true)
	if applyErr != nil {
		t.Fatal(applyErr)
	}
	if !terminal || !checkpointed || journal.EventSequence != 2 {
		t.Fatalf("checkpointed failure was not acknowledged: terminal=%v checkpointed=%v journal=%+v", terminal, checkpointed, journal)
	}
	view := coordinator.View()
	if view.Active || view.Status != "unknown" || view.CurrentStep != "最终提交结果未知，请人工核验" {
		t.Fatalf("desktop view diverged from authoritative unknown state: %+v", view)
	}
}

func TestApplyStatusRejectsCheckpointForAnotherArticleBeforeSubmit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/desktop/publish-tasks/42/fail" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		var event api.PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Errorf("decode failure: %v", err)
		}
		if event.EventType != "publish_failed" || event.EventSequence != 1 {
			t.Errorf("unsafe checkpoint was not converted to pre-submit failure: %+v", event)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.sidecar = &recordingPublishSidecar{}
	coordinator.view = PublishAgentView{Active: true, Status: "running", ControlMode: "agent"}
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
		Article: api.PublishTaskArticle{ID: 9}}
	status := &sidecar.PublishStatus{SessionID: "attempt-a", Status: "running", Events: []sidecar.PublishEvent{{
		Sequence: 1, AgentName: "PublishCoordinator", EventType: "checkpoint_request",
		ControlMode: "final_submitting", CurrentStep: "准备提交", Progress: 90,
		Payload: map[string]any{"articleId": 10, "contentFingerprint": strings.Repeat("a", 64), "submittedTitle": "最终标题", "taskChallenge": "challenge-a"},
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}

	terminal, checkpointed, applyErr := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if applyErr != nil {
		t.Fatal(applyErr)
	}
	if !terminal || checkpointed || journal.EventSequence != 1 {
		t.Fatalf("unsafe checkpoint did not fail before submit: terminal=%v checkpointed=%v journal=%+v", terminal, checkpointed, journal)
	}
	view := coordinator.View()
	if view.Status != "failed" || view.CurrentStep != "发布失败" {
		t.Fatalf("unexpected coordinator view after identity failure: %+v", view)
	}
	if got := confirmedTerminalOutcome(status.Events, false); got != publishOutcomeFailed {
		t.Fatalf("unsafe checkpoint rewrite did not propagate to batch outcome: %v", got)
	}
}

func TestAuthoritativeCheckpointDenialStopsSidecarAndFailsWithoutAck(t *testing.T) {
	for _, test := range []struct {
		name, responseCode, failureCode string
	}{
		{"invalid", "publish_checkpoint_invalid", "desktop_pre_submit_validation_failed"},
		{"circuit", "platform_circuit_open", "platform_circuit_open"},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkpointRequests, failureRequests := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/api/v1/desktop/publish-tasks/42/final-submit-checkpoint":
					checkpointRequests++
					writer.WriteHeader(http.StatusConflict)
					_, _ = fmt.Fprintf(writer, `{"code":%q,"error":"denied"}`, test.responseCode)
				case "/api/v1/desktop/publish-tasks/42/fail":
					failureRequests++
					var event api.PublishTaskEvent
					if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
						t.Errorf("decode failure event: %v", err)
					}
					if event.EventType != "publish_failed" || event.EventSequence != 1 {
						t.Errorf("denied checkpoint must become a same-sequence failure: %+v", event)
					}
					_, _ = writer.Write([]byte(`{"ok":true}`))
				default:
					t.Errorf("unexpected request: %s", request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			coordinator, _ := recoveryCoordinator(t, server.URL)
			sidecarClient := &recordingPublishSidecar{}
			coordinator.sidecar = sidecarClient
			task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
				CheckpointChallenge: "challenge-a", Article: api.PublishTaskArticle{ID: 9}}
			status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
				Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
					"articleId": 9, "contentFingerprint": strings.Repeat("a", 64),
					"submittedTitle": "最终标题", "taskChallenge": "challenge-a", "submitInitiator": "human",
				},
			}}}
			journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
			terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
			if err != nil || !terminal || checkpointed || journal.Checkpointed || journal.EventSequence != 1 || len(journal.PendingEvents) != 0 {
				t.Fatalf("denial was not durably retired: terminal=%v checkpointed=%v journal=%+v err=%v", terminal, checkpointed, journal, err)
			}
			if checkpointRequests != 1 || failureRequests != 1 || sidecarClient.checkpointAcks != 0 {
				t.Fatalf("unsafe checkpoint flow: checkpoints=%d failures=%d acks=%d", checkpointRequests, failureRequests, sidecarClient.checkpointAcks)
			}
			if calls := sidecarClient.snapshot(); len(calls) < 2 || calls[0] != "cancel" || calls[1] != "close" {
				t.Fatalf("sidecar was not stopped before failure reporting: %v", calls)
			}
			if status.Events[0].EventType != "publish_failed" || status.Result == nil || status.Result.ErrorCode != test.failureCode {
				t.Fatalf("denial was not converted to a pre-submit failure: %+v", status)
			}
		})
	}
}

func TestAutoFinalHumanCheckpointIsInterruptedLocally(t *testing.T) {
	checkpointRequests, failureRequests := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			checkpointRequests++
			t.Error("human intent on an auto lease must not request a final-submit checkpoint")
		} else if strings.HasSuffix(request.URL.Path, "/fail") {
			failureRequests++
		} else {
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-auto", LeaseID: "lease-auto",
		CheckpointChallenge: "challenge-auto", FinalSubmitMode: "auto_final", Article: api.PublishTaskArticle{ID: 9}}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
			"articleId": 9, "contentFingerprint": strings.Repeat("a", 64),
			"submittedTitle": "最终标题", "taskChallenge": "challenge-auto", "submitInitiator": "human",
		},
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-auto", LeaseID: "lease-auto"}
	terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || !terminal || checkpointed || checkpointRequests != 0 || failureRequests != 1 || sidecarClient.checkpointAcks != 0 {
		t.Fatalf("human interruption was not fail-closed: terminal=%v checkpointed=%v checkpoints=%d failures=%d acks=%d err=%v",
			terminal, checkpointed, checkpointRequests, failureRequests, sidecarClient.checkpointAcks, err)
	}
	if calls := sidecarClient.snapshot(); len(calls) < 2 || calls[0] != "cancel" || calls[1] != "close" {
		t.Fatalf("sidecar was not stopped: %v", calls)
	}
	if view := coordinator.View(); view.Status != "failed" {
		t.Fatalf("human interruption did not finish with a pre-submit failure: %+v", view)
	}
}

func TestLegacyManualFinalRejectsAgentCheckpointLocally(t *testing.T) {
	checkpointRequests, failureRequests := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			checkpointRequests++
		} else if strings.HasSuffix(request.URL.Path, "/fail") {
			failureRequests++
		} else {
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	// Older servers omit the mode. The desktop must still enforce a human
	// final click before it contacts the checkpoint endpoint.
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-manual", LeaseID: "lease-manual",
		CheckpointChallenge: "challenge-manual", Article: api.PublishTaskArticle{ID: 9}}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
			"articleId": 9, "contentFingerprint": strings.Repeat("a", 64),
			"submittedTitle": "最终标题", "taskChallenge": "challenge-manual", "submitInitiator": "agent",
		},
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-manual", LeaseID: "lease-manual"}
	terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || !terminal || checkpointed || checkpointRequests != 0 || failureRequests != 1 || sidecarClient.checkpointAcks != 0 {
		t.Fatalf("manual mode was not stopped before checkpoint: terminal=%v checkpointed=%v checkpoints=%d failures=%d acks=%d err=%v",
			terminal, checkpointed, checkpointRequests, failureRequests, sidecarClient.checkpointAcks, err)
	}
	if calls := sidecarClient.snapshot(); len(calls) < 2 || calls[0] != "cancel" || calls[1] != "close" {
		t.Fatalf("sidecar was not stopped: %v", calls)
	}
	if status.Events[0].EventType != "publish_failed" || status.Result == nil || status.Result.ErrorCode != "desktop_pre_submit_validation_failed" {
		t.Fatalf("unsafe manual checkpoint was not rewritten as pre-submit failure: %+v", status)
	}
}

func TestCheckpointLeaseConflictStopsWithoutReportingOnLostLease(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if !strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			t.Errorf("lost lease must not report a failure with a stale lease: %s", request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusConflict)
		_, _ = writer.Write([]byte(`{"code":"publish_lease_conflict","error":"lost"}`))
	}))
	defer server.Close()

	coordinator, store := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a",
		CheckpointChallenge: "challenge-a", Article: api.PublishTaskArticle{ID: 9}}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
			"articleId": 9, "contentFingerprint": strings.Repeat("a", 64),
			"submittedTitle": "最终标题", "taskChallenge": "challenge-a", "submitInitiator": "human",
		},
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || !terminal || checkpointed || requests != 1 || sidecarClient.checkpointAcks != 0 {
		t.Fatalf("lost lease did not stop safely: terminal=%v checkpointed=%v requests=%d acks=%d err=%v",
			terminal, checkpointed, requests, sidecarClient.checkpointAcks, err)
	}
	if _, err := store.Get(publishJournalName); !errors.Is(err, securestore.ErrNotFound) {
		t.Fatalf("stale checkpoint journal was not discarded: %v", err)
	}
	if calls := sidecarClient.snapshot(); len(calls) < 2 || calls[0] != "cancel" || calls[1] != "close" {
		t.Fatalf("sidecar was not stopped: %v", calls)
	}
	if view := coordinator.View(); view.Status != "lease_lost" {
		t.Fatalf("lost lease view was not reported: %+v", view)
	}
}

func TestCleanupStalePublishAssetDirsOnlyRemovesOldTaskDirectories(t *testing.T) {
	root := t.TempDir()
	oldTask := filepath.Join(root, "task-12-old")
	recentTask := filepath.Join(root, "task-13-current")
	unrelated := filepath.Join(root, "other-cache")
	for _, path := range []string{oldTask, recentTask, unrelated} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	oldTime := now.Add(-25 * time.Hour)
	if err := os.Chtimes(oldTask, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(unrelated, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := cleanupStalePublishAssetDirs(root, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldTask); !os.IsNotExist(err) {
		t.Fatalf("old task directory was not removed: %v", err)
	}
	for _, path := range []string{recentTask, unrelated} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("safe directory was removed: %s: %v", path, err)
		}
	}
}

func TestCleanupAllPublishAssetDirsRemovesOnlyTaskDirectories(t *testing.T) {
	root := t.TempDir()
	task := filepath.Join(root, "task-42-abandoned")
	unrelated := filepath.Join(root, "other-cache")
	for _, path := range []string{task, unrelated} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanupAllPublishAssetDirs(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(task); !os.IsNotExist(err) {
		t.Fatalf("abandoned task directory was not removed: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated cache directory was removed: %v", err)
	}
}

func TestAcceptanceAssetsSurviveRegularCoordinatorCleanup(t *testing.T) {
	cacheRoot := t.TempDir()
	regularRoot := publishAssetRootForMode(cacheRoot, false)
	acceptanceRoot := publishAssetRootForMode(cacheRoot, true)
	if regularRoot == acceptanceRoot {
		t.Fatal("acceptance and regular asset roots must be separate")
	}
	regularTask := filepath.Join(regularRoot, "task-regular")
	acceptanceTask := filepath.Join(acceptanceRoot, "task-dry-run-active")
	for _, directory := range []string{regularTask, acceptanceTask} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanupAllPublishAssetDirs(regularRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(regularTask); !os.IsNotExist(err) {
		t.Fatalf("regular task should be removed: %v", err)
	}
	if _, err := os.Stat(acceptanceTask); err != nil {
		t.Fatalf("active acceptance asset was removed: %v", err)
	}
}

type failingPutStore struct {
	securestore.Store
}

func (f failingPutStore) Put(string, []byte) error { return errors.New("injected put failure") }

type recordingPublishSidecar struct {
	mu             sync.Mutex
	calls          []string
	start          func(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error)
	lastStart      sidecar.PublishStartParams
	checkpointAcks int
}

func (s *recordingPublishSidecar) record(call string) {
	s.mu.Lock()
	s.calls = append(s.calls, call)
	s.mu.Unlock()
}

func (s *recordingPublishSidecar) SetBrowserPath(string) error { return nil }
func (s *recordingPublishSidecar) PublishStart(ctx context.Context, params sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
	s.mu.Lock()
	s.calls = append(s.calls, "start")
	s.lastStart = params
	s.mu.Unlock()
	if s.start != nil {
		return s.start(ctx, params)
	}
	return &sidecar.PublishStatus{SessionID: params.SessionID}, nil
}
func (s *recordingPublishSidecar) PublishStatus(context.Context, string, uint64) (*sidecar.PublishStatus, error) {
	s.record("status")
	return nil, errors.New("not implemented")
}
func (s *recordingPublishSidecar) PublishPause(context.Context, string, string) error { return nil }
func (s *recordingPublishSidecar) PublishResume(context.Context, string) error        { return nil }
func (s *recordingPublishSidecar) ToutiaoPreflightAck(context.Context, string) error  { return nil }
func (s *recordingPublishSidecar) PublishCheckpointAck(context.Context, string) error {
	s.mu.Lock()
	s.checkpointAcks++
	s.mu.Unlock()
	return nil
}
func (s *recordingPublishSidecar) PublishCancel(context.Context, string) error {
	s.record("cancel")
	return nil
}
func (s *recordingPublishSidecar) PublishClose(context.Context, string) error {
	s.record("close")
	return nil
}

func (s *recordingPublishSidecar) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func TestInitialJournalPutFailureStopsBeforeLeaseOrSidecar(t *testing.T) {
	base := securestore.NewEphemeralForTesting()
	sidecarClient := &recordingPublishSidecar{}
	coordinator := &PublishCoordinator{
		store: failingPutStore{Store: base}, sidecar: sidecarClient,
		view: PublishAgentView{ControlMode: "agent"},
	}
	coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
	})
	if calls := sidecarClient.snapshot(); len(calls) != 0 {
		t.Fatalf("sidecar was contacted after journal failure: %v", calls)
	}
	view := coordinator.View()
	if view.Status != "storage_error" || view.Active {
		t.Fatalf("journal failure was not fail-closed: %+v", view)
	}
}

func TestApplyStatusJournalPutFailurePreventsCloudTransition(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	coordinator, base := recoveryCoordinator(t, server.URL)
	coordinator.store = failingPutStore{Store: base}
	coordinator.sidecar = &recordingPublishSidecar{}
	task := &api.PublishTask{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, AgentName: "PublishCoordinator", EventType: "human_activity", OccurredAt: time.Now(),
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	_, _, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if !errors.Is(err, errJournalWrite) {
		t.Fatalf("expected journal write error, got %v", err)
	}
	if requests != 0 {
		t.Fatalf("cloud transition occurred without durable journal: %d requests", requests)
	}
}

func TestStartWaitsForPreviousLoopToExit(t *testing.T) {
	coordinator := &PublishCoordinator{view: PublishAgentView{Status: "running", Active: true}}
	oldCtx, oldCancel := context.WithCancel(context.Background())
	oldDone := make(chan struct{})
	releaseOld := make(chan struct{})
	coordinator.cancel = oldCancel
	coordinator.done = oldDone
	go func() {
		<-oldCtx.Done()
		<-releaseOld
		close(oldDone)
	}()
	newParent, cancelNew := context.WithCancel(context.Background())
	cancelNew()
	started := make(chan struct{})
	go func() {
		coordinator.Start(newParent)
		close(started)
	}()
	select {
	case <-started:
		t.Fatal("Start returned while the previous loop was still stopping")
	case <-time.After(30 * time.Millisecond):
	}
	close(releaseOld)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("Start did not proceed after the previous loop exited")
	}
	coordinator.Stop()
}

func TestCleanupFailureIsRedactedAndRetried(t *testing.T) {
	root := t.TempDir()
	taskDir := filepath.Join(root, "task-42-secret-account")
	if err := os.Mkdir(taskDir, 0o700); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	coordinator := &PublishCoordinator{
		assetRoot: func() (string, error) { return root, nil },
		removeAll: func(path string) error {
			attempts++
			if attempts == 1 {
				return errors.New("cannot remove " + path)
			}
			return os.RemoveAll(path)
		},
	}
	firstErr := coordinator.cleanupPublishAssets()
	if firstErr == nil || strings.Contains(firstErr.Error(), "secret-account") {
		t.Fatalf("cleanup error was not safely observable: %v", firstErr)
	}
	if err := coordinator.cleanupPublishAssets(); err != nil {
		t.Fatalf("cleanup retry failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("cleanup was not retried: %d", attempts)
	}
}

func TestPublishStartFailureCancelsAndClosesUncertainSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{start: func(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
		return nil, context.DeadlineExceeded
	}}
	coordinator.sidecar = sidecarClient
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
	})
	calls := strings.Join(sidecarClient.snapshot(), ",")
	if !strings.Contains(calls, "start,cancel,close") {
		t.Fatalf("uncertain publishStart session was not cancelled and closed: %s", calls)
	}
}

func TestRegularTaskRequestsManualFinalWithoutAutomaticCheckpoint(t *testing.T) {
	checkpoints := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			checkpoints++
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{start: func(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
		return nil, context.DeadlineExceeded
	}}
	coordinator.sidecar = sidecarClient
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	task := &api.PublishTask{RecordID: 5963, AttemptID: "attempt-a", LeaseID: "lease-a",
		CheckpointChallenge: "challenge-a", PlatformCode: "sohu",
		Article: api.PublishTaskArticle{ID: 3054, Title: "目标文章", Content: "body"},
		Account: api.PublishTaskAccount{ID: 18, PlatformCode: "sohu", AccountName: "平台账号", PlatformSubjectHash: "server-bound-subject-hash"},
	}
	coordinator.execute(context.Background(), task)
	if sidecarClient.lastStart.HumanControlMode != "manual_final" || sidecarClient.lastStart.DryRun {
		t.Fatalf("regular task must request manual final mode: %+v", sidecarClient.lastStart)
	}
	if sidecarClient.lastStart.Account.PlatformSubjectHash != "server-bound-subject-hash" {
		t.Fatal("server-bound subject hash did not reach the formal sidecar session")
	}
	if checkpoints != 0 {
		t.Fatalf("final checkpoint requested before human intent: %d", checkpoints)
	}
	view := coordinator.View()
	if view.RecordID != 5963 || view.ArticleID != 3054 || view.AccountID != 18 ||
		view.ArticleTitle != "目标文章" || view.AccountName != "平台账号" {
		t.Fatalf("task identity missing from desktop view: %+v", view)
	}
}

func TestFinalSubmitModeRequiresExplicitSupportedAutomaticGrant(t *testing.T) {
	cases := []struct {
		mode, revision, expectedTask, expectedSidecar string
		wantError                                     bool
	}{
		{"", "0.2.27", "manual_final", "manual_final", false},
		{"manual_final", "0.2.27", "manual_final", "manual_final", false},
		{"auto_final", "0.2.26", "", "", true},
		{"auto_final", "0.2.27", "auto_final", "parallel", false},
		{"auto_final", "0.3.0", "auto_final", "parallel", false},
		{"parallel", "0.2.27", "", "", true},
	}
	for _, tc := range cases {
		taskMode, sidecarMode, err := resolveFinalSubmitMode(tc.mode, tc.revision)
		if (err != nil) != tc.wantError || taskMode != tc.expectedTask || sidecarMode != tc.expectedSidecar {
			t.Errorf("mode=%q revision=%q: task=%q sidecar=%q err=%v", tc.mode, tc.revision, taskMode, sidecarMode, err)
		}
	}
}

func TestSubmissionReceiptAllowsOnlyKnownEvidenceCodes(t *testing.T) {
	for _, receipt := range []string{"publish_api_accepted", "scoped_success_ui", "post_submit_content_list", "post_submit_navigation"} {
		if got := acceptedSubmissionReceipt(receipt); got != receipt {
			t.Fatalf("known receipt %q dropped: %q", receipt, got)
		}
	}
	for _, receipt := range []string{"", "draft_saved", "https://secret.example/cookie", " publish_api_accepted"} {
		if got := acceptedSubmissionReceipt(receipt); got != "" {
			t.Fatalf("untrusted receipt %q accepted: %q", receipt, got)
		}
	}
}

func TestAutomaticTaskUsesParallelSidecarOnlyAfterServerGrant(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{start: func(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
		return nil, context.DeadlineExceeded
	}}
	coordinator.sidecar = sidecarClient
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	task := &api.PublishTask{RecordID: 5964, AttemptID: "attempt-auto", LeaseID: "lease-auto",
		CheckpointChallenge: "challenge-auto", PlatformCode: "sohu", FinalSubmitMode: "auto_final",
		Article: api.PublishTaskArticle{ID: 3055, Title: "目标文章", Content: "body"},
		Account: api.PublishTaskAccount{ID: 18, PlatformCode: "sohu", AccountName: "平台账号"},
	}
	coordinator.execute(context.Background(), task)
	if sidecarClient.lastStart.HumanControlMode != "parallel" {
		t.Fatalf("auto_final grant did not reach sidecar: %+v", sidecarClient.lastStart)
	}
	if view := coordinator.View(); view.FinalSubmitMode != "auto_final" {
		t.Fatalf("task mode missing from view: %+v", view)
	}
}

func TestUnknownFinalSubmitModeStopsBeforeSidecar(t *testing.T) {
	releases := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/release") {
			releases++
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	outcome := coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 5965, AttemptID: "attempt-unknown", LeaseID: "lease-unknown", FinalSubmitMode: "unexpected",
	})
	if outcome != publishOutcomeBlocked || releases != 1 || len(sidecarClient.snapshot()) != 0 {
		t.Fatalf("unknown mode must release before sidecar: outcome=%v releases=%d calls=%v", outcome, releases, sidecarClient.snapshot())
	}
	if view := coordinator.View(); view.Status != "unsupported_submit_mode" || view.BatchActive {
		t.Fatalf("unknown mode did not stop the batch: %+v", view)
	}
}

func TestManualFinalWaitingStatusDoesNotRequestCheckpoint(t *testing.T) {
	checkpoints := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			checkpoints++
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.sidecar = &recordingPublishSidecar{}
	task := &api.PublishTask{RecordID: 5963, AttemptID: "attempt-a", LeaseID: "lease-a",
		Article: api.PublishTaskArticle{ID: 3054}, Account: api.PublishTaskAccount{ID: 18}}
	status := &sidecar.PublishStatus{Status: "paused", ControlMode: "manual_final_waiting",
		CurrentStep: "等待人工点击平台最终发布按钮",
		Events: []sidecar.PublishEvent{{Sequence: 1, AgentName: "PublisherAgent", EventType: "manual_submit_waiting",
			ControlMode: "manual_final_waiting", CurrentStep: "等待人工点击平台最终发布按钮", OccurredAt: time.Now()}},
	}
	journal := publishJournal{RecordID: task.RecordID, AttemptID: task.AttemptID, LeaseID: task.LeaseID}
	done, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || done || checkpointed || checkpoints != 0 {
		t.Fatalf("waiting status must not initiate final submit: done=%v checkpointed=%v requests=%d err=%v", done, checkpointed, checkpoints, err)
	}
	if view := coordinator.View(); view.ControlMode != "manual_final_waiting" {
		t.Fatalf("waiting mode not shown to desktop: %+v", view)
	}
}

func TestSidecarStatusFailureBecomesFailedInsteadOfPendingRetry(t *testing.T) {
	failed := 0
	released := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(request.URL.Path, "/fail"):
			failed++
		case strings.HasSuffix(request.URL.Path, "/release"):
			released++
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.sidecar = &recordingPublishSidecar{}
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	outcome := coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
		PlatformCode: "csdn", Article: api.PublishTaskArticle{ID: 9, Title: "test", Content: "body"},
	})
	if outcome != publishOutcomeFailed || failed != 1 || released != 0 {
		t.Fatalf("sidecar outage was not a deterministic pre-submit failure: outcome=%v failed=%d released=%d", outcome, failed, released)
	}
	view := coordinator.View()
	if view.Status != "failed" || view.Active {
		t.Fatalf("unexpected view after sidecar outage: %+v", view)
	}
}

func TestLeaseRenewsDuringPublishStartAndTypedRejectionAborts(t *testing.T) {
	var mu sync.Mutex
	renews := 0
	failOrRelease := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(request.URL.Path, "/lease/renew") {
			mu.Lock()
			renews++
			current := renews
			mu.Unlock()
			if current >= 2 {
				writer.WriteHeader(http.StatusConflict)
				_, _ = writer.Write([]byte(`{"code":"publish_lease_conflict","error":"lost"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"cancel_requested":false}`))
			return
		}
		if strings.HasSuffix(request.URL.Path, "/fail") || strings.HasSuffix(request.URL.Path, "/release") {
			mu.Lock()
			failOrRelease++
			mu.Unlock()
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{start: func(ctx context.Context, _ sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	coordinator.sidecar = sidecarClient
	coordinator.leasePeriod = 5 * time.Millisecond
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
	})
	mu.Lock()
	gotRenews, gotTransitions := renews, failOrRelease
	mu.Unlock()
	if gotRenews < 2 {
		t.Fatalf("lease was not renewed continuously during publishStart: %d", gotRenews)
	}
	if gotTransitions != 0 {
		t.Fatalf("authoritatively rejected lease attempted another cloud transition: %d", gotTransitions)
	}
	calls := strings.Join(sidecarClient.snapshot(), ",")
	if !strings.Contains(calls, "start") || !strings.Contains(calls, "cancel") || !strings.Contains(calls, "close") {
		t.Fatalf("lease rejection did not abort sidecar session: %s", calls)
	}
}

func TestLeaseRenewsWhileAssetDownloadIsInFlight(t *testing.T) {
	content := []byte("verified-asset")
	digest := ""
	{
		hash := sha256.Sum256(content)
		digest = hex.EncodeToString(hash[:])
	}
	var mu sync.Mutex
	renews := 0
	ready := make(chan struct{})
	var readyOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(request.URL.Path, "/lease/renew"):
			mu.Lock()
			renews++
			current := renews
			mu.Unlock()
			if current >= 3 {
				readyOnce.Do(func() { close(ready) })
			}
			_, _ = writer.Write([]byte(`{"cancel_requested":false}`))
		case strings.Contains(request.URL.Path, "/assets/"):
			select {
			case <-ready:
			case <-time.After(time.Second):
				t.Error("lease was not renewed while asset response was pending")
			}
			writer.Header().Set("Content-Type", "image/png")
			writer.Header().Set("X-Geo-Asset-SHA256", digest)
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(content)
		default:
			_, _ = writer.Write([]byte(`{"ok":true}`))
		}
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{start: func(context.Context, sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
		return nil, context.DeadlineExceeded
	}}
	coordinator.sidecar = sidecarClient
	coordinator.leasePeriod = 5 * time.Millisecond
	coordinator.assetRoot = func() (string, error) { return t.TempDir(), nil }
	coordinator.execute(context.Background(), &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-a",
		Assets: []api.PublishTaskAsset{{ID: "cover", Kind: "cover", SourceRef: "https://example.invalid/cover.png"}},
	})
	mu.Lock()
	gotRenews := renews
	mu.Unlock()
	if gotRenews < 3 {
		t.Fatalf("asset download outlived lease renewal: %d renewals", gotRenews)
	}
}

func TestCheckpointChallengeIsForwardedUnchanged(t *testing.T) {
	var forwarded string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var event api.PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Error(err)
		}
		forwarded, _ = payload["taskChallenge"].(string)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true,"armed":true,"already_started":false}`))
	}))
	defer server.Close()
	coordinator, _ := recoveryCoordinator(t, server.URL)
	coordinator.sidecar = &recordingPublishSidecar{}
	task := &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a", CheckpointChallenge: "challenge-exact",
		Article: api.PublishTaskArticle{ID: 9},
	}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
			"articleId": 9, "contentFingerprint": strings.Repeat("a", 64), "submittedTitle": "最终标题", "taskChallenge": "challenge-exact", "submitInitiator": "human",
		},
	}}}
	journal := publishJournal{RecordID: 42, AttemptID: "attempt-a", LeaseID: "lease-a"}
	terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, false)
	if err != nil || terminal || !checkpointed {
		t.Fatalf("valid checkpoint was not accepted: terminal=%v checkpointed=%v err=%v", terminal, checkpointed, err)
	}
	if forwarded != "challenge-exact" {
		t.Fatalf("checkpoint challenge changed in forwarding: %q", forwarded)
	}
}

func TestAutoFinalCheckpointForwardsAgentInitiatorOnlyOnce(t *testing.T) {
	var checkpointMu sync.Mutex
	checkpointRequests := 0
	forwardedInitiator := ""
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			t.Errorf("unexpected request: %s", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		var event api.PublishTaskEvent
		if err := json.NewDecoder(request.Body).Decode(&event); err != nil {
			t.Errorf("decode checkpoint event: %v", err)
		}
		var payload struct {
			SubmitInitiator string `json:"submitInitiator"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Errorf("decode checkpoint payload: %v", err)
		}
		checkpointMu.Lock()
		checkpointRequests++
		forwardedInitiator = payload.SubmitInitiator
		checkpointMu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true,"armed":true,"already_started":false}`))
	}))
	defer server.Close()

	coordinator, _ := recoveryCoordinator(t, server.URL)
	sidecarClient := &recordingPublishSidecar{}
	coordinator.sidecar = sidecarClient
	task := &api.PublishTask{
		RecordID: 42, AttemptID: "attempt-auto", LeaseID: "lease-auto",
		FinalSubmitMode: "auto_final", CheckpointChallenge: "challenge-auto",
		Article: api.PublishTaskArticle{ID: 9},
	}
	status := &sidecar.PublishStatus{Events: []sidecar.PublishEvent{{
		Sequence: 1, EventType: "checkpoint_request", Payload: map[string]any{
			"articleId": 9, "contentFingerprint": strings.Repeat("a", 64),
			"submittedTitle": "最终标题", "taskChallenge": "challenge-auto", "submitInitiator": "agent",
		},
	}}}
	journal := publishJournal{RecordID: task.RecordID, AttemptID: task.AttemptID, LeaseID: task.LeaseID}
	for attempt := 0; attempt < 2; attempt++ {
		terminal, checkpointed, err := coordinator.applyStatus(context.Background(), task, status, &journal, journal.Checkpointed)
		if err != nil || terminal || !checkpointed {
			t.Fatalf("attempt %d: terminal=%v checkpointed=%v err=%v", attempt, terminal, checkpointed, err)
		}
	}
	checkpointMu.Lock()
	gotRequests, gotInitiator := checkpointRequests, forwardedInitiator
	checkpointMu.Unlock()
	if gotInitiator != "agent" || gotRequests != 1 || sidecarClient.checkpointAcks != 1 {
		t.Fatalf("auto-final checkpoint forwarded=%q requests=%d acknowledgements=%d", gotInitiator, gotRequests, sidecarClient.checkpointAcks)
	}
}

type loopPublishOutcome string

const (
	loopPublishSuccess loopPublishOutcome = "success"
	loopPublishFailed  loopPublishOutcome = "failed"
	loopPublishUnknown loopPublishOutcome = "unknown"
	loopPublishPending loopPublishOutcome = "pending"
	loopPublishUnsafe  loopPublishOutcome = "unsafe-success"
)

type loopPublishSession struct {
	params  sidecar.PublishStartParams
	outcome loopPublishOutcome
	acked   bool
	closed  bool
}

// loopPublishSidecar is deliberately deterministic. It lets coordinator-loop
// tests exercise the real checkpoint/event/terminal paths without Chrome or a
// platform submission.
type loopPublishSidecar struct {
	mu          sync.Mutex
	outcomes    map[int64]loopPublishOutcome
	sessions    map[string]*loopPublishSession
	statusAfter map[int64][]uint64
	active      int
	maxActive   int
	starts      []int64
	statusGate  map[int64]<-chan struct{}
}

func newLoopPublishSidecar(outcomes map[int64]loopPublishOutcome) *loopPublishSidecar {
	return &loopPublishSidecar{outcomes: outcomes, sessions: make(map[string]*loopPublishSession),
		statusAfter: make(map[int64][]uint64)}
}

func (s *loopPublishSidecar) SetBrowserPath(string) error { return nil }

func (s *loopPublishSidecar) PublishStart(_ context.Context, params sidecar.PublishStartParams) (*sidecar.PublishStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.sessions[params.SessionID]; exists {
		return nil, errors.New("duplicate sidecar session")
	}
	outcome := s.outcomes[params.Article.ID]
	if outcome == "" {
		outcome = loopPublishSuccess
	}
	s.sessions[params.SessionID] = &loopPublishSession{params: params, outcome: outcome}
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.starts = append(s.starts, params.Article.ID)
	return &sidecar.PublishStatus{SessionID: params.SessionID, Status: "running", ControlMode: "agent"}, nil
}

func (s *loopPublishSidecar) PublishStatus(_ context.Context, sessionID string, afterSequence uint64) (*sidecar.PublishStatus, error) {
	s.mu.Lock()
	session := s.sessions[sessionID]
	if session == nil || session.closed {
		s.mu.Unlock()
		return nil, errors.New("missing sidecar session")
	}
	s.statusAfter[session.params.Article.ID] = append(s.statusAfter[session.params.Article.ID], afterSequence)
	gate := s.statusGate[session.params.Article.ID]
	s.mu.Unlock()
	if gate != nil {
		<-gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session = s.sessions[sessionID]
	if session == nil || session.closed {
		return nil, errors.New("missing sidecar session")
	}
	now := time.Now()
	switch session.outcome {
	case loopPublishFailed:
		return &sidecar.PublishStatus{SessionID: sessionID, Status: "failed", ControlMode: "paused",
			CurrentAgent: "ResultVerifierAgent", CurrentStep: "确定性提交前失败", Progress: 40,
			Events: []sidecar.PublishEvent{{Sequence: 1, AgentName: "ResultVerifierAgent", EventType: "publish_failed",
				ControlMode: "paused", CurrentStep: "确定性提交前失败", Progress: 40, OccurredAt: now}},
			Result: &sidecar.PublishResult{ErrorCode: "test_pre_submit_failed", ErrorDetail: "测试失败"}}, nil
	case loopPublishPending:
		return &sidecar.PublishStatus{SessionID: sessionID, Status: "running", ControlMode: "agent",
			CurrentAgent: "PreflightAgent", CurrentStep: "等待状态同步", Progress: 20,
			Events: []sidecar.PublishEvent{{Sequence: 1, AgentName: "PreflightAgent", EventType: "agent_step",
				ControlMode: "agent", CurrentStep: "等待状态同步", Progress: 20, OccurredAt: now}}}, nil
	default:
		if !session.acked {
			return &sidecar.PublishStatus{SessionID: sessionID, Status: "running", ControlMode: "final_submitting",
				CurrentAgent: "PlatformPublisherAgent", CurrentStep: "请求最终提交检查点", Progress: 90,
				CheckpointRequested: true,
				Events: []sidecar.PublishEvent{{Sequence: 1, AgentName: "PlatformPublisherAgent", EventType: "checkpoint_request",
					ControlMode: "final_submitting", CurrentStep: "请求最终提交检查点", Progress: 90, OccurredAt: now,
					Payload: map[string]any{"articleId": session.params.Article.ID,
						"contentFingerprint": strings.Repeat("a", 64), "submittedTitle": "最终标题", "taskChallenge": session.params.TaskChallenge,
						"submitInitiator": "agent"}}}}, nil
		}
		if session.outcome == loopPublishUnknown {
			return &sidecar.PublishStatus{SessionID: sessionID, Status: "failed", ControlMode: "paused",
				CurrentAgent: "ResultVerifierAgent", CurrentStep: "最终结果无法确认", Progress: 95,
				Events: []sidecar.PublishEvent{{Sequence: 2, AgentName: "ResultVerifierAgent", EventType: "publish_failed",
					ControlMode: "paused", CurrentStep: "最终结果无法确认", Progress: 95, OccurredAt: now}},
				Result: &sidecar.PublishResult{ErrorCode: "submit_result_unknown", ErrorDetail: "结果未知"}}, nil
		}
		if session.outcome == loopPublishUnsafe {
			return &sidecar.PublishStatus{SessionID: sessionID, Status: "success", ControlMode: "agent",
				CurrentAgent: "ResultVerifierAgent", CurrentStep: "发布成功", Progress: 100,
				Events: []sidecar.PublishEvent{{Sequence: 2, AgentName: "ResultVerifierAgent", EventType: "publish_complete",
					ControlMode: "agent", CurrentStep: "发布成功", Progress: 100, OccurredAt: now}},
				Result: &sidecar.PublishResult{PlatformPostID: "234567", PublishedAt: now.UTC().Format(time.RFC3339)}}, nil
		}
		postID := fmt.Sprintf("%d", 100000+session.params.Article.ID)
		return &sidecar.PublishStatus{SessionID: sessionID, Status: "success", ControlMode: "agent",
			CurrentAgent: "ResultVerifierAgent", CurrentStep: "发布成功", Progress: 100,
			Events: []sidecar.PublishEvent{{Sequence: 2, AgentName: "ResultVerifierAgent", EventType: "publish_complete",
				ControlMode: "agent", CurrentStep: "发布成功", Progress: 100, OccurredAt: now}},
			Result: &sidecar.PublishResult{PlatformPostID: postID,
				URL: "https://blog.csdn.net/example/article/details/" + postID, PublishedAt: now.UTC().Format(time.RFC3339)}}, nil
	}
}

func (s *loopPublishSidecar) PublishPause(context.Context, string, string) error { return nil }
func (s *loopPublishSidecar) PublishResume(context.Context, string) error        { return nil }
func (s *loopPublishSidecar) ToutiaoPreflightAck(context.Context, string) error  { return nil }
func (s *loopPublishSidecar) PublishCheckpointAck(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.sessions[sessionID]; session != nil {
		session.acked = true
		return nil
	}
	return errors.New("missing sidecar session")
}
func (s *loopPublishSidecar) PublishCancel(context.Context, string) error { return nil }
func (s *loopPublishSidecar) PublishClose(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.sessions[sessionID]; session != nil && !session.closed {
		session.closed = true
		s.active--
	}
	return nil
}

func (s *loopPublishSidecar) snapshot() (starts []int64, active, maxActive int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.starts...), s.active, s.maxActive
}

func (s *loopPublishSidecar) afterSnapshot(articleID int64) []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.statusAfter[articleID]...)
}

func (s *loopPublishSidecar) checkpointState(sessionID string) (acked, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[sessionID]
	if session == nil {
		return false, false
	}
	return session.acked, session.closed
}

type coordinatorLoopServer struct {
	mu                sync.Mutex
	tasks             []*api.PublishTask
	events            []coordinatorLoopEvent
	claimCalls        int
	claimBatchAuto    []bool
	heartbeatStatus   string
	failEventUploads  bool
	failClaims        bool
	failedBeforeStart uint64
	pendingDesktop    int64
	blockedReason     string
	cleanupAtClaim    []int
	cleanupCount      func() int
	checkpointReplay  bool
}

type coordinatorLoopEvent struct {
	path  string
	event api.PublishTaskEvent
}

func (s *coordinatorLoopServer) appendTask(task *api.PublishTask) {
	s.mu.Lock()
	s.tasks = append(s.tasks, task)
	s.mu.Unlock()
}

func (s *coordinatorLoopServer) snapshot() (claims int, cleanupAtClaim []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimCalls, append([]int(nil), s.cleanupAtClaim...)
}

func (s *coordinatorLoopServer) batchAutoSnapshot() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.claimBatchAuto...)
}

func (s *coordinatorLoopServer) eventSnapshot() []coordinatorLoopEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]coordinatorLoopEvent(nil), s.events...)
}

func (s *coordinatorLoopServer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Content-Type", "application/json")
	switch {
	case request.URL.Path == "/api/v1/desktop/executor/heartbeat":
		s.mu.Lock()
		status := s.heartbeatStatus
		s.mu.Unlock()
		if status == "" {
			status = "idle"
		}
		_ = json.NewEncoder(writer).Encode(api.PublishControl{ControlMode: "agent", Status: status})
	case request.URL.Path == "/api/v1/desktop/publish-tasks/claim":
		var claimRequest struct {
			BatchAutoFinal bool `json:"batch_auto_final"`
		}
		_ = json.NewDecoder(request.Body).Decode(&claimRequest)
		s.mu.Lock()
		s.claimCalls++
		s.claimBatchAuto = append(s.claimBatchAuto, claimRequest.BatchAutoFinal)
		failClaim := s.failClaims
		failedBeforeStart := s.failedBeforeStart
		pendingDesktop := s.pendingDesktop
		blockedReason := s.blockedReason
		s.failedBeforeStart = 0
		if s.cleanupCount != nil {
			s.cleanupAtClaim = append(s.cleanupAtClaim, s.cleanupCount())
		}
		var task *api.PublishTask
		if len(s.tasks) > 0 {
			task = s.tasks[0]
			s.tasks = s.tasks[1:]
		}
		s.mu.Unlock()
		if failClaim {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = writer.Write([]byte(`{"code":"temporarily_unavailable","error":"claim response uncertain"}`))
			return
		}
		_ = json.NewEncoder(writer).Encode(api.PublishClaimResult{
			Task: task, FailedBeforeStart: failedBeforeStart,
			PendingDesktop: pendingDesktop, BlockedReason: blockedReason,
		})
	case strings.HasSuffix(request.URL.Path, "/lease/renew"):
		_ = json.NewEncoder(writer).Encode(api.PublishControl{ControlMode: "agent", Status: "running"})
	case strings.HasSuffix(request.URL.Path, "/events"):
		var event api.PublishTaskEvent
		_ = json.NewDecoder(request.Body).Decode(&event)
		s.mu.Lock()
		s.events = append(s.events, coordinatorLoopEvent{path: request.URL.Path, event: event})
		fail := s.failEventUploads
		s.mu.Unlock()
		if fail {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = writer.Write([]byte(`{"code":"temporarily_unavailable","error":"retry"}`))
			return
		}
		_, _ = writer.Write([]byte(`{"ok":true}`))
	case strings.HasSuffix(request.URL.Path, "/fail"),
		strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint"):
		var event api.PublishTaskEvent
		_ = json.NewDecoder(request.Body).Decode(&event)
		s.mu.Lock()
		s.events = append(s.events, coordinatorLoopEvent{path: request.URL.Path, event: event})
		checkpointReplay := s.checkpointReplay
		s.mu.Unlock()
		if strings.HasSuffix(request.URL.Path, "/final-submit-checkpoint") {
			if checkpointReplay {
				_, _ = writer.Write([]byte(`{"ok":true,"armed":false,"already_started":true}`))
			} else {
				_, _ = writer.Write([]byte(`{"ok":true,"armed":true,"already_started":false}`))
			}
		} else {
			_, _ = writer.Write([]byte(`{"ok":true}`))
		}
	case strings.HasSuffix(request.URL.Path, "/release"):
		var event api.PublishTaskEvent
		_ = json.NewDecoder(request.Body).Decode(&event)
		s.mu.Lock()
		s.events = append(s.events, coordinatorLoopEvent{path: request.URL.Path, event: event})
		s.mu.Unlock()
		_, _ = writer.Write([]byte(`{"ok":true}`))
	case strings.HasSuffix(request.URL.Path, "/complete"):
		var completion api.PublishCompleteRequest
		_ = json.NewDecoder(request.Body).Decode(&completion)
		s.mu.Lock()
		s.events = append(s.events, coordinatorLoopEvent{path: request.URL.Path, event: api.PublishTaskEvent{
			AttemptID: completion.AttemptID, LeaseID: completion.LeaseID, EventSequence: completion.EventSequence,
			AgentName: "ResultVerifierAgent", EventType: "publish_complete",
		}})
		s.mu.Unlock()
		_, _ = writer.Write([]byte(`{"ok":true}`))
	default:
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}
}

func loopTask(id int64) *api.PublishTask {
	return &api.PublishTask{RecordID: id, AttemptID: fmt.Sprintf("attempt-%d", id), LeaseID: fmt.Sprintf("lease-%d", id),
		CheckpointChallenge: fmt.Sprintf("challenge-%d", id), PlatformCode: "csdn", FinalSubmitMode: "auto_final",
		Article: api.PublishTaskArticle{ID: id, Title: fmt.Sprintf("article-%d", id), Content: "safe test body"},
		Account: api.PublishTaskAccount{ID: id, TenantID: 42, PlatformCode: "csdn", AccountName: "test"}}
}

func newCoordinatorLoopHarness(t *testing.T, serverURL string, publisher publishSidecar, root string) *PublishCoordinator {
	t.Helper()
	coordinator, _ := recoveryCoordinator(t, serverURL)
	coordinator.sidecar = publisher
	coordinator.batchWake = make(chan struct{}, 1)
	coordinator.assetRoot = func() (string, error) { return root, nil }
	coordinator.removeAll = os.RemoveAll
	coordinator.leasePeriod = 20 * time.Millisecond
	coordinator.pollPeriod = 10 * time.Millisecond
	coordinator.idlePeriod = 15 * time.Millisecond
	coordinator.app.detectBrowser = func() browser.Status {
		return browser.Status{Available: true, BrowserName: browser.ChromeName, ExecutablePath: "/test/chrome"}
	}
	coordinator.app.runs = make(map[api.ID]*loginRun)
	return coordinator
}

func waitForCoordinator(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func TestCoordinatorLoopRequiresStartDrainsSeriallyAndClosesAtFirstEmpty(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	root := t.TempDir()
	var cleanupMu sync.Mutex
	cleanups := 0
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{loopTask(1)}, failedBeforeStart: 2}
	loopServer.cleanupCount = func() int {
		cleanupMu.Lock()
		defer cleanupMu.Unlock()
		return cleanups
	}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{
		1: loopPublishSuccess, 2: loopPublishFailed, 3: loopPublishUnknown, 4: loopPublishSuccess,
	})
	firstTaskGate := make(chan struct{})
	publisher.statusGate = map[int64]<-chan struct{}{1: firstTaskGate}
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, root)
	coordinator.removeAll = func(path string) error {
		if strings.HasPrefix(filepath.Base(path), "task-") {
			cleanupMu.Lock()
			cleanups++
			cleanupMu.Unlock()
		}
		return os.RemoveAll(path)
	}
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()

	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	time.Sleep(60 * time.Millisecond)
	if claims, _ := loopServer.snapshot(); claims != 0 {
		t.Fatalf("coordinator claimed %d tasks without an explicit start", claims)
	}
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		starts, _, _ := publisher.snapshot()
		return reflect.DeepEqual(starts, []int64{1})
	}, "first task did not enter the active batch")
	// These tasks become available while task 1 is still inside the sidecar.
	// The same explicit drain grant must include them before the first empty
	// response closes the batch.
	loopServer.appendTask(loopTask(2))
	loopServer.appendTask(loopTask(3))
	close(firstTaskGate)
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.BatchProcessed == 5
	}, "first batch did not drain all three terminal outcomes")
	view := coordinator.View()
	if view.BatchSucceeded != 1 || view.BatchFailed != 3 || view.BatchUnknown != 1 || !view.CanStart {
		t.Fatalf("unexpected first batch counters: %+v", view)
	}
	starts, active, maxActive := publisher.snapshot()
	if !reflect.DeepEqual(starts, []int64{1, 2, 3}) || active != 0 || maxActive != 1 {
		t.Fatalf("sidecar executions were not serial: starts=%v active=%d max=%d", starts, active, maxActive)
	}
	for _, requested := range loopServer.batchAutoSnapshot() {
		if !requested {
			t.Fatal("clicked batch claimed a task without batch auto final authorization")
		}
	}
	claims, cleanupAtClaim := loopServer.snapshot()
	if claims != 4 || len(cleanupAtClaim) != 4 || cleanupAtClaim[1] < 1 || cleanupAtClaim[2] < 2 || cleanupAtClaim[3] < 3 {
		t.Fatalf("next claim happened before prior cleanup: claims=%d cleanup=%v", claims, cleanupAtClaim)
	}

	loopServer.appendTask(loopTask(4))
	time.Sleep(60 * time.Millisecond)
	if got, _ := loopServer.snapshot(); got != claims {
		t.Fatalf("new task after first empty was claimed without another start: before=%d after=%d", claims, got)
	}
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.BatchProcessed == 1 && view.BatchSucceeded == 1
	}, "second explicit batch did not process the newly queued task")
	starts, active, maxActive = publisher.snapshot()
	if !reflect.DeepEqual(starts, []int64{1, 2, 3, 4}) || active != 0 || maxActive != 1 {
		t.Fatalf("second batch violated serial execution: starts=%v active=%d max=%d", starts, active, maxActive)
	}
}

func TestClickedBatchStopsBeforeBrowserWhenServerReturnsManualMode(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	task := loopTask(93)
	task.FinalSubmitMode = "manual_final"
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{task}}
	server := httptest.NewServer(loopServer)
	defer server.Close()
	publisher := newLoopPublishSidecar(nil)
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()
	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		for _, event := range loopServer.eventSnapshot() {
			if event.event.EventType == "publish_released" {
				return true
			}
		}
		return false
	}, "manual lease was not safely returned")
	if starts, _, _ := publisher.snapshot(); len(starts) != 0 {
		t.Fatalf("opened browser for manual lease in automatic batch: %v", starts)
	}
	if claims, _ := loopServer.snapshot(); claims != 1 {
		t.Fatalf("claimed again after server mode mismatch: %d", claims)
	}
}

func TestCoordinatorKeepsEmptyQueueMessageUntilNextStart(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	loopServer := &coordinatorLoopServer{}
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, newLoopPublishSidecar(nil), t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()

	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.CurrentStep == "当前没有可领取的桌面发布任务"
	}, "empty queue result was not shown")
	time.Sleep(60 * time.Millisecond) // several idle refreshes must not erase the result
	view := coordinator.View()
	if view.CurrentStep != "当前没有可领取的桌面发布任务" || view.BatchProcessed != 0 {
		t.Fatalf("empty queue result did not persist: %+v", view)
	}
}

func TestCoordinatorExplainsBlockedDesktopQueue(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	loopServer := &coordinatorLoopServer{
		pendingDesktop: 1,
		blockedReason:  "平台人工验收仅允许线上发布，桌面任务保持排队",
	}
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, newLoopPublishSidecar(nil), t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()

	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	want := "有 1 条桌面任务排队，但当前无法领取：平台人工验收仅允许线上发布，桌面任务保持排队"
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.CurrentStep == want
	}, "blocked queue reason was not shown")
	time.Sleep(60 * time.Millisecond)
	if got := coordinator.View().CurrentStep; got != want {
		t.Fatalf("blocked queue reason was overwritten: %q", got)
	}
}

func TestCoordinatorCheckpointReplayNeverReauthorizesFinalClick(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	task := loopTask(41)
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{task}, checkpointReplay: true}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{41: loopPublishSuccess})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()

	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.BatchProcessed == 1
	}, "checkpoint replay did not terminate conservatively")

	view := coordinator.View()
	if view.BatchUnknown != 1 || view.BatchSucceeded != 0 || view.BatchFailed != 0 {
		t.Fatalf("checkpoint replay outcome=%+v, want exactly one unknown", view)
	}
	acked, closed := publisher.checkpointState(task.AttemptID)
	if acked || !closed {
		t.Fatalf("checkpoint replay reached final-click acknowledgement: acked=%v closed=%v", acked, closed)
	}
	recorded := loopServer.eventSnapshot()
	var checkpoints, releases, completions int
	for _, item := range recorded {
		switch {
		case strings.HasSuffix(item.path, "/final-submit-checkpoint"):
			checkpoints++
		case strings.HasSuffix(item.path, "/release"):
			releases++
		case strings.HasSuffix(item.path, "/complete"):
			completions++
		}
	}
	if checkpoints != 1 || releases != 1 || completions != 0 {
		t.Fatalf("replay transitions checkpoints=%d releases=%d completions=%d", checkpoints, releases, completions)
	}
}

func TestCoordinatorRejectsPostCheckpointSuccessWithoutPlatformArticleURL(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	task := loopTask(42)
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{task}}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{42: loopPublishUnsafe})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()

	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.BatchProcessed == 1
	}, "unsafe success evidence did not terminalize")

	view := coordinator.View()
	if view.BatchUnknown != 1 || view.BatchSucceeded != 0 {
		t.Fatalf("unsafe success outcome=%+v, want unknown", view)
	}
	recorded := loopServer.eventSnapshot()
	var failures, completions int
	for _, item := range recorded {
		if strings.HasSuffix(item.path, "/fail") {
			failures++
		}
		if strings.HasSuffix(item.path, "/complete") {
			completions++
		}
	}
	if failures != 1 || completions != 0 {
		t.Fatalf("unsafe evidence transitions failures=%d completions=%d", failures, completions)
	}
}

func TestCoordinatorLoopReportsMainAgentAssetStagesAndContinuesAfterAssetFailure(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	failedTask := loopTask(31)
	failedTask.Assets = []api.PublishTaskAsset{{ID: "cover", Kind: "cover", SourceRef: "https://example.invalid/cover.png"}}
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{failedTask, loopTask(32)}}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{32: loopPublishSuccess})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()
	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		return !view.BatchActive && view.BatchProcessed == 2
	}, "asset failure did not terminalize before the batch continued")
	view := coordinator.View()
	if view.BatchFailed != 1 || view.BatchSucceeded != 1 || view.BatchUnknown != 0 {
		t.Fatalf("unexpected batch outcome after asset failure: %+v", view)
	}
	starts, active, maxActive := publisher.snapshot()
	if !reflect.DeepEqual(starts, []int64{32}) || active != 0 || maxActive != 1 {
		t.Fatalf("failed asset task reached the child or broke serialization: starts=%v active=%d max=%d", starts, active, maxActive)
	}

	recorded := loopServer.eventSnapshot()
	var task31, task32 []api.PublishTaskEvent
	for _, item := range recorded {
		switch {
		case strings.Contains(item.path, "/31/"):
			task31 = append(task31, item.event)
		case strings.Contains(item.path, "/32/"):
			task32 = append(task32, item.event)
		}
	}
	if len(task31) != 3 {
		t.Fatalf("asset failure produced %d events, want 3: %+v", len(task31), task31)
	}
	if task31[0].EventSequence != 1 || task31[0].AgentName != "PreflightAgent" || task31[0].EventType != "agent_step" ||
		task31[1].EventSequence != 2 || task31[1].AgentName != "AssetAgent" || task31[1].EventType != "agent_step" ||
		task31[2].EventSequence != 3 || task31[2].AgentName != "AssetAgent" || task31[2].EventType != "publish_failed" {
		t.Fatalf("main-agent preflight/asset event order is wrong: %+v", task31)
	}
	code, _ := failureFromEvent(task31[2])
	if code != "asset_prepare_failed" {
		t.Fatalf("asset failure code=%q want asset_prepare_failed", code)
	}
	if len(task32) < 5 {
		t.Fatalf("successful task did not preserve coordinator+child event sequence: %+v", task32)
	}
	for index, event := range task32[:5] {
		if event.EventSequence != uint64(index+1) {
			t.Fatalf("task 32 event %d has sequence %d: %+v", index, event.EventSequence, task32)
		}
	}
	if task32[0].AgentName != "PreflightAgent" || task32[1].AgentName != "AssetAgent" || task32[2].AgentName != "AssetAgent" ||
		task32[3].EventType != "checkpoint_request" {
		t.Fatalf("coordinator-to-child transition was not ordered: %+v", task32)
	}
	if after := publisher.afterSnapshot(32); !reflect.DeepEqual(after, []uint64{0, 1}) {
		t.Fatalf("sidecar was polled with cloud rather than child-local sequences: %v", after)
	}
}

func TestCoordinatorLoopDoesNotClaimNextWhileEventStateIsUncertain(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{loopTask(11), loopTask(12)}, failEventUploads: true}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{11: loopPublishPending, 12: loopPublishSuccess})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()
	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		claims, _ := loopServer.snapshot()
		return claims == 1
	}, "first task was not claimed")
	time.Sleep(100 * time.Millisecond)
	claims, _ := loopServer.snapshot()
	starts, active, maxActive := publisher.snapshot()
	if claims != 1 || len(starts) != 0 || active != 0 || maxActive != 0 {
		t.Fatalf("uncertain event state allowed another task: claims=%d starts=%v active=%d max=%d", claims, starts, active, maxActive)
	}
}

func TestCoordinatorLoopDoesNotRetryUncertainClaimWithoutAnotherStart(t *testing.T) {
	if !regularPublishingEnabled {
		t.Skip("acceptance binary intentionally disables regular queue batches")
	}
	loopServer := &coordinatorLoopServer{tasks: []*api.PublishTask{loopTask(16)}, failClaims: true}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{16: loopPublishSuccess})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()
	waitForCoordinator(t, func() bool { return coordinator.View().CanStart }, "coordinator never became startable")
	if err := coordinator.StartBatch(); err != nil {
		t.Fatal(err)
	}
	waitForCoordinator(t, func() bool {
		claims, _ := loopServer.snapshot()
		return claims == 1 && !coordinator.View().BatchActive
	}, "uncertain claim did not revoke the current batch")
	// Wait across several shortened idle/heartbeat cycles. The task must not be
	// claimed again until the operator grants a new batch.
	time.Sleep(100 * time.Millisecond)
	claims, _ := loopServer.snapshot()
	starts, active, maxActive := publisher.snapshot()
	if claims != 1 || len(starts) != 0 || active != 0 || maxActive != 0 {
		t.Fatalf("uncertain claim was retried automatically: claims=%d starts=%v active=%d max=%d", claims, starts, active, maxActive)
	}
}

func TestCorruptJournalQuarantineWaitsForAuthoritativeIdleLease(t *testing.T) {
	loopServer := &coordinatorLoopServer{heartbeatStatus: "running", tasks: []*api.PublishTask{loopTask(21)}}
	publisher := newLoopPublishSidecar(map[int64]loopPublishOutcome{21: loopPublishSuccess})
	server := httptest.NewServer(loopServer)
	defer server.Close()
	coordinator := newCoordinatorLoopHarness(t, server.URL, publisher, t.TempDir())
	if err := coordinator.store.Put(publishJournalName, []byte(`{"record_id":`)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	coordinator.Start(ctx)
	defer func() { cancel(); coordinator.Stop() }()
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		coordinator.mu.RLock()
		quarantined := coordinator.journalQuarantined
		coordinator.mu.RUnlock()
		return quarantined && view.Status == "claim_recovery_wait" && !view.CanStart
	}, "corrupt journal did not remain quarantined behind the active lease")
	time.Sleep(50 * time.Millisecond)
	if claims, _ := loopServer.snapshot(); claims != 0 {
		t.Fatalf("quarantined coordinator claimed %d tasks while lease was active", claims)
	}
	if err := coordinator.StartBatch(); err == nil {
		t.Fatal("corrupt-journal quarantine allowed a manual batch before authoritative recovery")
	}

	loopServer.mu.Lock()
	loopServer.heartbeatStatus = "idle"
	loopServer.mu.Unlock()
	waitForCoordinator(t, func() bool {
		view := coordinator.View()
		coordinator.mu.RLock()
		quarantined := coordinator.journalQuarantined
		coordinator.mu.RUnlock()
		return !quarantined && view.CanStart && !view.BatchActive
	}, "authoritative idle status did not clear corrupt-journal quarantine")
	if claims, _ := loopServer.snapshot(); claims != 0 {
		t.Fatalf("clearing quarantine automatically claimed %d tasks", claims)
	}
}
