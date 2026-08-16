// Package service implements the application orchestration for the energy-storage
// operations domain: alarm grading, inspection dispatch, maintenance window
// locking with priority contention, high-risk dual signature, off-grid
// auto-suspend and failure-recovery rollback.
package service

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"energyops/internal/domain"
	"energyops/internal/state"
	"energyops/internal/store"
)

// ForecastProvider reports normalised generation (0..1) for a cabin at a time,
// used to locate low-valley maintenance windows.
type ForecastProvider interface {
	GenerationLevel(cabinID string, t time.Time) float64
}

// HourlyForecast is a simple per-hour-of-day forecast.
type HourlyForecast struct {
	Levels [24]float64
}

func (h *HourlyForecast) GenerationLevel(_ string, t time.Time) float64 {
	return h.Levels[t.Hour()]
}

// DefaultForecast models a wind/solar station: low generation overnight
// (00:00-05:59 and 20:00-23:59), peaking through the middle of the day.
func DefaultForecast() *HourlyForecast {
	var lv [24]float64
	for h := 0; h < 24; h++ {
		switch {
		case h < 6, h >= 20:
			lv[h] = 0.1
		case h < 9, h >= 16:
			lv[h] = 0.5
		default:
			lv[h] = 0.8
		}
	}
	return &HourlyForecast{Levels: lv}
}

// Notifier delivers operational alerts (auto-suspend, preemption, promotion).
type Notifier interface {
	Notify(orderID string, level domain.FaultLevel, msg string)
}

// Notification is a recorded alert, used by RecordingNotifier in tests.
type Notification struct {
	OrderID string
	Level   domain.FaultLevel
	Message string
	At      time.Time
}

// RecordingNotifier collects notifications in memory for assertions.
type RecordingNotifier struct {
	mu   sync.Mutex
	msgs []Notification
}

func NewRecordingNotifier() *RecordingNotifier { return &RecordingNotifier{} }

func (n *RecordingNotifier) Notify(orderID string, level domain.FaultLevel, msg string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.msgs = append(n.msgs, Notification{
		OrderID: orderID, Level: level, Message: msg, At: time.Now(),
	})
}

func (n *RecordingNotifier) Messages() []Notification {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]Notification, len(n.msgs))
	copy(out, n.msgs)
	return out
}

// LoggingNotifier writes alerts to a logger.
type LoggingNotifier struct {
	log *log.Logger
}

func NewLoggingNotifier(l *log.Logger) *LoggingNotifier {
	if l == nil {
		l = log.Default()
	}
	return &LoggingNotifier{log: l}
}

func (n *LoggingNotifier) Notify(orderID string, level domain.FaultLevel, msg string) {
	n.log.Printf("[notify] order=%s level=%s: %s", orderID, level, msg)
}

// ErrNotFound is returned when an order or cabin does not exist.
var ErrNotFound = errors.New("not found")

// DispatchService orchestrates the work-order lifecycle and slot concurrency.
type DispatchService struct {
	store     *store.Store
	machine   *state.Machine
	mu        sync.Mutex // serialises window/slot decisions
	clock     func() time.Time
	forecast  ForecastProvider
	notifier  Notifier
	lowValley float64
	maintDur  time.Duration
	counter   int64
}

// Option configures a DispatchService.
type Option func(*DispatchService)

func WithClock(fn func() time.Time) Option {
	return func(d *DispatchService) {
		if fn != nil {
			d.clock = fn
		}
	}
}

func WithLowValleyThreshold(v float64) Option {
	return func(d *DispatchService) { d.lowValley = v }
}

func WithMaintenanceDuration(dur time.Duration) Option {
	return func(d *DispatchService) {
		if dur > 0 {
			d.maintDur = dur
		}
	}
}

// New creates a DispatchService. forecast may be nil (DefaultForecast is used);
// notifier may be nil (a logging notifier is used).
func New(s *store.Store, forecast ForecastProvider, notifier Notifier, opts ...Option) *DispatchService {
	if forecast == nil {
		forecast = DefaultForecast()
	}
	if notifier == nil {
		notifier = NewLoggingNotifier(nil)
	}
	d := &DispatchService{
		store:     s,
		machine:   state.NewMachine(),
		clock:     time.Now,
		forecast:  forecast,
		notifier:  notifier,
		lowValley: 0.3,
		maintDur:  2 * time.Hour,
	}
	for _, o := range opts {
		o(d)
	}
	return d
}

