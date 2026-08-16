package domain

import "time"

// WorkOrder is the central aggregate tracking one coordinated task across the
// dispatch, inspection, repair and acceptance workflows.
type WorkOrder struct {
	ID                string             `json:"id"`
	CabinID           string             `json:"cabin_id"`
	Type              WorkOrderType      `json:"type"`
	FaultLevel        FaultLevel         `json:"fault_level"`
	Status            WorkOrderStatus    `json:"status"`
	HighRisk          bool               `json:"high_risk"`
	Region            Region             `json:"region"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
	AlarmAt           time.Time          `json:"alarm_at"`
	GradedAt          time.Time          `json:"graded_at"`
	AssignedAt        time.Time          `json:"assigned_at"`
	WindowStart       time.Time          `json:"window_start"`
	WindowEnd         time.Time          `json:"window_end"`
	AssignedInspector string             `json:"assigned_inspector"`
	CreatedBy         string             `json:"created_by"`
	DispatcherSigned  bool               `json:"dispatcher_signed"`
	EngineerSigned    bool               `json:"engineer_signed"`
	Photos            []string           `json:"photos"`
	Measurements      map[string]float64 `json:"measurements"`
	Events            []Event            `json:"events"`
}

// AppendEvent records an audit-trail entry and refreshes the modification time.
func (w *WorkOrder) AppendEvent(at time.Time, action, actorID, detail string) {
	w.Events = append(w.Events, Event{At: at, Action: action, ActorID: actorID, Detail: detail})
	w.UpdatedAt = at
}

// IsHighRisk reports whether this order requires dual signature before work starts.
func (w *WorkOrder) IsHighRisk() bool { return w.HighRisk }

// WithinGradingDeadline reports whether grading may still occur within ten minutes
// of the original temperature alarm.
func (w *WorkOrder) WithinGradingDeadline(now time.Time) bool {
	if w.AlarmAt.IsZero() {
		return true
	}
	return now.Sub(w.AlarmAt) <= GradingDeadline
}

// FullySigned reports whether both the dispatcher and the manufacturer engineer
// have signed, the prerequisite for starting a high-risk order.
func (w *WorkOrder) FullySigned() bool { return w.DispatcherSigned && w.EngineerSigned }

// HasWindow reports whether a maintenance window has been locked.
func (w *WorkOrder) HasWindow() bool { return !w.WindowStart.IsZero() && !w.WindowEnd.IsZero() }

// SlotKey identifies the (cabin, time-window) concurrency boundary.
type SlotKey struct {
	CabinID string
	Start   time.Time
	End     time.Time
}

// Slot returns the concurrency key for this order's window.
func (w *WorkOrder) Slot() SlotKey {
	return SlotKey{CabinID: w.CabinID, Start: w.WindowStart, End: w.WindowEnd}
}
