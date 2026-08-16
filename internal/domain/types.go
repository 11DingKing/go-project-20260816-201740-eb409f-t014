package domain

import "time"

// Role identifies a person acting in the operations workflow.
type Role string

const (
	RoleDispatcher Role = "dispatcher"  // 调度值班员
	RoleTeamLeader Role = "team_leader" // 运维班组长
	RoleInspector  Role = "inspector"   // 巡检员
	RoleEngineer   Role = "engineer"    // 电池厂家工程师
)

// FaultLevel ranks the severity of a reported anomaly; a higher numeric value
// means higher severity and wins contention for a maintenance window.
type FaultLevel int

const (
	FaultLevelNormal   FaultLevel = 0 // 常规巡检，无故障
	FaultLevelMinor    FaultLevel = 1 // 一般故障
	FaultLevelMajor    FaultLevel = 2 // 重大故障
	FaultLevelCritical FaultLevel = 3 // 紧急故障
)

func (f FaultLevel) String() string {
	switch f {
	case FaultLevelCritical:
		return "critical"
	case FaultLevelMajor:
		return "major"
	case FaultLevelMinor:
		return "minor"
	default:
		return "normal"
	}
}

// WorkOrderType enumerates the four coordinated workflows.
type WorkOrderType string

const (
	WorkOrderInspection WorkOrderType = "inspection" // 日常巡检
	WorkOrderReport     WorkOrderType = "report"     // 异常上报
	WorkOrderRepair     WorkOrderType = "repair"     // 维修派单
	WorkOrderAcceptance WorkOrderType = "acceptance" // 并网验收
)

// WorkOrderStatus is the lifecycle state of a work order.
type WorkOrderStatus string

const (
	StatusPending      WorkOrderStatus = "pending"       // 待派发
	StatusGraded       WorkOrderStatus = "graded"        // 已定级
	StatusAssigned     WorkOrderStatus = "assigned"      // 已指派
	StatusVerified     WorkOrderStatus = "verified"      // 已复核
	StatusWindowLocked WorkOrderStatus = "window_locked" // 检修窗口已锁定
	StatusQueued       WorkOrderStatus = "queued"        // 排队等待窗口释放
	StatusSigned       WorkOrderStatus = "signed"        // 高风险双人签字完成
	StatusInProgress   WorkOrderStatus = "in_progress"   // 施工中
	StatusSuspended    WorkOrderStatus = "suspended"     // 离网保供自动挂起
	StatusInterrupted  WorkOrderStatus = "interrupted"   // 现场作业中断
	StatusCompleted    WorkOrderStatus = "completed"     // 已完成
	StatusCancelled    WorkOrderStatus = "cancelled"     // 已取消
)

// IsOccupying reports whether an order in this state holds a cabin slot.
func (s WorkOrderStatus) IsOccupying() bool {
	switch s {
	case StatusWindowLocked, StatusSigned, StatusInProgress:
		return true
	default:
		return false
	}
}

// CabinStatus describes the operating mode of an energy-storage battery cabin.
type CabinStatus string

const (
	CabinOnline        CabinStatus = "online"          // 并网在线
	CabinOffGridSupply CabinStatus = "off_grid_supply" // 离网保供状态
	CabinOffline       CabinStatus = "offline"         // 停机离线
)

// Region is an area used for round-robin inspection assignment.
type Region string

// Actor is a person operating on the system.
type Actor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role Role   `json:"role"`
}

// Event is an immutable audit-trail entry appended on each transition.
type Event struct {
	At      time.Time `json:"at"`
	Action  string    `json:"action"`
	ActorID string    `json:"actor_id"`
	Detail  string    `json:"detail"`
}

// ReservationType identifies what occupies an equipment/time window.
type ReservationType string

const (
	ReservationMaintenance     ReservationType = "maintenance"       // 检修窗口
	ReservationBlackStartDrill ReservationType = "black_start_drill" // 黑启动演练
	ReservationGridConnection  ReservationType = "grid_connection"   // 自动同期并网
)

// WindowReservation records an equipment/time booking on a cabin.
type WindowReservation struct {
	CabinID string          `json:"cabin_id"`
	Start   time.Time       `json:"start"`
	End     time.Time       `json:"end"`
	Type    ReservationType `json:"type"`
	OrderID string          `json:"order_id"`
}

// Overlaps reports whether two reservations occupy the same cabin and intersect in time.
func (w WindowReservation) Overlaps(other WindowReservation) bool {
	return w.CabinID == other.CabinID &&
		w.Start.Before(other.End) && other.Start.Before(w.End)
}

// GradingDeadline is the maximum time a dispatcher has to grade a temperature alarm.
const GradingDeadline = 10 * time.Minute
