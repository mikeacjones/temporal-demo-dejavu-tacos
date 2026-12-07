package store

import (
	"errors"
	"math/rand/v2"
	"sync"
	"time"
)

type ArchitectureMode string

const (
	ModeTraditional ArchitectureMode = "traditional"
	ModeTemporal    ArchitectureMode = "temporal"
)

type FailureScenario string

const (
	ScenarioNone              FailureScenario = "none"
	ScenarioStoreConnectivity FailureScenario = "store_connectivity"
	ScenarioPaymentError      FailureScenario = "payment_error"
	ScenarioRandomChaos       FailureScenario = "random_chaos"
)

type PresentationMode string

const (
	PresentationSimple   PresentationMode = "simple"
	PresentationDetailed PresentationMode = "detailed"
)

type StepStatus string

const (
	StatusPending   StepStatus = "pending"
	StatusRunning   StepStatus = "running"
	StatusCompleted StepStatus = "completed"
	StatusFailed    StepStatus = "failed"
	StatusRetrying  StepStatus = "retrying"
)

type Settings struct {
	Mode             ArchitectureMode `json:"mode"`
	FailureScenario  FailureScenario  `json:"failure_scenario"`
	PresentationMode PresentationMode `json:"presentation_mode"`
}

func DefaultSettings() Settings {
	return Settings{
		Mode:             ModeTemporal,
		FailureScenario:  ScenarioStoreConnectivity,
		PresentationMode: PresentationDetailed,
	}
}

func (s Settings) Valid() bool {
	switch s.Mode {
	case ModeTraditional, ModeTemporal:
	default:
		return false
	}
	switch s.FailureScenario {
	case ScenarioNone, ScenarioStoreConnectivity, ScenarioPaymentError, ScenarioRandomChaos:
	default:
		return false
	}
	switch s.PresentationMode {
	case PresentationSimple, PresentationDetailed:
	default:
		return false
	}
	return true
}

type MenuItem struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Price       float64 `json:"price"`
	Image       string  `json:"image"`
	Category    string  `json:"category"`
}

type OrderItem struct {
	MenuItemID string  `json:"menu_item_id"`
	Name       string  `json:"name"`
	Quantity   int     `json:"quantity"`
	Price      float64 `json:"price"`
}

type Order struct {
	OrderID   string           `json:"order_id"`
	Items     []OrderItem      `json:"items"`
	Total     float64          `json:"total"`
	Status    string           `json:"status"`
	CreatedAt string           `json:"created_at"`
	Mode      ArchitectureMode `json:"-"`
	SessionID string           `json:"-"`
}

type StoreOrder struct {
	OrderID   string      `json:"order_id"`
	Items     []OrderItem `json:"items"`
	Total     float64     `json:"total"`
	Status    string      `json:"status"`
	CreatedAt string      `json:"created_at"`
}

type OrderEvent struct {
	OrderID     string           `json:"order_id"`
	Step        string           `json:"step"`
	Status      StepStatus       `json:"status"`
	Attempt     int              `json:"attempt"`
	MaxAttempts int              `json:"max_attempts"`
	Error       *string          `json:"error"`
	Detail      string           `json:"detail"`
	Timestamp   string           `json:"timestamp"`
	Mode        ArchitectureMode `json:"mode"`
}

var (
	ErrTooManyActiveOrders   = errors.New("too many active orders")
	ErrTooManySessionOrders  = errors.New("too many active orders in this session")
	ErrOrderNotFound         = errors.New("order not found")
	ErrForbidden             = errors.New("order does not belong to this session")
	ErrStoreOrderNotFound    = errors.New("order not received by store")
)

