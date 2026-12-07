package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/config"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/ratelimit"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/store"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/traditional"
	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/web"
)

const (
	maxBodyBytes      = 64 * 1024
	maxItemsPerOrder  = 25
	maxItemQuantity   = 50
	sseIdleTimeout    = 300 * time.Second
	sseKeepaliveEvery = 15 * time.Second
)

type Server struct {
	cfg      config.Config
	store    *store.Store
	temporal TemporalStarter
	limiter  *ratelimit.KeyedLimiter
	bgCtx    context.Context
	spa      http.Handler
}

func NewServer(
	bgCtx context.Context,
	cfg config.Config,
	st *store.Store,
	tc TemporalStarter,
	limiter *ratelimit.KeyedLimiter,
) *Server {
	return &Server{
		cfg:      cfg,
		store:    st,
		temporal: tc,
		limiter:  limiter,
		bgCtx:    bgCtx,
		spa:      web.SPAHandler(cfg.StaticDir),
	}
}

// PublicHandler returns the HTTP handler for the public-facing port (SPA + public /api/*).
func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/worker-language", s.handleWorkerLanguage)
	mux.HandleFunc("GET /api/temporal-ui", s.handleTemporalUI)
	mux.HandleFunc("GET /api/menu", s.handleMenu)

	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("POST /api/settings", s.handleUpdateSettings)

	mux.HandleFunc("POST /api/orders", s.handleCreateOrder)
	mux.HandleFunc("GET /api/orders/{order_id}", s.handleGetOrder)
	mux.HandleFunc("GET /api/orders/{order_id}/events", s.handleOrderEvents)

	mux.HandleFunc("GET /api/store/status", s.handleStoreStatus)
	mux.HandleFunc("POST /api/store/toggle-connection", s.handleToggleStoreConnection)
	mux.HandleFunc("POST /api/store/go-online", s.handleStoreGoOnline)
	mux.HandleFunc("POST /api/store/go-offline", s.handleStoreGoOffline)
	mux.HandleFunc("GET /api/store/orders", s.handleListStoreOrders)
	mux.HandleFunc("POST /api/store/order-ready/{order_id}", s.handleMarkOrderReady)

	mux.HandleFunc("POST /api/session/end", s.handleEndSession)
	mux.HandleFunc("POST /api/reset", s.handleResetSession)

	if s.cfg.ExposeInternalOnMain {
		s.registerInternalRoutes(mux)
	}

	mux.Handle("/", s.spa)

	return s.corsMiddleware(mux)
}

// InternalHandler returns the HTTP handler for the internal-only worker port.
func (s *Server) InternalHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	s.registerInternalRoutes(mux)
	return mux
}

func (s *Server) registerInternalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/internal/events", s.handleInternalPushEvent)
	mux.HandleFunc("GET /api/internal/should-fail/{step}", s.handleInternalShouldFail)
	mux.HandleFunc("POST /api/internal/store-orders/{order_id}", s.handleInternalRegisterStoreOrder)
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(s.cfg.AllowedOrigins))
	allowAny := false
	for _, o := range s.cfg.AllowedOrigins {
		if o == "*" {
			allowAny = true
		}
		allowed[o] = struct{}{}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if allowAny {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else if _, ok := allowed[origin]; ok {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Session-Id")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sessionIDFromRequest(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get("X-Session-Id"))
	if len(id) > 128 {
		return id[:128]
	}
	return id
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if first, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(first)
		}
		return strings.TrimSpace(xff)
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]string{"detail": detail})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Public endpoints
// ---------------------------------------------------------------------------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleWorkerLanguage(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"language": s.cfg.WorkerLanguage})
}

func (s *Server) handleTemporalUI(w http.ResponseWriter, r *http.Request) {
	ns := s.cfg.TemporalNamespace
	if s.cfg.HideTemporalUI {
		ns = ""
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"base_url":      s.cfg.TemporalUIBaseURL(),
		"namespace":     ns,
		"namespace_url": s.cfg.TemporalNamespaceURL(),
	})
}

