package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
)

func TestDesktopDryRunPrepareAndCompleteUseSignedEndpoints(t *testing.T) {
	requests := 0
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Header.Get("X-Geo-Signature") == "" {
			t.Error("dry-run request must carry device signature")
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/api/v1/desktop/dry-runs":
			if request.Method != http.MethodPost {
				t.Errorf("unexpected prepare method %s", request.Method)
			}
			var body DesktopDryRunRequest
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.AccountID != 7 || body.ArticleID != 23 || !body.DeclareAIGenerated {
				t.Errorf("unexpected prepare body %+v", body)
			}
			_, _ = writer.Write([]byte(`{"run_id":"run-1","snapshot_digest":"digest","task":{"record_id":0,"attempt_id":"run-1","article":{"id":23},"account":{"id":7,"platform_subject_hash":"bound-hash"}}}`))
		case "/api/v1/desktop/dry-runs/run-1/complete":
			if request.Method != http.MethodPost {
				t.Errorf("unexpected complete method %s", request.Method)
			}
			var body DesktopDryRunCompleteRequest
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Status != "passed" || body.PlatformPostID != "dry-run" || !body.OpenedEditor || body.CheckpointRequested {
				t.Errorf("unexpected complete body %+v", body)
			}
			_, _ = writer.Write([]byte(`{"status":"passed"}`))
		default:
			t.Errorf("unexpected endpoint %s", request.URL.Path)
		}
	})
	defer closeServer()
	prepared, err := client.PrepareDesktopDryRun(context.Background(), DesktopDryRunRequest{AccountID: 7, ArticleID: 23, DeclareAIGenerated: true})
	if err != nil || prepared.RunID != "run-1" || prepared.Task.Article.ID != 23 || prepared.Task.Account.PlatformSubjectHash != "bound-hash" {
		t.Fatalf("unexpected prepare result %+v, %v", prepared, err)
	}
	completed, err := client.CompleteDesktopDryRun(context.Background(), prepared.RunID, DesktopDryRunCompleteRequest{Status: "passed", PlatformPostID: "dry-run", OpenedEditor: true})
	if err != nil || completed.Status != "passed" || requests != 2 {
		t.Fatalf("unexpected complete result %+v, requests=%d, err=%v", completed, requests, err)
	}
}

func TestDryRunAssetUsesRunScopedSignedPath(t *testing.T) {
	payload := []byte("image bytes")
	digest := sha256.Sum256(payload)
	client, closeServer := authenticatedTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/desktop/dry-runs/run-1/assets/cover" {
			t.Errorf("unexpected asset request %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("X-Geo-Signature") == "" {
			t.Error("asset request must carry device signature")
		}
		writer.Header().Set("Content-Type", "image/png")
		writer.Header().Set("X-Geo-Asset-SHA256", hex.EncodeToString(digest[:]))
		_, _ = writer.Write(payload)
	})
	defer closeServer()
	var output bytes.Buffer
	asset, err := client.DownloadDryRunAsset(context.Background(), "run-1", "cover", &output, 1024)
	if err != nil || asset.SHA256 != hex.EncodeToString(digest[:]) || !bytes.Equal(output.Bytes(), payload) {
		t.Fatalf("unexpected dry-run asset %+v, output=%q, err=%v", asset, output.Bytes(), err)
	}
}