func (d *DispatchService) now() time.Time { return d.clock() }

func (d *DispatchService) nextID(prefix string) string {
	n := atomic.AddInt64(&d.counter, 1)
	return fmt.Sprintf("%s-%d", prefix, n)
}

func (d *DispatchService) notify(orderID string, level domain.FaultLevel, msg string) {
	if d.notifier != nil {
		d.notifier.Notify(orderID, level, msg)
	}
}

// CreateOrderRequest captures the inputs for a new work order.
type CreateOrderRequest struct {
	CabinID    string
	Type       domain.WorkOrderType
	FaultLevel domain.FaultLevel
	HighRisk   bool
	CreatedBy  string
	AlarmAt    time.Time
	Region     domain.Region
}

// CreateOrder persists a new pending work order.
func (d *DispatchService) CreateOrder(req CreateOrderRequest) (*domain.WorkOrder, error) {
	if req.CabinID == "" {
		return nil, errors.New("cabin id required")
	}
	now := d.now()
	w := &domain.WorkOrder{
		ID:           d.nextID("WO"),
		CabinID:      req.CabinID,
		Type:         req.Type,
		FaultLevel:   req.FaultLevel,
		Status:       domain.StatusPending,
		HighRisk:     req.HighRisk,
		Region:       req.Region,
		CreatedAt:    now,
		AlarmAt:      req.AlarmAt,
		CreatedBy:    req.CreatedBy,
		Photos:       []string{},
		Measurements: map[string]float64{},
	}
	w.AppendEvent(now, "create", req.CreatedBy, "order created")
	if err := d.store.SaveOrder(w); err != nil {
		return nil, err
	}
	return w, nil
}

// ReportAlarm records a battery-cabin temperature over-limit alarm and opens a
// pending work order. A dispatcher must grade it within GradingDeadline.
func (d *DispatchService) ReportAlarm(cabinID string, temp float64, highRisk bool, actorID string) (*domain.WorkOrder, error) {
	cabin, ok := d.store.GetCabin(cabinID)
	if !ok {
		return nil, fmt.Errorf("%w: cabin %s", ErrNotFound, cabinID)
	}
	now := d.now()
	cabin.Temperature = temp
	cabin.TempAlarm = true
	_ = d.store.SaveCabin(cabin)
	level := domain.FaultLevelMajor
	if temp >= 60 {
		level = domain.FaultLevelCritical
	}
	return d.CreateOrder(CreateOrderRequest{
		CabinID:    cabinID,
		Type:       domain.WorkOrderReport,
		FaultLevel: level,
		HighRisk:   highRisk,
		CreatedBy:  actorID,
		AlarmAt:    now,
		Region:     cabin.Region,
	})
}