var MenuItems = []MenuItem{
	{
		ID:          "crunch-wrap",
		Name:        "Déjà Vu Crunch Wrap",
		Description: "A crunchy, cheesy wrap you swear you've had before.",
		Price:       5.49,
		Image:       "🌯",
		Category:    "Wraps",
	},
	{
		ID:          "taco-supreme",
		Name:        "Temporal Taco Supreme",
		Description: "Seasoned beef, lettuce, tomato, sour cream — timeless.",
		Price:       3.99,
		Image:       "🌮",
		Category:    "Tacos",
	},
	{
		ID:          "saga-nachos",
		Name:        "Saga Nachos Bell Grande",
		Description: "Layers of chips, cheese, beans, and beef. An epic saga in every bite.",
		Price:       4.79,
		Image:       "🧀",
		Category:    "Sides",
	},
	{
		ID:          "burrito",
		Name:        "Eventual Consistency Burrito",
		Description: "Everything comes together… eventually.",
		Price:       6.49,
		Image:       "🌯",
		Category:    "Burritos",
	},
	{
		ID:          "quesadilla",
		Name:        "Idempotent Quesadilla",
		Description: "Order it twice, get the same delicious result.",
		Price:       4.99,
		Image:       "🫓",
		Category:    "Specialties",
	},
	{
		ID:          "cinnamon-twists",
		Name:        "Retry Cinnamon Twists",
		Description: "So good you'll keep coming back.",
		Price:       1.99,
		Image:       "🍩",
		Category:    "Sweets",
	},
	{
		ID:          "churro",
		Name:        "Compensating Churro",
		Description: "When things go wrong, this makes it right.",
		Price:       2.49,
		Image:       "🥖",
		Category:    "Sweets",
	},
	{
		ID:          "baja-blast",
		Name:        "Baja Blast (Durable)",
		Description: "Refreshingly persistent.",
		Price:       2.29,
		Image:       "🥤",
		Category:    "Drinks",
	},
}

var MenuByID = func() map[string]MenuItem {
	m := make(map[string]MenuItem, len(MenuItems))
	for _, item := range MenuItems {
		m[item.ID] = item
	}
	return m
}()

// EventHub stores emitted events for an order and broadcasts them to live SSE
// subscribers. Late or reconnecting subscribers receive all buffered events first.
type EventHub struct {
	mu          sync.Mutex
	history     []OrderEvent
	subscribers map[chan OrderEvent]struct{}
	closed      bool
}

const maxEventsPerOrder = 100

func NewEventHub() *EventHub {
	return &EventHub{
		subscribers: make(map[chan OrderEvent]struct{}),
	}
}

func (h *EventHub) Publish(ev OrderEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if len(h.history) < maxEventsPerOrder {
		h.history = append(h.history, ev)
	}
	for ch := range h.subscribers {
		select {
		case ch <- ev:
		default:
			// Drop if subscriber is stalled so we never block the publisher.
		}
	}
}

// Subscribe returns a snapshot of past events, a channel for new events, and
// an unsubscribe function.
func (h *EventHub) Subscribe() ([]OrderEvent, <-chan OrderEvent, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	snapshot := make([]OrderEvent, len(h.history))
	copy(snapshot, h.history)

	ch := make(chan OrderEvent, 32)
	if h.closed {
		close(ch)
		return snapshot, ch, func() {}
	}
	h.subscribers[ch] = struct{}{}

	unsub := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subscribers[ch]; ok {
			delete(h.subscribers, ch)
			close(ch)
		}
	}
	return snapshot, ch, unsub
}

func (h *EventHub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for ch := range h.subscribers {
		delete(h.subscribers, ch)
		close(ch)
	}
}

// TerminalFinalStatus returns the final_status string and true if this event
// completes the SSE stream.
func TerminalFinalStatus(ev OrderEvent) (string, bool) {
	if ev.Status == StatusFailed && ev.Mode == ModeTraditional {
		return "failed", true
	}
	if ev.Status == StatusCompleted && (ev.Step == "capture_payment" || ev.Step == "notify_customer_success") {
		return "completed", true
	}
	if ev.Status == StatusCompleted && ev.Step == "release_payment_hold" {
		return "refunded", true
	}
	if ev.Status == StatusCompleted && ev.Step == "notify_customer_failure" {
		return "failed", true
	}
	return "", false
}

type SessionState struct {
	ID          string
	Settings    Settings
	StoreOnline bool
	LastSeen    time.Time
	OrderIDs    map[string]struct{}
}

type Options struct {
	SessionTTL          time.Duration
	MaxSessions         int
	MaxActiveOrders     int
	MaxOrdersPerSession int
}

// Store holds bounded, per-session in-memory demo state.
type Store struct {
	mu          sync.RWMutex
	opts        Options
	sessions    map[string]*SessionState
	orders      map[string]*Order
	storeOrders map[string]*StoreOrder
	hubs        map[string]*EventHub
	nowFn       func() time.Time
}

func New(opts Options) *Store {
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 20 * time.Minute
	}
	if opts.MaxSessions <= 0 {
		opts.MaxSessions = 5000
	}
	if opts.MaxActiveOrders <= 0 {
		opts.MaxActiveOrders = 2000
	}
	if opts.MaxOrdersPerSession <= 0 {
		opts.MaxOrdersPerSession = 20
	}
	return &Store{
		opts:        opts,
		sessions:    make(map[string]*SessionState),
		orders:      make(map[string]*Order),
		storeOrders: make(map[string]*StoreOrder),
		hubs:        make(map[string]*EventHub),
		nowFn:       time.Now,
	}
}

