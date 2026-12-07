package traditional

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/mikeacjones/dejavu-tacos-temporal-oms-demo/backend-go/internal/store"
)

// ProcessOrder executes the direct-call "traditional" order flow with no
// retries and no saga compensation, emitting live SSE updates into st.
func ProcessOrder(ctx context.Context, st *store.Store, order *store.Order) {
	emit := func(step string, status store.StepStatus, detail string, errMsg *string) {
		st.EmitEvent(store.OrderEvent{
			OrderID:     order.OrderID,
			Step:        step,
			Status:      status,
			Attempt:     1,
			MaxAttempts: 1,
			Error:       errMsg,
			Detail:      detail,
			Timestamp:   time.Now().Format(time.RFC3339Nano),
			Mode:        store.ModeTraditional,
		})
	}
	sleep := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}

	// Step 1: Validate Order
	emit("validate_order", store.StatusRunning, "", nil)
	if !sleep(200 * time.Millisecond) {
		return
	}
	if st.ShouldFail("validate_order", order.OrderID) {
		msg := "Order validation failed — invalid items"
		emit("validate_order", store.StatusFailed, "", &msg)
		return
	}
	emit("validate_order", store.StatusCompleted, fmt.Sprintf("Validated %d items, total $%.2f", len(order.Items), order.Total), nil)

	// Step 2: Validate Store
	emit("validate_store", store.StatusRunning, "", nil)
	if !sleep(300 * time.Millisecond) {
		return
	}
	if st.ShouldFail("validate_store", order.OrderID) {
		msg := "Unable to reach store — connection refused"
		emit("validate_store", store.StatusFailed, "", &msg)
		return
	}
	emit("validate_store", store.StatusCompleted, "Déjà Vu Tacos #42 is open, ~12 min wait", nil)

	// Step 3: Authorize Payment
	emit("authorize_payment", store.StatusRunning, "", nil)
	if !sleep(500 * time.Millisecond) {
		return
	}
	if st.ShouldFail("authorize_payment", order.OrderID) {
		msg := "Payment gateway timeout — connection refused"
		emit("authorize_payment", store.StatusFailed, "", &msg)
		return
	}
	authID := "auth_" + uuid.NewString()[:8]
	emit("authorize_payment", store.StatusCompleted, fmt.Sprintf("Hold placed: $%.2f (auth: %s)", order.Total, authID), nil)

	// Step 4: Clear Cart
	emit("clear_cart", store.StatusRunning, "", nil)
	if !sleep(100 * time.Millisecond) {
		return
	}
	emit("clear_cart", store.StatusCompleted, "Cart cleared", nil)

	// Step 5: Submit to Store — no retries, no compensation
	emit("submit_to_store", store.StatusRunning, "", nil)
	if !sleep(500 * time.Millisecond) {
		return
	}
	if st.ShouldFail("submit_to_store", order.OrderID) {
		msg := "Store connectivity lost — Bob accidentally unplugged the ethernet"
		detail := fmt.Sprintf(
			"CRITICAL: Payment hold of $%.2f (auth: %s) was placed but the store never received the order. No automatic recovery. Customer support ticket required.",
			order.Total, authID,
		)
		emit("submit_to_store", store.StatusFailed, detail, &msg)
		return
	}

	st.RegisterStoreOrder(order.OrderID, store.StoreOrder{
		OrderID:   order.OrderID,
		Items:     order.Items,
		Total:     order.Total,
		Status:    "preparing",
		CreatedAt: order.CreatedAt,
	})
	emit("submit_to_store", store.StatusCompleted, "Store accepted, ready in ~12 min", nil)
}
