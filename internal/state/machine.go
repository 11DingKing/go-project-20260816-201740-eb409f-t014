// Package state defines the work-order state machine: the legal transitions
// between lifecycle states and the guards that enforce business invariants such
// as the grading deadline and the high-risk dual-signature requirement.
package state

import (
	"errors"
	"fmt"
	"time"

	"energyops/internal/domain"
)

// Action names each operation that may move a work order between states.
type Action string

const (
	ActionGrade      Action = "grade"
	ActionAssign     Action = "assign"
	ActionDispatch   Action = "dispatch"
	ActionVerify     Action = "verify"
	ActionLockWindow Action = "lock_window"
	ActionOccupy     Action = "occupy"
	ActionQueue      Action = "queue"
	ActionSign       Action = "sign"
	ActionPromote    Action = "promote"
	ActionStart      Action = "start"
	ActionSuspend    Action = "suspend"
	ActionRequeue    Action = "requeue"
	ActionInterrupt  Action = "interrupt"
	ActionRollback   Action = "rollback"
	ActionComplete   Action = "complete"
	ActionCancel     Action = "cancel"
)

var (
	// ErrInvalidTransition is returned when an action is not legal from the
	// current status.
	ErrInvalidTransition = errors.New("invalid state transition")
	// ErrGuardFailed is returned when a transition's guard rejects it.
	ErrGuardFailed = errors.New("transition guard failed")
)

// Context carries the data a guard needs to authorise a transition.
type Context struct {
	Order *domain.WorkOrder
	Cabin *domain.BatteryCabin
	Now   time.Time
}

// GuardFunc validates a transition; returning nil authorises it.
type GuardFunc func(Context) error

type rule struct {
	from  domain.WorkOrderStatus
	to    domain.WorkOrderStatus
	guard GuardFunc
}

// Machine is the work-order state machine.
type Machine struct {
	rules map[Action][]rule
}

// NewMachine builds the state machine with every legal transition and guard.
func NewMachine() *Machine {
	m := &Machine{rules: make(map[Action][]rule)}

	// Alarm reporting -> dispatcher grades within ten minutes -> assigns an inspector.
	m.add(ActionGrade, domain.StatusPending, domain.StatusGraded, gradingGuard)
	m.add(ActionAssign, domain.StatusGraded, domain.StatusAssigned, nil)
	// Proactive inspection auto-dispatch skips grading (no alarm).
	m.add(ActionDispatch, domain.StatusPending, domain.StatusAssigned, nil)
	// Inspector verifies on site; for repairs this precedes window locking.
	m.add(ActionVerify, domain.StatusAssigned, domain.StatusVerified, nil)

	// Repair path: lock a low-valley window after verification.
	m.add(ActionLockWindow, domain.StatusVerified, domain.StatusWindowLocked, nil)
	// Inspection path: occupy the rotation window directly after assignment.
	m.add(ActionOccupy, domain.StatusAssigned, domain.StatusWindowLocked, nil)

	// Contention: defer to the queue when a slot is held by another order.
	m.add(ActionQueue, domain.StatusWindowLocked, domain.StatusQueued, nil)
	m.add(ActionQueue, domain.StatusSigned, domain.StatusQueued, nil)
	m.add(ActionQueue, domain.StatusAssigned, domain.StatusQueued, nil)
	// Repair orders that find their window occupied queue straight from verified.
	m.add(ActionQueue, domain.StatusVerified, domain.StatusQueued, nil)

	// High-risk orders require dual signature before they may start.
	m.add(ActionSign, domain.StatusWindowLocked, domain.StatusSigned, signGuard)

	// When a slot frees, the highest-priority queued order is promoted.
	m.add(ActionPromote, domain.StatusQueued, domain.StatusWindowLocked, nil)

	// Starting: non-high-risk orders go straight from window_locked; high-risk
	// orders must start from the signed state.
	m.add(ActionStart, domain.StatusWindowLocked, domain.StatusInProgress, startGuardNonHighRisk)
	m.add(ActionStart, domain.StatusSigned, domain.StatusInProgress, startGuardHighRisk)

	// If a cabin is in off-grid supply at start time the order auto-suspends.
	m.add(ActionSuspend, domain.StatusWindowLocked, domain.StatusSuspended, offGridGuard)
	m.add(ActionSuspend, domain.StatusSigned, domain.StatusSuspended, offGridGuard)
	m.add(ActionSuspend, domain.StatusInProgress, domain.StatusSuspended, offGridGuard)
	m.add(ActionRequeue, domain.StatusSuspended, domain.StatusPending, nil)

	// On-site interruption rolls back to pending, preserving uploaded data.
	m.add(ActionInterrupt, domain.StatusInProgress, domain.StatusInterrupted, nil)
	m.add(ActionRollback, domain.StatusInterrupted, domain.StatusPending, nil)

	m.add(ActionComplete, domain.StatusInProgress, domain.StatusCompleted, nil)
	m.add(ActionCancel, domain.StatusPending, domain.StatusCancelled, nil)

	return m
}

func (m *Machine) add(action Action, from, to domain.WorkOrderStatus, guard GuardFunc) {
	m.rules[action] = append(m.rules[action], rule{from: from, to: to, guard: guard})
}

// Transition applies an action, mutating ctx.Order.Status. It returns
// ErrInvalidTransition or ErrGuardFailed (possibly wrapped) on failure.
func (m *Machine) Transition(action Action, ctx Context) error {
	prev := ctx.Order.Status
	rules, ok := m.rules[action]
	if !ok {
		return fmt.Errorf("%w: unknown action %s", ErrInvalidTransition, action)
	}
	for _, r := range rules {
		if r.from != prev {
			continue
		}
		if r.guard != nil {
			if err := r.guard(ctx); err != nil {
				return err
			}
		}
		ctx.Order.Status = r.to
		return nil
	}
	return fmt.Errorf("%w: %s not valid from %s", ErrInvalidTransition, action, prev)
}

// CanTransition reports whether the action is legal from the given status,
// ignoring guards. It supports introspection and tests.
func (m *Machine) CanTransition(action Action, from domain.WorkOrderStatus) bool {
	for _, r := range m.rules[action] {
		if r.from == from {
			return true
		}
	}
	return false
}

func gradingGuard(ctx Context) error {
	if !ctx.Order.WithinGradingDeadline(ctx.Now) {
		return fmt.Errorf("%w: grading deadline (%s) exceeded", ErrGuardFailed, domain.GradingDeadline)
	}
	return nil
}

func signGuard(ctx Context) error {
	if !ctx.Order.IsHighRisk() {
		return fmt.Errorf("%w: signature only applies to high-risk orders", ErrGuardFailed)
	}
	if !ctx.Order.FullySigned() {
		return fmt.Errorf("%w: dual signature incomplete", ErrGuardFailed)
	}
	return nil
}

func startGuardNonHighRisk(ctx Context) error {
	if ctx.Order.IsHighRisk() {
		return fmt.Errorf("%w: high-risk order requires dual signature before start", ErrGuardFailed)
	}
	return nil
}

func startGuardHighRisk(ctx Context) error {
	if !ctx.Order.IsHighRisk() {
		return fmt.Errorf("%w: signed state is only valid for high-risk orders", ErrGuardFailed)
	}
	return nil
}

func offGridGuard(ctx Context) error {
	if ctx.Cabin == nil || !ctx.Cabin.InOffGridSupply() {
		return fmt.Errorf("%w: cabin is not in off-grid supply", ErrGuardFailed)
	}
	return nil
}