func defaultOnlineFor(scenario FailureScenario) bool {
	return scenario != ScenarioStoreConnectivity
}

func (s *Store) getOrCreateSessionLocked(sessionID string) *SessionState {
	now := s.nowFn()
	if sess, ok := s.sessions[sessionID]; ok {
		sess.LastSeen = now
		return sess
	}
	if len(s.sessions) >= s.opts.MaxSessions {
		s.evictOldestSessionLocked()
	}
	defaults := DefaultSettings()
	sess := &SessionState{
		ID:          sessionID,
		Settings:    defaults,
		StoreOnline: defaultOnlineFor(defaults.FailureScenario),
		LastSeen:    now,
		OrderIDs:    make(map[string]struct{}),
	}
	s.sessions[sessionID] = sess
	return sess
}

func (s *Store) evictOldestSessionLocked() {
	var oldestID string
	var oldestTime time.Time
	for id, sess := range s.sessions {
		if oldestID == "" || sess.LastSeen.Before(oldestTime) {
			oldestID = id
			oldestTime = sess.LastSeen
		}
	}
	if oldestID != "" {
		s.deleteSessionLocked(oldestID)
	}
}

func (s *Store) deleteSessionLocked(sessionID string) {
	sess, ok := s.sessions[sessionID]
	if !ok {
		return
	}
	for orderID := range sess.OrderIDs {
		delete(s.orders, orderID)
		delete(s.storeOrders, orderID)
		if hub, ok := s.hubs[orderID]; ok {
			hub.Close()
			delete(s.hubs, orderID)
		}
	}
	delete(s.sessions, sessionID)
}

func (s *Store) TouchSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getOrCreateSessionLocked(sessionID)
}

func (s *Store) GetSettings(sessionID string) Settings {
	if sessionID == "" {
		return DefaultSettings()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getOrCreateSessionLocked(sessionID).Settings
}

// UpdateSettings updates settings for a single session and resets ONLY that
// session's orders, store orders, SSE hubs, and store connectivity.
func (s *Store) UpdateSettings(sessionID string, next Settings) Settings {
	if sessionID == "" {
		return next
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.getOrCreateSessionLocked(sessionID)
	sess.Settings = next
	s.resetSessionOrdersLocked(sess)
	return sess.Settings
}

func (s *Store) ResetSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return
	}
	s.resetSessionOrdersLocked(sess)
}

func (s *Store) resetSessionOrdersLocked(sess *SessionState) {
	sess.StoreOnline = defaultOnlineFor(sess.Settings.FailureScenario)
	for orderID := range sess.OrderIDs {
		delete(s.orders, orderID)
		delete(s.storeOrders, orderID)
		if hub, ok := s.hubs[orderID]; ok {
			hub.Close()
			delete(s.hubs, orderID)
		}
	}
	sess.OrderIDs = make(map[string]struct{})
}

func (s *Store) EndSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteSessionLocked(sessionID)
}

// SweepExpired evicts all sessions idle past SessionTTL along with their orders,
// store orders, and SSE hubs. Returns the number of evicted sessions.
func (s *Store) SweepExpired() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := s.nowFn().Add(-s.opts.SessionTTL)
	evicted := 0
	for id, sess := range s.sessions {
		if sess.LastSeen.Before(cutoff) {
			s.deleteSessionLocked(id)
			evicted++
		}
	}
	return evicted
}

func (s *Store) IsStoreOnline(sessionID string) bool {
	if sessionID == "" {
		return defaultOnlineFor(DefaultSettings().FailureScenario)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getOrCreateSessionLocked(sessionID).StoreOnline
}

func (s *Store) SetStoreOnline(sessionID string, online bool) bool {
	if sessionID == "" {
		return online
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.getOrCreateSessionLocked(sessionID)
	sess.StoreOnline = online
	return online
}

func (s *Store) ToggleStoreOnline(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.getOrCreateSessionLocked(sessionID)
	sess.StoreOnline = !sess.StoreOnline
	return sess.StoreOnline
}

func (s *Store) CreateOrder(sessionID string, order *Order) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.orders) >= s.opts.MaxActiveOrders {
		return ErrTooManyActiveOrders
	}

	var sess *SessionState
	if sessionID != "" {
		sess = s.getOrCreateSessionLocked(sessionID)
		if len(sess.OrderIDs) >= s.opts.MaxOrdersPerSession {
			return ErrTooManySessionOrders
		}
		order.Mode = sess.Settings.Mode
		order.SessionID = sessionID
		sess.OrderIDs[order.OrderID] = struct{}{}
	} else {
		order.Mode = DefaultSettings().Mode
	}

	s.orders[order.OrderID] = order
	s.hubs[order.OrderID] = NewEventHub()
	return nil
}

