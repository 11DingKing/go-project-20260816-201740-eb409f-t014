package state

import (
	"errors"
	"testing"
	"time"

	"energyops/internal/domain"
)

func newOrder(status domain.WorkOrderStatus, highRisk bool, alarmAt time.Time) *domain.WorkOrder {
	return &domain.WorkOrder{
		ID:           "WO-test",
		CabinID:      "cabin-x",
		Type:         domain.WorkOrderRepair,
		Status:       status,
		HighRisk:     highRisk,
		AlarmAt:      alarmAt,
		Photos:       []string{},
		Measurements: map[string]float64{},
	}
}

func TestMachine_NormalRepairFlow(t *testing.T) {
	m := NewMachine()
	now := time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)
	w := newOrder(domain.StatusPending, false, now)

	steps := []struct {
		action Action
		want   domain.WorkOrderStatus
	}{
		{ActionGrade, domain.StatusGraded},
		{ActionAssign, domain.StatusAssigned},
		{ActionVerify, domain.StatusVerified},
		{ActionLockWindow, domain.StatusWindowLocked},
		{ActionStart, domain.StatusInProgress},
		{ActionComplete, domain.StatusCompleted},
	}
	for _, st := range steps {
		if err := m.Transition(st.action, Context{Order: w, Now: now}); err != nil {
			t.Fatalf("%s: %v", st.action, err)
		}
		if w.Status != st.want {
			t.Fatalf("%s: got %s want %s", st.action, w.Status, st.want)
		}
	}
}

func TestMachine_InvalidTransitionRejected(t *testing.T) {
	m := NewMachine()
	now := time.Now()
	w := newOrder(domain.StatusPending, false, now)

	if err := m.Transition(ActionStart, Context{Order: w, Now: now}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("start from pending: want ErrInvalidTransition, got %v", err)
	}
	// Verify requires assignment first.
	if err := m.Transition(ActionGrade, Context{Order: w, Now: now}); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ActionVerify, Context{Order: w, Now: now}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("verify from graded: want ErrInvalidTransition, got %v", err)
	}
}

func TestMachine_HighRiskRequiresDualSign(t *testing.T) {
	m := NewMachine()
	now := time.Now()
	w := newOrder(domain.StatusPending, true, now)
	for _, a := range []Action{ActionGrade, ActionAssign, ActionVerify, ActionLockWindow} {
		if err := m.Transition(a, Context{Order: w, Now: now}); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
	}
	// High-risk order cannot start straight from window_locked.
	if err := m.Transition(ActionStart, Context{Order: w, Now: now}); !errors.Is(err, ErrGuardFailed) {
		t.Fatalf("start without signature: want ErrGuardFailed, got %v", err)
	}
	// Only one signature is not enough.
	w.DispatcherSigned = true
	if err := m.Transition(ActionSign, Context{Order: w, Now: now}); !errors.Is(err, ErrGuardFailed) {
		t.Fatalf("sign with one signature: want ErrGuardFailed, got %v", err)
	}
	w.EngineerSigned = true
	if err := m.Transition(ActionSign, Context{Order: w, Now: now}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if w.Status != domain.StatusSigned {
		t.Fatalf("status: got %s want signed", w.Status)
	}
	if err := m.Transition(ActionStart, Context{Order: w, Now: now}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if w.Status != domain.StatusInProgress {
		t.Fatalf("status: got %s want in_progress", w.Status)
	}
}

func TestMachine_GradingDeadlineEnforced(t *testing.T) {
	m := NewMachine()
	alarm := time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)
	w := newOrder(domain.StatusPending, false, alarm)

	// Five minutes later: grading allowed.
	if err := m.Transition(ActionGrade, Context{Order: w, Now: alarm.Add(5 * time.Minute)}); err != nil {
		t.Fatalf("grade within deadline: %v", err)
	}

	// Reset and try past the ten-minute deadline.
	w2 := newOrder(domain.StatusPending, false, alarm)
	if err := m.Transition(ActionGrade, Context{Order: w2, Now: alarm.Add(11 * time.Minute)}); !errors.Is(err, ErrGuardFailed) {
		t.Fatalf("grade past deadline: want ErrGuardFailed, got %v", err)
	}
}
