package service

import (
	"errors"
	"testing"
	"time"

	"energyops/internal/domain"
	"energyops/internal/state"
	"energyops/internal/store"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time { return f.t }

func newTestService(t *testing.T, forecast ForecastProvider) (*DispatchService, *store.Store, *RecordingNotifier, *fakeClock) {
	t.Helper()
	st := store.New("")
	if forecast == nil {
		forecast = DefaultForecast()
	}
	notifier := NewRecordingNotifier()
	fc := &fakeClock{t: time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)}
	d := New(st, forecast, notifier,
		WithClock(fc.now),
		WithMaintenanceDuration(2*time.Hour),
		WithLowValleyThreshold(0.3),
	)
	return d, st, notifier, fc
}

func saveCabin(t *testing.T, st *store.Store, id string, region domain.Region) {
	t.Helper()
	if err := st.SaveCabin(&domain.BatteryCabin{ID: id, Name: id, Region: region, Status: domain.CabinOnline}); err != nil {
		t.Fatal(err)
	}
}

// forecastLowHours marks only the given hours as low-valley (below threshold).
func forecastLowHours(lowHours ...int) *HourlyForecast {
	var lv [24]float64
	for i := range lv {
		lv[i] = 0.9
	}
	for _, h := range lowHours {
		lv[h] = 0.1
	}
	return &HourlyForecast{Levels: lv}
}

func toRepair(d *DispatchService, id, actor string, level domain.FaultLevel) error {
	for _, step := range []struct {
		fn func() error
	}{
		{func() error { _, e := d.Grade(id, level, actor); return e }},
		{func() error { _, e := d.Assign(id, "insp-1", actor); return e }},
		{func() error { _, e := d.Verify(id, actor, nil, nil); return e }},
	} {
		if err := step.fn(); err != nil {
			return err
		}
	}
	return nil
}

