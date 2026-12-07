package store

import (
	"testing"
	"time"
)

func TestSessionIsolationAndEviction(t *testing.T) {
	now := time.Now()
	st := New(Options{
		SessionTTL:          10 * time.Minute,
		MaxSessions:         100,
		MaxActiveOrders:     100,
		MaxOrdersPerSession: 10,
	})
	st.nowFn = func() time.Time { return now }

	// Session A switches to traditional + payment_error; Session B stays temporal + store_connectivity.
	st.TouchSession("sess-a")
	st.TouchSession("sess-b")

	orderB := &Order{OrderID: "order-b", Items: []OrderItem{{MenuItemID: "taco-supreme", Quantity: 1, Price: 3.99}}, Total: 3.99}
	if err := st.CreateOrder("sess-b", orderB); err != nil {
		t.Fatalf("CreateOrder sess-b: %v", err)
	}
	st.RegisterStoreOrder("order-b", StoreOrder{OrderID: "order-b", Status: "preparing"})

	// Updating settings for sess-a must NOT reset sess-b.
	st.UpdateSettings("sess-a", Settings{
		Mode:             ModeTraditional,
		FailureScenario:  ScenarioPaymentError,
		PresentationMode: PresentationSimple,
	})
	orderA := &Order{OrderID: "order-a", Items: []OrderItem{{MenuItemID: "taco-supreme", Quantity: 1, Price: 3.99}}, Total: 3.99}
	if err := st.CreateOrder("sess-a", orderA); err != nil {
		t.Fatalf("CreateOrder sess-a: %v", err)
	}

	if got := st.GetSettings("sess-b"); got.Mode != ModeTemporal || got.FailureScenario != ScenarioStoreConnectivity {
		t.Fatalf("sess-b settings mutated by sess-a: %+v", got)
	}
	if got := st.ListStoreOrders("sess-b"); len(got) != 1 || got[0].OrderID != "order-b" {
		t.Fatalf("sess-b store orders lost after sess-a settings update: %+v", got)
	}

	// ShouldFail evaluates per-order session settings and store connectivity.
	if !st.ShouldFail("authorize_payment", "order-a") {
		t.Fatalf("expected authorize_payment to fail for order-a (payment_error)")
	}
	if st.ShouldFail("authorize_payment", "order-b") {
		t.Fatalf("expected authorize_payment NOT to fail for order-b (store_connectivity)")
	}
	if !st.ShouldFail("submit_to_store", "order-b") {
		t.Fatalf("expected submit_to_store to fail for order-b while sess-b offline")
	}
	st.SetStoreOnline("sess-b", true)
	if st.ShouldFail("submit_to_store", "order-b") {
		t.Fatalf("expected submit_to_store to succeed for order-b once sess-b online")
	}

	// EndSession must drop orders, storeOrders, and hubs for that session only.
	st.EndSession("sess-b")
	sessions, orders, storeOrders, hubs := st.Stats()
	if sessions != 1 || orders != 1 || storeOrders != 0 || hubs != 1 {
		t.Fatalf("unexpected stats after EndSession(sess-b): sessions=%d orders=%d storeOrders=%d hubs=%d", sessions, orders, storeOrders, hubs)
	}

	// Advance clock past TTL and sweep sess-a.
	now = now.Add(15 * time.Minute)
	if evicted := st.SweepExpired(); evicted != 1 {
		t.Fatalf("expected 1 evicted session, got %d", evicted)
	}
	sessions, orders, storeOrders, hubs = st.Stats()
	if sessions != 0 || orders != 0 || storeOrders != 0 || hubs != 0 {
		t.Fatalf("expected all maps empty after sweep: sessions=%d orders=%d storeOrders=%d hubs=%d", sessions, orders, storeOrders, hubs)
	}
}

func TestEventHubReplaysHistory(t *testing.T) {
	hub := NewEventHub()
	hub.Publish(OrderEvent{OrderID: "o1", Step: "validate_order", Status: StatusCompleted, Mode: ModeTemporal})
	hub.Publish(OrderEvent{OrderID: "o1", Step: "validate_store", Status: StatusRunning, Mode: ModeTemporal})

	snap, ch, unsub := hub.Subscribe()
	defer unsub()

	if len(snap) != 2 {
		t.Fatalf("expected 2 buffered events, got %d", len(snap))
	}

	hub.Publish(OrderEvent{OrderID: "o1", Step: "validate_store", Status: StatusCompleted, Mode: ModeTemporal})
	select {
	case ev := <-ch:
		if ev.Step != "validate_store" || ev.Status != StatusCompleted {
			t.Fatalf("unexpected live event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for live event")
	}
}
