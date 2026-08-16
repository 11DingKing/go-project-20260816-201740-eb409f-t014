package scheduler

import (
	"context"
	"testing"
	"time"

	"energyops/internal/domain"
	"energyops/internal/service"
	"energyops/internal/store"
)

func TestScheduler_RotationTriggers(t *testing.T) {
	st := store.New("")
	fc := &fakeClock{t: time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)}
	dispatch := service.New(st, nil, nil, service.WithClock(fc.now))
	_ = st.SaveCabin(&domain.BatteryCabin{ID: "cabin-a", Name: "cabin-a", Region: "zone-a", Status: domain.CabinOnline})
	inspect := service.NewInspectionService(dispatch, st,
		[]domain.Region{"zone-a"}, map[domain.Region][]string{"zone-a": {"insp-1"}}, 0)

	sched := New(inspect, dispatch, st, 10*time.Millisecond, time.Hour, nil)
	ctx, cancel := context.WithCancel(context.Background())
	sched.Start(ctx)
	time.Sleep(200 * time.Millisecond)
	cancel()
	sched.Wait()

	if inspect.RotationIndex() < 2 {
		t.Fatalf("expected at least 2 rotations, got %d", inspect.RotationIndex())
	}
	if len(st.ListOrders()) == 0 {
		t.Fatal("expected inspection orders to be created")
	}
}

func TestScheduler_PromoteSweep(t *testing.T) {
	st := store.New("")
	fc := &fakeClock{t: time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)}
	dispatch := service.New(st, nil, nil, service.WithClock(fc.now))
	_ = st.SaveCabin(&domain.BatteryCabin{ID: "cabin-x", Name: "cabin-x", Region: "zone-a", Status: domain.CabinOnline})
	inspect := service.NewInspectionService(dispatch, st,
		[]domain.Region{"zone-a"}, map[domain.Region][]string{"zone-a": {"insp-1"}}, 0)
	sched := New(inspect, dispatch, st, time.Hour, time.Hour, nil)

	base := time.Date(2026, 8, 16, 1, 0, 0, 0, time.UTC)
	end := base.Add(4 * time.Hour)
	a, _ := dispatch.CreateOrder(service.CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	_, _ = dispatch.Dispatch(a.ID, "insp-1", "scheduler")
	_, _ = dispatch.OccupyWindow(a.ID, base, end, "scheduler")
	b, _ := dispatch.CreateOrder(service.CreateOrderRequest{CabinID: "cabin-x", Type: domain.WorkOrderInspection, Region: "zone-a"})
	_, _ = dispatch.Dispatch(b.ID, "insp-2", "scheduler")
	_, _ = dispatch.OccupyWindow(b.ID, base, end, "scheduler")

	// Simulate a crash: the holder is completed and its reservation removed
	// without an inline promotion, leaving B stranded in the queue.
	holder, _ := st.GetOrder(a.ID)
	holder.Status = domain.StatusCompleted
	_ = st.SaveOrder(holder)
	st.RemoveReservation(a.ID)

	before, _ := st.GetOrder(b.ID)
	if before.Status != domain.StatusQueued {
		t.Fatalf("precondition: expected queued, got %s", before.Status)
	}
	sched.PromoteOnce()
	after, _ := st.GetOrder(b.ID)
	if after.Status != domain.StatusWindowLocked {
		t.Fatalf("expected promote sweep to recover queued order, got %s", after.Status)
	}
}

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time { return f.t }