func TestDispatch_GradeAndAssignWithinDeadline(t *testing.T) {
	d, st, _, fc := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	w, err := d.ReportAlarm("cabin-x", 55, false, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != domain.StatusPending {
		t.Fatalf("got %s want pending", w.Status)
	}
	fc.t = fc.t.Add(5 * time.Minute) // within ten-minute deadline
	if _, err := d.Grade(w.ID, domain.FaultLevelMajor, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Assign(w.ID, "insp-1", "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Verify(w.ID, "insp-1", nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusVerified {
		t.Fatalf("got %s want verified", got.Status)
	}
}

func TestDispatch_GradingAfterDeadlineRejected(t *testing.T) {
	d, st, _, fc := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	w, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	fc.t = fc.t.Add(11 * time.Minute)
	_, err := d.Grade(w.ID, domain.FaultLevelMajor, "d1")
	if !errors.Is(err, state.ErrGuardFailed) {
		t.Fatalf("expected guard failure past deadline, got %v", err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusPending {
		t.Fatalf("order should remain pending, got %s", got.Status)
	}
}

func TestDispatch_WindowLockAvoidsBlackStartConflict(t *testing.T) {
	d, st, _, _ := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	base := time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)
	// Black-start drill occupies the first low-valley window 00:00-02:00.
	st.AddReservation(domain.WindowReservation{
		CabinID: "cabin-x", Start: base, End: base.Add(2 * time.Hour),
		Type: domain.ReservationBlackStartDrill, OrderID: "DRILL-1",
	})
	w, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	if err := toRepair(d, w.ID, "d1", domain.FaultLevelMajor); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LockWindow(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusWindowLocked {
		t.Fatalf("got %s want window_locked", got.Status)
	}
	// Must have skipped the blocked 00:00-02:00 window to 02:00-04:00.
	if got.WindowStart.Hour() != 2 {
		t.Fatalf("expected window start at hour 2, got %v", got.WindowStart)
	}
}

func TestDispatch_HighRiskDualSignatureBeforeStart(t *testing.T) {
	d, st, _, _ := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	w, _ := d.ReportAlarm("cabin-x", 62, true, "d1")
	if err := toRepair(d, w.ID, "d1", domain.FaultLevelCritical); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LockWindow(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	// Cannot start before dual signature.
	if _, err := d.Start(w.ID, "leader-1"); !errors.Is(err, state.ErrGuardFailed) {
		t.Fatalf("expected guard failure, got %v", err)
	}
	if _, err := d.AddSignature(w.ID, domain.RoleDispatcher, "disp-1"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusWindowLocked {
		t.Fatalf("should still be window_locked with one signature, got %s", got.Status)
	}
	if _, err := d.AddSignature(w.ID, domain.RoleEngineer, "eng-1"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetOrder(w.ID)
	if got.Status != domain.StatusSigned {
		t.Fatalf("expected signed, got %s", got.Status)
	}
	if _, err := d.Start(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetOrder(w.ID)
	if got.Status != domain.StatusInProgress {
		t.Fatalf("expected in_progress, got %s", got.Status)
	}
}

func TestDispatch_SameWindowFaultLevelPriority(t *testing.T) {
	// Only one low-valley window (hours 1-2) exists, so both orders target it.
	d, st, _, _ := newTestService(t, forecastLowHours(1, 2))
	saveCabin(t, st, "cabin-x", "zone-a")

	a, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	if err := toRepair(d, a.ID, "d1", domain.FaultLevelMajor); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LockWindow(a.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}

	b, _ := d.ReportAlarm("cabin-x", 63, false, "d1")
	if err := toRepair(d, b.ID, "d1", domain.FaultLevelCritical); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LockWindow(b.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}

	gotA, _ := st.GetOrder(a.ID)
	gotB, _ := st.GetOrder(b.ID)
	if gotB.Status != domain.StatusWindowLocked {
		t.Fatalf("critical order should hold window, got %s", gotB.Status)
	}
	if gotA.Status != domain.StatusQueued {
		t.Fatalf("major order should be queued (preempted), got %s", gotA.Status)
	}

	// Completing the holder promotes the queued order.
	if _, err := d.Start(b.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Complete(b.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	gotA, _ = st.GetOrder(a.ID)
	if gotA.Status != domain.StatusWindowLocked {
		t.Fatalf("queued order should be promoted, got %s", gotA.Status)
	}
}

func TestDispatch_AutoSuspendOnOffGrid(t *testing.T) {
	d, st, notifier, _ := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	w, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	_ = toRepair(d, w.ID, "d1", domain.FaultLevelMajor)
	if _, err := d.LockWindow(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	// Cabin enters off-grid supply just before work starts.
	cabin, _ := st.GetCabin("cabin-x")
	cabin.Status = domain.CabinOffGridSupply
	_ = st.SaveCabin(cabin)

	if _, err := d.Start(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusSuspended {
		t.Fatalf("expected suspended, got %s", got.Status)
	}
	msgs := notifier.Messages()
	if len(msgs) == 0 || msgs[0].OrderID != w.ID {
		t.Fatalf("expected suspend notification, got %+v", msgs)
	}
}

func TestDispatch_InterruptRollbackPreservesData(t *testing.T) {
	d, st, _, _ := newTestService(t, nil)
	saveCabin(t, st, "cabin-x", "zone-a")
	w, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	_ = toRepair(d, w.ID, "d1", domain.FaultLevelMajor)
	if _, err := d.LockWindow(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	// Upload on-site findings while work is in progress.
	if _, err := d.UploadFindings(w.ID, []string{"photo-1.jpg", "photo-2.jpg"}, map[string]float64{"voltage": 51.2}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Interrupt(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Rollback(w.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetOrder(w.ID)
	if got.Status != domain.StatusPending {
		t.Fatalf("expected pending after rollback, got %s", got.Status)
	}
	if len(got.Photos) != 2 || got.Measurements["voltage"] != 51.2 {
		t.Fatalf("uploaded data should be preserved, got photos=%v measurements=%v", got.Photos, got.Measurements)
	}
	if !got.HasWindow() {
		t.Fatal("window should be released on rollback")
	}
}

func TestDispatch_PromoteQueuedAfterComplete(t *testing.T) {
	d, st, _, _ := newTestService(t, forecastLowHours(1, 2))
	saveCabin(t, st, "cabin-x", "zone-a")

	a, _ := d.ReportAlarm("cabin-x", 55, false, "d1")
	_ = toRepair(d, a.ID, "d1", domain.FaultLevelMajor)
	if _, err := d.LockWindow(a.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	// Lower-severity order queues behind the holder (first-come wins ties).
	b, _ := d.ReportAlarm("cabin-x", 50, false, "d1")
	_ = toRepair(d, b.ID, "d1", domain.FaultLevelMinor)
	if _, err := d.LockWindow(b.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	gotB, _ := st.GetOrder(b.ID)
	if gotB.Status != domain.StatusQueued {
		t.Fatalf("expected queued, got %s", gotB.Status)
	}
	// Releasing the slot promotes the queued order.
	if _, err := d.Start(a.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Complete(a.ID, "leader-1"); err != nil {
		t.Fatal(err)
	}
	gotB, _ = st.GetOrder(b.ID)
	if gotB.Status != domain.StatusWindowLocked {
		t.Fatalf("expected promoted to window_locked, got %s", gotB.Status)
	}
}