func (s *Server) handleMenu(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, store.MenuItems)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	writeJSON(w, http.StatusOK, s.store.GetSettings(sid))
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var next store.Settings
	if err := decodeJSON(w, r, &next); err != nil {
		writeError(w, http.StatusBadRequest, "invalid settings payload")
		return
	}
	if !next.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid settings values")
		return
	}
	sid := sessionIDFromRequest(r)
	updated := s.store.UpdateSettings(sid, next)
	writeJSON(w, http.StatusOK, updated)
}

type createOrderRequest struct {
	Items []store.OrderItem `json:"items"`
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	if s.limiter != nil {
		key := clientIP(r)
		if !s.limiter.Allow(key) {
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded; please wait a moment before placing another order")
			return
		}
	}

	var req createOrderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid order payload")
		return
	}

	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "order must contain at least one item")
		return
	}
	if len(req.Items) > maxItemsPerOrder {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("order cannot exceed %d items", maxItemsPerOrder))
		return
	}

	normalized := make([]store.OrderItem, 0, len(req.Items))
	var total float64
	for _, item := range req.Items {
		if item.Quantity <= 0 || item.Quantity > maxItemQuantity {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("item quantity must be between 1 and %d", maxItemQuantity))
			return
		}
		if menuItem, ok := store.MenuByID[item.MenuItemID]; ok {
			item.Name = menuItem.Name
			item.Price = menuItem.Price
		} else if item.Price <= 0 || item.Price > 1000 || math.IsNaN(item.Price) || math.IsInf(item.Price, 0) {
			writeError(w, http.StatusBadRequest, "invalid item price")
			return
		}
		normalized = append(normalized, item)
		total += item.Price * float64(item.Quantity)
	}
	total = math.Round(total*100) / 100

	sid := sessionIDFromRequest(r)
	orderID := uuid.NewString()
	order := &store.Order{
		OrderID:   orderID,
		Items:     normalized,
		Total:     total,
		Status:    "pending",
		CreatedAt: time.Now().Format(time.RFC3339Nano),
	}

	if err := s.store.CreateOrder(sid, order); err != nil {
		if errors.Is(err, store.ErrTooManyActiveOrders) || errors.Is(err, store.ErrTooManySessionOrders) {
			writeError(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "could not create order")
		return
	}

	var workflowID, runID, workflowUIURL string

	if order.Mode == store.ModeTraditional {
		go traditional.ProcessOrder(s.bgCtx, s.store, order)
	} else {
		workflowID = "order-" + orderID
		input := map[string]any{
			"order_id":                     orderID,
			"items":                        order.Items,
			"total":                        order.Total,
			"kitchen_wait_timeout_seconds": s.cfg.KitchenWaitTimeout.Seconds(),
		}
		var err error
		runID, err = s.temporal.StartOrderWorkflow(r.Context(), workflowID, input)
		if err != nil {
			log.Printf("error starting workflow %s: %v", workflowID, err)
			writeError(w, http.StatusBadGateway, "unable to start Temporal workflow")
			return
		}
		workflowUIURL = s.cfg.TemporalWorkflowURL(workflowID, runID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"order_id":        orderID,
		"status":          "accepted",
		"total":           total,
		"workflow_id":     workflowID,
		"run_id":          runID,
		"temporal_ui_url": workflowUIURL,
	})
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("order_id")
	sid := sessionIDFromRequest(r)
	order, err := s.store.GetOrder(orderID, sid)
	if err != nil {
		if errors.Is(err, store.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusNotFound, "Order not found")
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) handleOrderEvents(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("order_id")
	hub, ok := s.store.GetEventHub(orderID)
	if !ok {
		writeError(w, http.StatusNotFound, "Order not found")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	snapshot, ch, unsub := hub.Subscribe()
	defer unsub()

	sendEvent := func(eventName string, payload any) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	for _, ev := range snapshot {
		if !sendEvent("order_update", ev) {
			return
		}
		if finalStatus, done := store.TerminalFinalStatus(ev); done {
			sendEvent("order_complete", map[string]string{"final_status": finalStatus})
			return
		}
	}

	idleTimer := time.NewTimer(sseIdleTimeout)
	defer idleTimer.Stop()
	keepalive := time.NewTicker(sseKeepaliveEvery)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.bgCtx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(sseIdleTimeout)

			if !sendEvent("order_update", ev) {
				return
			}
			if finalStatus, done := store.TerminalFinalStatus(ev); done {
				sendEvent("order_complete", map[string]string{"final_status": finalStatus})
				return
			}
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-idleTimer.C:
			sendEvent("timeout", map[string]bool{"timeout": true})
			return
		}
	}
}

