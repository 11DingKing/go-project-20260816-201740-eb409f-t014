package service

import (
	"testing"
	"time"

	"energyops/internal/domain"
	"energyops/internal/store"
)

func newInspectionService(t *testing.T, forecast ForecastProvider) (*DispatchService, *InspectionService, *store.Store, *fakeClock) {
	t.Helper()
	st := store.New("")
	if forecast == nil {
		forecast = DefaultForecast()
	}
	notifier := NewRecordingNotifier()
	fc := &fakeClock{t: time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)}
	d := New(st, forecast, notifier, WithClock(fc.now), WithMaintenanceDuration(2*time.Hour))
	regions := []domain.Region{"zone-a", "zone-b"}
	inspectors := map[domain.Region][]string{
		"zone-a": {"insp-a1"},
		"zone-b": {"insp-b1"},
	}
	ins := NewInspectionService(d, st, regions, inspectors, 4*time.Hour)
	return d, ins, st, fc
}

func TestInspection_RotationByRegion(t *testing.T) {
	_, ins, st, _ := newInspectionService(t, nil)
	saveCabin(t, st, "cabin-a", "zone-a")
	saveCabin(t, st, "cabin-b", "zone-b")

	first, err := ins.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].CabinID != "cabin-a" {
		t.Fatalf("first rotation should target zone-a, got %+v", first)
	}
	second, err := ins.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].CabinID != "cabin-b" {
		t.Fatalf("second rotation should target zone-b, got %+v", second)
	}
	if ins.RotationIndex() != 2 {
		t.Fatalf("expected rotation index 2, got %d", ins.RotationIndex())
	}
	o, _ := st.GetOrder(first[0].ID)
	if o.Status != domain.StatusWindowLocked || o.AssignedInspector != "insp-a1" {
		t.Fatalf("inspection should be assigned and occupying slot, got status=%s inspector=%s", o.Status, o.AssignedInspector)
	}
}

func TestInspection_SameCabinSlotSingleOccupancy(t *testing.T) {
	d, _, st, _ := newInspectionService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	base := time.Date(2026, 8, 16, 1, 0, 0, 0, time.UTC)
	slotEnd := base.Add(4 * time.Hour)

	a, _ := d.CreateOrder(CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	if _, err := d.Dispatch(a.ID, "insp-1", "scheduler"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OccupyWindow(a.ID, base, slotEnd, "scheduler"); err != nil {
		t.Fatal(err)
	}
	// A second order for the same cabin and slot must queue.
	b, _ := d.CreateOrder(CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	_, _ = d.Dispatch(b.ID, "insp-2", "scheduler")
	if _, err := d.OccupyWindow(b.ID, base, slotEnd, "scheduler"); err != nil {
		t.Fatal(err)
	}
	gotA, _ := st.GetOrder(a.ID)
	gotB, _ := st.GetOrder(b.ID)
	if gotA.Status != domain.StatusWindowLocked {
		t.Fatalf("first order should hold slot, got %s", gotA.Status)
	}
	if gotB.Status != domain.StatusQueued {
		t.Fatalf("second order should queue, got %s", gotB.Status)
	}
}

func TestInspection_QueueWaitsForRelease(t *testing.T) {
	d, _, st, _ := newInspectionService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	base := time.Date(2026, 8, 16, 1, 0, 0, 0, time.UTC)
	slotEnd := base.Add(4 * time.Hour)

	a, _ := d.CreateOrder(CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	_, _ = d.Dispatch(a.ID, "insp-1", "scheduler")
	_, _ = d.OccupyWindow(a.ID, base, slotEnd, "scheduler")

	b, _ := d.CreateOrder(CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	_, _ = d.Dispatch(b.ID, "insp-2", "scheduler")
	_, _ = d.OccupyWindow(b.ID, base, slotEnd, "scheduler")

	if _, err := d.Start(a.ID, "scheduler"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Complete(a.ID, "scheduler"); err != nil {
		t.Fatal(err)
	}
	gotB, _ := st.GetOrder(b.ID)
	if gotB.Status != domain.StatusWindowLocked {
		t.Fatalf("queued order should be promoted after release, got %s", gotB.Status)
	}
}
