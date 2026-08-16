package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"energyops/internal/domain"
)

func TestStore_SaveAndGetOrder(t *testing.T) {
	s := New("")
	w := &domain.WorkOrder{
		ID: "WO-1", CabinID: "cabin-x", Status: domain.StatusPending,
		Photos: []string{"a.jpg"}, Measurements: map[string]float64{"temp": 45.5},
		Events: []domain.Event{{Action: "create"}},
	}
	if err := s.SaveOrder(w); err != nil {
		t.Fatal(err)
	}
	got, ok := s.GetOrder("WO-1")
	if !ok {
		t.Fatal("order not found")
	}
	if got.Status != domain.StatusPending || len(got.Photos) != 1 || got.Measurements["temp"] != 45.5 {
		t.Fatalf("unexpected order: %+v", got)
	}
	// Mutating the returned clone must not affect the stored copy.
	got.Photos[0] = "mutated.jpg"
	got.Measurements["temp"] = 999
	again, _ := s.GetOrder("WO-1")
	if again.Photos[0] != "a.jpg" || again.Measurements["temp"] != 45.5 {
		t.Fatal("store returned a shared reference; clone isolation failed")
	}
}

func TestStore_ConcurrentSaveIsSafe(t *testing.T) {
	s := New("")
	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			_ = s.SaveOrder(&domain.WorkOrder{
				ID: fmt.Sprintf("WO-%d", i), CabinID: "cabin-x", Status: domain.StatusPending,
			})
		}(i)
	}
	wg.Wait()
	if len(s.ListOrders()) != n {
		t.Fatalf("expected %d orders, got %d", n, len(s.ListOrders()))
	}
}

func TestStore_ReservationsRoundTrip(t *testing.T) {
	s := New("")
	base := time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)
	s.AddReservation(domain.WindowReservation{CabinID: "c", OrderID: "WO-1", Start: base, End: base.Add(time.Hour), Type: domain.ReservationBlackStartDrill})
	s.AddReservation(domain.WindowReservation{CabinID: "c", OrderID: "WO-2", Start: base.Add(2 * time.Hour), End: base.Add(3 * time.Hour), Type: domain.ReservationGridConnection})
	if len(s.ListReservations()) != 2 {
		t.Fatalf("expected 2 reservations, got %d", len(s.ListReservations()))
	}
	s.RemoveReservation("WO-1")
	remaining := s.ListReservations()
	if len(remaining) != 1 || remaining[0].OrderID != "WO-2" {
		t.Fatalf("unexpected reservations after remove: %+v", remaining)
	}
}
