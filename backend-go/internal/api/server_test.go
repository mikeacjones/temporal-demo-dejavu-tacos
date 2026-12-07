package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/config"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/ratelimit"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/store"
)

type fakeTemporal struct {
	startedIDs  []string
	signaledIDs []string
}

func (f *fakeTemporal) StartOrderWorkflow(ctx context.Context, workflowID string, input map[string]any) (string, error) {
	f.startedIDs = append(f.startedIDs, workflowID)
	return "run-123", nil
}

func (f *fakeTemporal) SignalOrderReady(ctx context.Context, workflowID string) error {
	f.signaledIDs = append(f.signaledIDs, workflowID)
	return nil
}

func (f *fakeTemporal) Close() {}

func newTestServer(t *testing.T, hideUI bool, rateBurst int) (*Server, *fakeTemporal) {
	t.Helper()
	cfg := config.Config{
		Port:                 "8000",
		InternalPort:         "8001",
		TemporalAddress:      "demo.a2dd6.tmprl.cloud:7233",
		TemporalNamespace:    "demo.a2dd6",
		TemporalTaskQueue:    "dejavu-tacos",
		HideTemporalUI:       hideUI,
		WorkerLanguage:       "go",
		KitchenWaitTimeout:   10 * time.Minute,
		SessionTTL:           20 * time.Minute,
		MaxSessions:          100,
		MaxActiveOrders:      100,
		MaxOrdersPerSession:  10,
		OrderRateLimitPerMin: 60,
		OrderRateBurst:       rateBurst,
	}
	st := store.New(store.Options{
		SessionTTL:          cfg.SessionTTL,
		MaxSessions:         cfg.MaxSessions,
		MaxActiveOrders:     cfg.MaxActiveOrders,
		MaxOrdersPerSession: cfg.MaxOrdersPerSession,
	})
	ft := &fakeTemporal{}
	lim := ratelimit.New(cfg.OrderRateLimitPerMin, cfg.OrderRateBurst, time.Minute)
	return NewServer(context.Background(), cfg, st, ft, lim), ft
}

func TestInternalRoutesNotExposedOnPublicHandler(t *testing.T) {
	srv, _ := newTestServer(t, false, 10)
	pub := srv.PublicHandler()

	req := httptest.NewRequest(http.MethodGet, "/api/internal/should-fail/submit_to_store", nil)
	rec := httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for internal route on public handler, got %d", rec.Code)
	}

	// Internal handler should serve it.
	internal := srv.InternalHandler()
	rec2 := httptest.NewRecorder()
	internal.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on internal handler, got %d", rec2.Code)
	}
}

func TestOrderLifecycleCrossSessionAndRateLimit(t *testing.T) {
	srv, ft := newTestServer(t, true, 2)
	pub := srv.PublicHandler()
	internal := srv.InternalHandler()

	// HideTemporalUI should suppress URLs.
	reqUI := httptest.NewRequest(http.MethodGet, "/api/temporal-ui", nil)
	recUI := httptest.NewRecorder()
	pub.ServeHTTP(recUI, reqUI)
	var uiResp map[string]string
	_ = json.NewDecoder(recUI.Body).Decode(&uiResp)
	if uiResp["namespace_url"] != "" {
		t.Fatalf("expected empty namespace_url when HideTemporalUI=true, got %q", uiResp["namespace_url"])
	}

	// Create order for sess-1.
	body := `{"items":[{"menu_item_id":"taco-supreme","name":"Temporal Taco Supreme","quantity":2,"price":3.99}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Id", "sess-1")
	req.RemoteAddr = "1.2.3.4:1234"
	rec := httptest.NewRecorder()
	pub.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 creating order, got %d: %s", rec.Code, rec.Body.String())
	}

	var created struct {
		OrderID       string  `json:"order_id"`
		Total         float64 `json:"total"`
		TemporalUIURL string  `json:"temporal_ui_url"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&created)
	if len(created.OrderID) < 32 {
		t.Fatalf("expected full UUID order_id, got %q", created.OrderID)
	}
	if created.Total != 7.98 {
		t.Fatalf("expected total 7.98, got %v", created.Total)
	}
	if created.TemporalUIURL != "" {
		t.Fatalf("expected empty temporal_ui_url when hidden, got %q", created.TemporalUIURL)
	}
	if len(ft.startedIDs) != 1 {
		t.Fatalf("expected 1 workflow started, got %d", len(ft.startedIDs))
	}

	// Another session cannot read sess-1's order.
	reqOther := httptest.NewRequest(http.MethodGet, "/api/orders/"+created.OrderID, nil)
	reqOther.Header.Set("X-Session-Id", "sess-2")
	recOther := httptest.NewRecorder()
	pub.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-session order read, got %d", recOther.Code)
	}

	// Worker registers store order via internal handler, then sess-1 marks ready.
	regReq := httptest.NewRequest(http.MethodPost, "/api/internal/store-orders/"+created.OrderID, bytes.NewBufferString(`{"status":"preparing"}`))
	regRec := httptest.NewRecorder()
	internal.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusOK {
		t.Fatalf("expected 200 registering store order, got %d", regRec.Code)
	}

	readyReq := httptest.NewRequest(http.MethodPost, "/api/store/order-ready/"+created.OrderID, nil)
	readyReq.Header.Set("X-Session-Id", "sess-1")
	readyRec := httptest.NewRecorder()
	pub.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("expected 200 marking order ready, got %d: %s", readyRec.Code, readyRec.Body.String())
	}
	if len(ft.signaledIDs) != 1 {
		t.Fatalf("expected 1 workflow signal, got %d", len(ft.signaledIDs))
	}

	// Rate limit check (burst=2; 1 already used, 2nd succeeds, 3rd gets 429).
	for i, want := range []int{http.StatusOK, http.StatusTooManyRequests} {
		r := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Session-Id", "sess-1")
		r.RemoteAddr = "1.2.3.4:1234"
		w := httptest.NewRecorder()
		pub.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("burst req %d: expected %d, got %d", i+2, want, w.Code)
		}
	}
}

func TestSPAFallbackAndUnknownAPIRoute(t *testing.T) {
	srv, _ := newTestServer(t, false, 10)
	pub := srv.PublicHandler()

	// Root serves embedded HTML.
	rec := httptest.NewRecorder()
	pub.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 HTML for /, got %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Unknown /api/* returns 404, never index.html.
	recAPI := httptest.NewRecorder()
	pub.ServeHTTP(recAPI, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if recAPI.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api route, got %d", recAPI.Code)
	}
}