func (s *Store) GetOrder(orderID, sessionID string) (*Order, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	order, ok := s.orders[orderID]
	if !ok {
		return nil, ErrOrderNotFound
	}
	if sessionID != "" && order.SessionID != "" && order.SessionID != sessionID {
		return nil, ErrForbidden
	}
	cp := *order
	return &cp, nil
}

func (s *Store) GetEventHub(orderID string) (*EventHub, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hub, ok := s.hubs[orderID]
	return hub, ok
}

func (s *Store) EmitEvent(ev OrderEvent) bool {
	s.mu.Lock()
	hub, ok := s.hubs[ev.OrderID]
	if !ok {
		s.mu.Unlock()
		return false
	}

	// Capture without Mark Ready means the workflow's kitchen wait timed out,
	// so close the order on the KDS and emit the auto-completed order_ready event.
	var autoReady *OrderEvent
	if ev.Step == "capture_payment" {
		if so, exists := s.storeOrders[ev.OrderID]; exists && so.Status != "ready" {
			so.Status = "ready"
			autoReady = &OrderEvent{
				OrderID:     ev.OrderID,
				Step:        "order_ready",
				Status:      StatusCompleted,
				Attempt:     1,
				MaxAttempts: 1,
				Detail:      "Kitchen wait timed out. Order auto-completed.",
				Timestamp:   s.nowFn().Format(time.RFC3339Nano),
				Mode:        ev.Mode,
			}
		}
	}
	s.mu.Unlock()

	if autoReady != nil {
		hub.Publish(*autoReady)
	}
	hub.Publish(ev)
	return true
}

func (s *Store) RegisterStoreOrder(orderID string, payload StoreOrder) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, exists := s.orders[orderID]
	if !exists {
		return false
	}
	if payload.OrderID == "" {
		payload.OrderID = orderID
	}
	if len(payload.Items) == 0 {
		payload.Items = order.Items
	}
	if payload.Total == 0 {
		payload.Total = order.Total
	}
	if payload.Status == "" {
		payload.Status = "preparing"
	}
	if payload.CreatedAt == "" {
		payload.CreatedAt = order.CreatedAt
	}
	cp := payload
	s.storeOrders[orderID] = &cp
	return true
}

func (s *Store) ListStoreOrders(sessionID string) []StoreOrder {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if sessionID == "" {
		return []StoreOrder{}
	}
	sess, ok := s.sessions[sessionID]
	if !ok {
		return []StoreOrder{}
	}
	result := make([]StoreOrder, 0, len(sess.OrderIDs))
	for orderID := range sess.OrderIDs {
		if so, exists := s.storeOrders[orderID]; exists {
			result = append(result, *so)
		}
	}
	return result
}

func (s *Store) MarkOrderReady(orderID, sessionID string) (ArchitectureMode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	order, exists := s.orders[orderID]
	if !exists {
		return "", ErrStoreOrderNotFound
	}
	if sessionID != "" && order.SessionID != "" && order.SessionID != sessionID {
		return "", ErrForbidden
	}
	so, ok := s.storeOrders[orderID]
	if !ok {
		return "", ErrStoreOrderNotFound
	}
	so.Status = "ready"
	return order.Mode, nil
}

// ShouldFail evaluates whether a step should simulate failure using the
// originating order's session settings and store connectivity.
func (s *Store) ShouldFail(step, orderID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	settings := DefaultSettings()
	storeOnline := defaultOnlineFor(settings.FailureScenario)

	if orderID != "" {
		if order, ok := s.orders[orderID]; ok && order.SessionID != "" {
			if sess, exists := s.sessions[order.SessionID]; exists {
				settings = sess.Settings
				storeOnline = sess.StoreOnline
			}
		}
	}

	switch settings.FailureScenario {
	case ScenarioNone:
		return false
	case ScenarioStoreConnectivity:
		return (step == "submit_to_store" || step == "validate_store_submit") && !storeOnline
	case ScenarioPaymentError:
		return step == "authorize_payment"
	case ScenarioRandomChaos:
		return rand.Float64() < 0.3
	default:
		return false
	}
}

func (s *Store) Stats() (sessions, orders, storeOrders, hubs int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions), len(s.orders), len(s.storeOrders), len(s.hubs)
}