// Grade assigns a severity level to an alarm order. Idempotent if already graded.
func (d *DispatchService) Grade(orderID string, level domain.FaultLevel, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status == domain.StatusGraded {
		return w, nil
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionGrade, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.FaultLevel = level
	w.GradedAt = now
	w.AppendEvent(now, "grade", actorID, "graded as "+level.String())
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Assign dispatches an inspector to a graded order. Idempotent if already assigned.
func (d *DispatchService) Assign(orderID, inspectorID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status == domain.StatusAssigned || w.Status.IsOccupying() || w.Status == domain.StatusVerified {
		return w, nil
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionAssign, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AssignedInspector = inspectorID
	w.AssignedAt = now
	w.AppendEvent(now, "assign", actorID, "assigned inspector "+inspectorID)
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Dispatch auto-assigns an inspector for a proactive inspection (no grading).
func (d *DispatchService) Dispatch(orderID, inspectorID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status == domain.StatusAssigned || w.Status.IsOccupying() {
		return w, nil
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionDispatch, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AssignedInspector = inspectorID
	w.AssignedAt = now
	w.AppendEvent(now, "dispatch", actorID, "auto-dispatched to "+inspectorID)
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Verify records on-site confirmation (photos, measurements) for an order.
func (d *DispatchService) Verify(orderID, actorID string, photos []string, measurements map[string]float64) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status == domain.StatusVerified || w.Status.IsOccupying() {
		return w, nil
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionVerify, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.Photos = append(w.Photos, photos...)
	for k, v := range measurements {
		w.Measurements[k] = v
	}
	w.AppendEvent(now, "verify", actorID, fmt.Sprintf("verified; photos=%d measurements=%d", len(photos), len(measurements)))
	_ = d.store.SaveOrder(w)
	return w, nil
}

// UploadFindings appends inspection photos and measurements captured on site.
// Allowed during in_progress and interrupted states so data survives rollback.
func (d *DispatchService) UploadFindings(orderID string, photos []string, measurements map[string]float64) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status != domain.StatusInProgress && w.Status != domain.StatusInterrupted {
		return nil, fmt.Errorf("findings may only be uploaded during in_progress or interrupted (was %s)", w.Status)
	}
	w.Photos = append(w.Photos, photos...)
	for k, v := range measurements {
		w.Measurements[k] = v
	}
	w.AppendEvent(d.now(), "upload", "", fmt.Sprintf("uploaded photos=%d measurements=%d", len(photos), len(measurements)))
	_ = d.store.SaveOrder(w)
	return w, nil
}

// LockWindow finds a low-valley maintenance window that avoids black-start and
// grid-connection bookings, resolves contention with any existing holder, and
// either locks the window or queues the order. Idempotent if already locked.
func (d *DispatchService) LockWindow(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status.IsOccupying() || w.Status == domain.StatusSigned {
		return w, nil
	}
	now := d.now()
	start, end, err := d.findLowValleyWindow(w.CabinID, d.maintDur, now)
	if err != nil {
		return nil, err
	}
	holder := d.occupierExcluding(w.CabinID, start, end, w.ID)
	switch {
	case holder == nil:
		d.reserveWindow(w, start, end)
		if err := d.machine.Transition(state.ActionLockWindow, state.Context{Order: w, Now: now}); err != nil {
			return nil, err
		}
		w.AppendEvent(now, "lock_window", actorID, fmt.Sprintf("window %s..%s", start.Format(time.RFC3339), end.Format(time.RFC3339)))
		_ = d.store.SaveOrder(w)
		return w, nil
	case w.FaultLevel > holder.FaultLevel:
		// Higher-severity fault preempts the lower-severity holder.
		d.preemptHolder(holder, now, actorID)
		d.reserveWindow(w, start, end)
		if err := d.machine.Transition(state.ActionLockWindow, state.Context{Order: w, Now: now}); err != nil {
			return nil, err
		}
		w.AppendEvent(now, "lock_window", actorID, "preempted holder "+holder.ID)
		_ = d.store.SaveOrder(w)
		d.notify(holder.ID, holder.FaultLevel, "window preempted by higher-priority order; deferred to next slot")
		return w, nil
	default:
		// Equal or lower severity: first-come keeps the slot.
		if err := d.machine.Transition(state.ActionQueue, state.Context{Order: w, Now: now}); err != nil {
			return nil, err
		}
		w.WindowStart = start
		w.WindowEnd = end
		w.AppendEvent(now, "queue", actorID, "queued behind holder "+holder.ID)
		_ = d.store.SaveOrder(w)
		d.notify(w.ID, w.FaultLevel, "window occupied; queued for next available slot")
		return w, nil
	}
}

// OccupyWindow reserves a specific window (used by proactive inspections). If the
// slot is held the order queues; there is no preemption for routine inspections.
func (d *DispatchService) OccupyWindow(orderID string, start, end time.Time, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status.IsOccupying() {
		return w, nil
	}
	now := d.now()
	holder := d.occupierExcluding(w.CabinID, start, end, w.ID)
	if holder != nil {
		if err := d.machine.Transition(state.ActionQueue, state.Context{Order: w, Now: now}); err != nil {
			return nil, err
		}
		w.WindowStart = start
		w.WindowEnd = end
		w.AppendEvent(now, "queue", actorID, "cabin slot occupied; queued")
		_ = d.store.SaveOrder(w)
		d.notify(w.ID, w.FaultLevel, "cabin slot occupied; queued for next available slot")
		return w, nil
	}
	d.reserveWindow(w, start, end)
	if err := d.machine.Transition(state.ActionOccupy, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "occupy_window", actorID, "slot acquired")
	_ = d.store.SaveOrder(w)
	return w, nil
}

// AddSignature records one of the two required signatures for a high-risk order.
// When both are present the order transitions to the signed state. Idempotent.
func (d *DispatchService) AddSignature(orderID string, role domain.Role, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if !w.IsHighRisk() {
		return nil, errors.New("signature only required for high-risk orders")
	}
	now := d.now()
	switch role {
	case domain.RoleDispatcher:
		if w.DispatcherSigned {
			return w, nil
		}
		w.DispatcherSigned = true
	case domain.RoleEngineer:
		if w.EngineerSigned {
			return w, nil
		}
		w.EngineerSigned = true
	default:
		return nil, fmt.Errorf("role %s cannot sign", role)
	}
	w.AppendEvent(now, "sign", actorID, string(role)+" signed")
	if w.FullySigned() && w.Status == domain.StatusWindowLocked {
		if err := d.machine.Transition(state.ActionSign, state.Context{Order: w, Now: now}); err != nil {
			return nil, err
		}
		w.AppendEvent(now, "sign_complete", actorID, "dual signature complete")
	}
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Start begins on-site work. If the cabin is in off-grid supply the order
// auto-suspends and the dispatcher is notified to re-evaluate. Idempotent.
func (d *DispatchService) Start(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	if w.Status == domain.StatusInProgress {
		return w, nil
	}
	now := d.now()
	cabin, _ := d.store.GetCabin(w.CabinID)
	if cabin != nil && cabin.InOffGridSupply() {
		if err := d.machine.Transition(state.ActionSuspend, state.Context{Order: w, Cabin: cabin, Now: now}); err != nil {
			return nil, err
		}
		w.AppendEvent(now, "auto_suspend", "system", "cabin in off-grid supply; work suspended")
		_ = d.store.SaveOrder(w)
		d.notify(w.ID, w.FaultLevel, "work auto-suspended: cabin in off-grid supply; please re-evaluate")
		return w, nil
	}
	if err := d.machine.Transition(state.ActionStart, state.Context{Order: w, Cabin: cabin, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "start", actorID, "work started")
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Requeue returns a suspended order to pending so the dispatcher can re-evaluate.
func (d *DispatchService) Requeue(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionRequeue, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "requeue", actorID, "re-evaluated; returned to pending")
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Interrupt halts on-site work, moving the order to interrupted.
func (d *DispatchService) Interrupt(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionInterrupt, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "interrupt", actorID, "on-site work interrupted")
	_ = d.store.SaveOrder(w)
	return w, nil
}

// Rollback returns an interrupted order to pending, releasing its window while
// preserving any uploaded photos and measurements to avoid duplicate labour.
func (d *DispatchService) Rollback(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	now := d.now()
	photos := len(w.Photos)
	measurements := len(w.Measurements)
	if err := d.machine.Transition(state.ActionRollback, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "rollback", actorID, fmt.Sprintf("rolled back to pending; preserved photos=%d measurements=%d", photos, measurements))
	d.store.RemoveReservation(w.ID)
	_ = d.store.SaveOrder(w)
	d.promoteQueuedLocked(w.CabinID, now)
	return w, nil
}

// Complete finishes on-site work, releases the slot and promotes queued orders.
func (d *DispatchService) Complete(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionComplete, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "complete", actorID, "work completed")
	d.store.RemoveReservation(w.ID)
	_ = d.store.SaveOrder(w)
	d.promoteQueuedLocked(w.CabinID, now)
	return w, nil
}

// Cancel drops a pending order. Already-windowed orders are not cancellable here.
func (d *DispatchService) Cancel(orderID, actorID string) (*domain.WorkOrder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w, ok := d.store.GetOrder(orderID)
	if !ok {
		return nil, fmt.Errorf("%w: order %s", ErrNotFound, orderID)
	}
	now := d.now()
	if err := d.machine.Transition(state.ActionCancel, state.Context{Order: w, Now: now}); err != nil {
		return nil, err
	}
	w.AppendEvent(now, "cancel", actorID, "order cancelled")
	d.store.RemoveReservation(w.ID)
	_ = d.store.SaveOrder(w)
	d.promoteQueuedLocked(w.CabinID, now)
	return w, nil
}

// PromoteQueued promotes the highest-priority queued order for a cabin whose
// window is now free. Called by the scheduler as a recovery sweep.
func (d *DispatchService) PromoteQueued(cabinID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.promoteQueuedLocked(cabinID, d.now())
}

func (d *DispatchService) promoteQueuedLocked(cabinID string, now time.Time) {
	var candidates []*domain.WorkOrder
	for _, o := range d.store.ListOrders() {
		if o.CabinID != cabinID || o.Status != domain.StatusQueued || !o.HasWindow() {
			continue
		}
		if d.occupierExcluding(cabinID, o.WindowStart, o.WindowEnd, o.ID) == nil {
			candidates = append(candidates, o)
		}
	}
	if len(candidates) == 0 {
		return
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].FaultLevel != candidates[j].FaultLevel {
			return candidates[i].FaultLevel > candidates[j].FaultLevel
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	w := candidates[0]
	d.reserveWindow(w, w.WindowStart, w.WindowEnd)
	if err := d.machine.Transition(state.ActionPromote, state.Context{Order: w, Now: now}); err != nil {
		return
	}
	w.AppendEvent(now, "promote", "system", "promoted from queue")
	_ = d.store.SaveOrder(w)
	d.notify(w.ID, w.FaultLevel, "window released; promoted from queue")
}

// --- internals ---

func (d *DispatchService) reserveWindow(w *domain.WorkOrder, start, end time.Time) {
	w.WindowStart = start
	w.WindowEnd = end
	d.store.AddReservation(domain.WindowReservation{
		CabinID: w.CabinID, Start: start, End: end,
		Type: domain.ReservationMaintenance, OrderID: w.ID,
	})
}

func (d *DispatchService) preemptHolder(h *domain.WorkOrder, now time.Time, actorID string) {
	d.store.RemoveReservation(h.ID)
	if err := d.machine.Transition(state.ActionQueue, state.Context{Order: h, Now: now}); err != nil {
		return
	}
	h.AppendEvent(now, "preempt", actorID, "window preempted; queued")
	_ = d.store.SaveOrder(h)
}

// occupierExcluding returns an occupying order whose window overlaps the given
// range on the same cabin, ignoring excludeID. Occupying states are
// window_locked, signed and in_progress.
func (d *DispatchService) occupierExcluding(cabinID string, start, end time.Time, excludeID string) *domain.WorkOrder {
	for _, o := range d.store.ListOrders() {
		if o.ID == excludeID || o.CabinID != cabinID || !o.Status.IsOccupying() || !o.HasWindow() {
			continue
		}
		if o.WindowStart.Before(end) && start.Before(o.WindowEnd) {
			return o
		}
	}
	return nil
}

// hasBlockingReservation reports whether a non-maintenance reservation
// (black-start drill or grid connection) overlaps the window.
func (d *DispatchService) hasBlockingReservation(cabinID string, start, end time.Time) bool {
	for _, r := range d.store.ListReservations() {
		if r.CabinID != cabinID || r.Type == domain.ReservationMaintenance {
			continue
		}
		if r.Start.Before(end) && start.Before(r.End) {
			return true
		}
	}
	return false
}

// findLowValleyWindow scans hour-aligned candidates from `after` up to 72h ahead,
// returning the first window of the requested duration whose every hour is below
// the low-valley threshold and which is clear of black-start/grid-connection bookings.
func (d *DispatchService) findLowValleyWindow(cabinID string, duration time.Duration, after time.Time) (time.Time, time.Time, error) {
	hours := int(duration / time.Hour)
	if hours < 1 {
		hours = 1
	}
	step := time.Duration(hours) * time.Hour
	start := after.Truncate(time.Hour)
	if !start.After(after) {
		start = start.Add(time.Hour)
	}
	horizon := start.Add(72 * time.Hour)
	for t := start; t.Add(step).Before(horizon) || t.Add(step).Equal(horizon); t = t.Add(time.Hour) {
		end := t.Add(step)
		lowValley := true
		for h := 0; h < hours; h++ {
			if d.forecast.GenerationLevel(cabinID, t.Add(time.Duration(h)*time.Hour)) >= d.lowValley {
				lowValley = false
				break
			}
		}
		if !lowValley {
			continue
		}
		if d.hasBlockingReservation(cabinID, t, end) {
			continue
		}
		return t, end, nil
	}
	return time.Time{}, time.Time{}, errors.New("no low-valley maintenance window available within search horizon")
}
