package metric

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"go.uber.org/zap"
)

func TestDispatchWaitsForEnabledBrowserStartup(t *testing.T) {
	supervisor := pybrowser.New(pybrowser.Options{Enabled: true})
	scheduler := &Scheduler{pyClient: pybrowser.NewClient(supervisor)}
	// A nil repository would panic if startup attempted to scan or claim.
	// Pending queries must remain untouched until the browser is healthy.
	scheduler.dispatchReadyQueries(context.Background())
}

func TestMetricExecutorIdentityFencesRecovery(t *testing.T) {
	const instance = "original-executor"
	active := false
	returnedInstance := instance
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/metric/instance":
			_, _ = fmt.Fprintf(w, `{"instance_id":%q}`, returnedInstance)
		case "/v1/metric/queries/77/quiesce":
			var req struct {
				DispatchOwner string `json:"dispatch_owner"`
				ExpectedID    string `json:"expected_instance_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode quiesce: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, `{"query_id":77,"dispatch_owner":%q,"matched":%t,"active":%t,"instance_id":%q}`,
				req.DispatchOwner, req.ExpectedID == returnedInstance, active, returnedInstance)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	supervisor := pybrowser.New(pybrowser.Options{
		Enabled: true, ExternalURL: server.URL, ExternalToken: "test-token",
	})
	s := &Scheduler{
		pyClient:           pybrowser.NewClient(supervisor),
		dispatchInstanceID: "current",
		log:                zap.NewNop(),
	}
	ctx := context.Background()
	got, err := s.pyBrowserInstanceID(ctx)
	if err != nil || got != instance {
		t.Fatalf("executor identity: got=%q err=%v", got, err)
	}
	query := &Query{ID: 77, DispatchOwner: "old-worker-77", DispatchEngine: browserengine.EnginePython,
		DispatchInstanceID: instance}
	if !s.proveDispatchInactive(ctx, query) {
		t.Fatal("original inactive Python process should permit recovery after Go restart")
	}
	if s.proveExecutorInactive(ctx, query) {
		t.Fatal("a different Go owner must not rebind a query")
	}
	active = true
	if s.proveDispatchInactive(ctx, query) {
		t.Fatal("active Python query cannot release account")
	}
	active = false
	returnedInstance = "replacement-executor"
	if s.proveDispatchInactive(ctx, query) {
		t.Fatal("new Python process cannot attest old process cleanup")
	}
	query.Status, query.DispatchState, query.FailureReason =
		QueryStatusFailed, "not_started", "executor_instance_changed"
	if !s.proveDispatchInactive(ctx, query) {
		t.Fatal("explicit pre-handler instance rejection must release unused lease")
	}
	query.Status, query.DispatchState, query.FailureReason = "", "", ""
	if got, err := s.pyBrowserInstanceID(ctx); err != nil || got != returnedInstance {
		t.Fatalf("new executor identity: got=%q err=%v", got, err)
	}
	query.DispatchOwner = "current-77"
	if s.proveExecutorInactive(ctx, query) {
		t.Fatal("current Go owner cannot accept a different Python process")
	}
	returnedInstance = instance
	if !s.proveExecutorInactive(ctx, query) {
		t.Fatal("same Python process with inactive query should permit safe rebind")
	}
	if !s.proveDispatchInactive(ctx, &Query{ID: 77, DispatchOwner: "old-worker-77"}) {
		t.Fatal("a claim without a recorded executor never started Ask and can recover")
	}
	query.DispatchEngine = browserengine.EngineGo
	if s.proveDispatchInactive(ctx, &Query{ID: 77, DispatchOwner: "old-worker-77", DispatchEngine: browserengine.EngineGo}) {
		t.Fatal("old Go browser process cannot be assumed inactive")
	}
}