func (s *Server) handleStoreStatus(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	s.store.TouchSession(sid)
	writeJSON(w, http.StatusOK, map[string]bool{"online": s.store.IsStoreOnline(sid)})
}

func (s *Server) handleToggleStoreConnection(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	writeJSON(w, http.StatusOK, map[string]bool{"online": s.store.ToggleStoreOnline(sid)})
}

func (s *Server) handleStoreGoOnline(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	writeJSON(w, http.StatusOK, map[string]bool{"online": s.store.SetStoreOnline(sid, true)})
}

func (s *Server) handleStoreGoOffline(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	writeJSON(w, http.StatusOK, map[string]bool{"online": s.store.SetStoreOnline(sid, false)})
}

func (s *Server) handleListStoreOrders(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	writeJSON(w, http.StatusOK, s.store.ListStoreOrders(sid))
}

func (s *Server) handleMarkOrderReady(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("order_id")
	sid := sessionIDFromRequest(r)

	mode, err := s.store.MarkOrderReady(orderID, sid)
	if err != nil {
		if errors.Is(err, store.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusNotFound, "Order not received by store")
		return
	}

	if mode == store.ModeTemporal {
		if err := s.temporal.SignalOrderReady(r.Context(), "order-"+orderID); err != nil {
			log.Printf("error signaling workflow order-%s: %v", orderID, err)
			writeError(w, http.StatusBadGateway, "unable to signal Temporal workflow")
			return
		}
	}

	s.store.EmitEvent(store.OrderEvent{
		OrderID:     orderID,
		Step:        "order_ready",
		Status:      store.StatusCompleted,
		Attempt:     1,
		MaxAttempts: 1,
		Detail:      "Order marked as ready for pickup!",
		Timestamp:   time.Now().Format(time.RFC3339Nano),
		Mode:        mode,
	})

	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "signaled",
		"order_id": orderID,
	})
}

func (s *Server) handleEndSession(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		sid = sessionIDFromRequest(r)
	}
	s.store.EndSession(sid)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ended"})
}

func (s *Server) handleResetSession(w http.ResponseWriter, r *http.Request) {
	sid := sessionIDFromRequest(r)
	s.store.ResetSession(sid)
	writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
}

// ---------------------------------------------------------------------------
// Internal worker endpoints (served on INTERNAL_PORT only)
// ---------------------------------------------------------------------------

func (s *Server) handleInternalPushEvent(w http.ResponseWriter, r *http.Request) {
	var ev store.OrderEvent
	if err := decodeJSON(w, r, &ev); err != nil {
		writeError(w, http.StatusBadRequest, "invalid event payload")
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().Format(time.RFC3339Nano)
	}
	if !s.store.EmitEvent(ev) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "reason": "unknown order"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (s *Server) handleInternalShouldFail(w http.ResponseWriter, r *http.Request) {
	step := r.PathValue("step")
	orderID := strings.TrimSpace(r.URL.Query().Get("order_id"))
	writeJSON(w, http.StatusOK, map[string]bool{
		"should_fail": s.store.ShouldFail(step, orderID),
	})
}

func (s *Server) handleInternalRegisterStoreOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("order_id")
	var payload store.StoreOrder
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid store order payload")
		return
	}
	s.store.RegisterStoreOrder(orderID, payload)
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}
